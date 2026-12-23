# PulseTrace

PulseTrace measures HTTP handler latency and server errors separately for two simulated routes. Each route keeps its most recent 256 samples by default. The metrics endpoint reports p50, p95, p99 and an alert flag. Requires Go 1.22 or newer and uses only the standard library.

**Concurrency test.** In the [HTTP load test](monitor_test.go), 20 clients complete 1,000 requests, split evenly between the two routes. The test checks total requests and the number of samples retained per route.

## Run in PowerShell

From this directory, run the tests and a reproducible in-process incident.

```powershell
go test -count=1 -v .
go run . -demo
```

The demo makes 40 health checks and 40 simulated queries. Four queries take about 100 ms and return 503. With the default 75 ms threshold the query alert should switch on. A very busy computer can change timings. The measured values in demo-output.json are an example.

Start the live server separately.

```powershell
go run . -port 8083 -window 256 -threshold 75ms
```

Use another terminal for these commands. If port 8083 is in use, change it in both places.

```powershell
1..20 | ForEach-Object {
  Invoke-RestMethod 'http://127.0.0.1:8083/query?delay_ms=90' | Out-Null
}
Invoke-RestMethod 'http://127.0.0.1:8083/health'
Invoke-RestMethod 'http://127.0.0.1:8083/metrics' | ConvertTo-Json -Depth 5
```

Press Ctrl+C in the server terminal to stop. DB_LATENCY_MS sets the default simulated delay. The query parameter takes precedence. Invalid delays or delays outside 0 to 2,000 ms fall back to 25 ms. Append &fail=1 to the quoted query URL to simulate a 503 response.

## How the monitor works

1. Each [ring buffer](window.go) overwrites its oldest sample when full. A three-slot ring that receives 10, 20, 30 and 40 retains 20, 30 and 40.
2. One mutex protects each ring. A writer does constant work. A reader copies up to k samples under the mutex, then sorts its independent copy in O(k log k) time.
3. For 20 sorted samples, the nearest-rank p95 is the 19th value. One slow request in a window of 20 can leave p95 unchanged.
4. The [handler timer](main.go) excludes JSON output and network transfer. Times are truncated to microseconds, so very fast health checks can read zero.
5. Total counts track completed handler work since startup. Percentiles, 5xx counts and the slowest request ID cover only the latest window. An alert needs at least 20 samples. A window smaller than 20 cannot trigger it.

## Limits

This service measures its own simulated routes. It has no persistent storage or cross-service tracing. It takes one snapshot at a time, so two route totals can reflect slightly different instants. Changing the window size changes how quickly an incident disappears from the metrics.
