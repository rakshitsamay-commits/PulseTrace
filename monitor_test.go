package main

import (
	"encoding/json"
	"io"

	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestNearestRank(t *testing.T) {
	w := newWindow(100)
	if w.snapshot(time.Second) != (Summary{}) {
		t.Fatal("empty window")
	}
	for i := 100; i >= 1; i-- {
		w.add(Sample{uint64(i), int64(i), 200})
	}
	r := w.snapshot(95 * time.Microsecond)
	if r.P50 != 50 || r.P95 != 95 || r.P99 != 99 || r.Slowest.ID != 100 || !r.Alert {
		t.Fatalf("%+v", r)
	}
}

func TestOverwrite(t *testing.T) {
	w := newWindow(3)
	w.add(Sample{1, 100, 503})
	w.add(Sample{2, 1, 200})
	w.add(Sample{3, 2, 200})
	if r := w.snapshot(time.Microsecond); r.Alert || r.Errors != 1 {
		t.Fatal(r)
	}
	w.add(Sample{4, 3, 200})
	r := w.snapshot(time.Microsecond)
	if r.Count != 3 || r.Total != 4 || r.P50 != 2 || r.P95 != 3 || r.Errors != 0 {
		t.Fatal(r)
	}
}

func TestRouteIsolationAndAlertRecovery(t *testing.T) {
	m := monitor(20, 0, 10*time.Millisecond)
	for i := 0; i < 20; i++ {
		m.routes["/query"].add(Sample{uint64(i), 12000, 503})
	}
	if !m.report()["/query"].Alert || m.report()["/health"].Alert {
		t.Fatal("wrong route")
	}
	for i := 20; i < 40; i++ {
		m.routes["/query"].add(Sample{uint64(i), 200, 200})
	}
	if r := m.report()["/query"]; r.Alert || r.Errors != 0 {
		t.Fatal(r)
	}
}

func TestDelayConfig(t *testing.T) {
	for _, v := range []string{"", "-5", "no", "2001", "999999999999999999999999"} {
		if delay(v) != 25*time.Millisecond {
			t.Fatal(v)
		}
	}
	if delay("0") != 0 || delay("100") != 100*time.Millisecond {
		t.Fatal("config")
	}
}

func TestHTTP(t *testing.T) {
	m := monitor(20, 0, time.Second)
	for _, a := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/health", 200}, {"GET", "/query?delay_ms=2", 200}, {"GET", "/query?fail=1", 503},
		{"POST", "/query", 405}, {"GET", "/unknown", 404}, {"GET", "/metrics", 200},
	} {
		w := httptest.NewRecorder()
		m.ServeHTTP(w, httptest.NewRequest(a.method, a.path, nil))
		if w.Code != a.status {
			t.Fatal(a.path, w.Code)
		}
	}
	r := m.report()
	if len(r) != 2 || r["/query"].Total != 2 || r["/query"].Errors != 1 || r["/health"].Total != 1 {
		t.Fatal(r)
	}
}

func TestConcurrentHTTP(t *testing.T) {
	m := monitor(256, 0, time.Second)
	s := httptest.NewServer(m)
	defer s.Close()
	client := s.Client()
	client.Timeout = 8 * time.Second
	var workers sync.WaitGroup
	start := make(chan struct{})
	done := make(chan struct{})
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			select {
			case <-done:
				return
			case <-time.After(time.Millisecond):
				for _, r := range m.report() {
					if r.Count > 256 || r.Errors > r.Count || r.P50 > r.P95 || r.P95 > r.P99 {
						t.Error("inconsistent snapshot", r)
						return
					}
				}
			}
		}
	}()
	for i := 0; i < 20; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			for j := 0; j < 50; j++ {
				path := "/query"
				if j%2 == 0 {
					path = "/health"
				}
				resp, err := client.Get(s.URL + path)
				if err != nil {
					t.Error(err)
					return
				}
				_, err = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if err != nil || resp.StatusCode != 200 {
					t.Error("response failure")
					return
				}
			}
		}()
	}
	close(start)
	workers.Wait()
	close(done)
	<-readerDone
	resp, err := client.Get(s.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var report map[string]Summary
	if err = json.NewDecoder(resp.Body).Decode(&report); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"/health", "/query"} {
		r := report[route]
		if r.Total != 500 || r.Count != 256 || r.Errors != 0 {
			t.Fatalf("%s %+v", route, r)
		}
	}
	t.Log("20 concurrent clients, 1000 HTTP requests, 500 per route, 256 retained per route")
}
