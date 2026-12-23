package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync/atomic"
	"time"
)

func delay(raw string) time.Duration {
	ms, err := strconv.Atoi(raw)
	if err != nil || ms < 0 || ms > 2000 {
		return 25 * time.Millisecond
	}
	return time.Duration(ms) * time.Millisecond
}

func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

type Monitor struct {
	routes      map[string]*Window
	ids         atomic.Uint64
	base, limit time.Duration
}

// Retain the two routes from the original simulator. The map never grows
// from user-controlled paths. The metrics route does not measure itself.
func monitor(n int, base, limit time.Duration) *Monitor {
	return &Monitor{routes: map[string]*Window{"/health": newWindow(n), "/query": newWindow(n)}, base: base, limit: limit}
}

func (m *Monitor) report() map[string]Summary {
	result := make(map[string]Summary)
	for route, window := range m.routes {
		result[route] = window.snapshot(m.limit)
	}
	return result
}

func (m *Monitor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "GET required", 405)
		return
	}
	if r.URL.Path == "/metrics" {
		reply(w, 200, m.report())
		return
	}
	window, ok := m.routes[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}

	start := time.Now()
	id := m.ids.Add(1)
	status := 200
	data := map[string]any{"service": "database-service", "request_id": id}
	if r.URL.Path == "/health" {
		data["status"] = "healthy"
	} else {
		wait := m.base
		if raw := r.URL.Query().Get("delay_ms"); raw != "" {
			wait = delay(raw)
		}
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-r.Context().Done():
			return // abandoned requests are not counted
		case <-timer.C:
		}
		if r.URL.Query().Get("fail") == "1" {
			status = 503
			data["error"] = "simulated database failure"
		} else {
			data["result"] = "query successful"
		}
		data["latency_ms"] = wait.Milliseconds()
	}
	// Time handler work only, excluding JSON encoding and network transfer.
	window.add(Sample{ID: id, Latency: time.Since(start).Microseconds(), Status: status})
	reply(w, status, data)
}

func main() {
	demo := flag.Bool("demo", false, "run a small in-process incident and exit")
	n := flag.Int("window", 256, "samples per route (1 to 10000)")
	limit := flag.Duration("threshold", 75*time.Millisecond, "p95 threshold")
	port := flag.Int("port", 8083, "local TCP port")
	flag.Parse()
	if *n < 1 || *n > 10000 || *limit < time.Microsecond || *port < 1 || *port > 65535 {
		log.Fatal("invalid settings")
	}
	m := monitor(*n, delay(os.Getenv("DB_LATENCY_MS")), *limit)
	if *demo {
		// A fixed incident. Use default window and threshold for the documented result.
		for i := 0; i < 40; i++ {
			path := "/query?delay_ms=1"
			if i >= 36 {
				path = "/query?delay_ms=100&fail=1"
			}
			for _, url := range []string{"/health", path} {
				m.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", url, nil))
			}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(m.report()); err != nil {
			log.Fatal(err)
		}
		return
	}
	host := "127.0.0.1:" + strconv.Itoa(*port)
	s := &http.Server{Addr: host, Handler: m, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 6 * time.Second, IdleTimeout: 30 * time.Second}
	log.Print("Local simulator at http://", host, "/metrics")
	log.Fatal(s.ListenAndServe())
}
