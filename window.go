package main

import (
	"sort"
	"sync"
	"time"
)

// Each route has a fixed-size ring of completed requests. All times in JSON
// are microseconds. Counters span the lifetime of this process.
type Sample struct {
	ID      uint64 `json:"request_id"`
	Latency int64  `json:"latency_us"`
	Status  int    `json:"status"`
}
type Summary struct {
	Total   uint64 `json:"total"`
	Count   int    `json:"window_count"`
	Errors  int    `json:"window_5xx"`
	P50     int64  `json:"p50_us"`
	P95     int64  `json:"p95_us"`
	P99     int64  `json:"p99_us"`
	Slowest Sample `json:"slowest"`
	Alert   bool   `json:"high_p95"`
}

type Window struct {
	mu      sync.Mutex
	samples []Sample
	next    int
	total   uint64
}

func newWindow(n int) *Window {
	if n < 1 {
		panic("nonpositive window size")
	}
	return &Window{samples: make([]Sample, n)}
}

func (w *Window) add(s Sample) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.samples[w.next] = s
	w.next = (w.next + 1) % len(w.samples)
	w.total++
}

// Copy under the lock, then sort the private snapshot. Requests do not
// need to wait for the O(k log k) sort. k is the number of retained samples.
func (w *Window) snapshot(limit time.Duration) Summary {
	w.mu.Lock()
	total := w.total
	n := min(total, uint64(len(w.samples)))
	items := append([]Sample(nil), w.samples[:n]...)
	w.mu.Unlock()

	out := Summary{Total: total, Count: len(items)}
	if len(items) == 0 {
		return out
	}
	for _, entry := range items {
		if entry.Status >= 500 {
			out.Errors++
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Latency < items[j].Latency })
	// Nearest rank: ceil(p*n/100) is one-based.
	percentile := func(p int) int64 { return items[(p*len(items)+99)/100-1].Latency }
	out.P50 = percentile(50)
	out.P95 = percentile(95)
	out.P99 = percentile(99)
	out.Slowest = items[len(items)-1]
	out.Alert = out.Count >= 20 && out.P95 >= limit.Microseconds()
	return out
}
