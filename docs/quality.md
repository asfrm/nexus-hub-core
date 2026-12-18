# Quality baseline

Measured on Windows amd64 with Go 1.26.12, Ryzen 9 5900HX, 16 logical processors and temporary SQLite databases. The starting revision was 3030465. The test changes do not change production dispatch code.

| Statement coverage | Before | After |
|---|---:|---:|
| All packages | 31.0% | 33.8% |
| API hub | 0.0% | 89.2% |
| Printer poller | 0.0% | 15.4% |
| Dispatcher | 62.4% | 65.3% |
| Database | 57.8% | 57.8% |
| Scheduler | 63.5% | 63.5% |
| Web | 30.7% | 30.7% |

Go's default package-local coverage includes the debug harness. Calls from other packages do not add to a package's own percentage. For example, Moonraker reports zero direct coverage even though the simulator exercises the client. The initial CI minimum is 33.0% to allow minor platform differences. Raise it as direct tests grow.

## Reproduce

```sh
go test -count=1 -coverprofile=coverage.out ./...
go tool cover -func=coverage.out
go test -race -count=1 ./...
go test -run '^$' -bench . -benchmem -benchtime=500ms -count=3 ./db ./web
```

| Benchmark | Median time | Observed range | Median bytes/op | Allocations/op |
|---|---:|---:|---:|---:|
| ObserveIdle | 474.591 µs | 469.727–489.677 µs | 831 | 25 |
| Queue100 | 287.601 µs | 283.738–293.445 µs | 34,120 | 528 |

These are medians of three run averages. ObserveIdle commits one idle observation. Queue100 authenticates an in-process request, reads 50 of 100 pending jobs and checks the response including the more flag. It includes recorder and body conversion overhead. Neither measures network latency, concurrent fleet throughput or sustained memory growth. CI requires both benchmarks to run and saves reports for 14 days. Compare timing on equivalent machines before treating a change as a regression.

## Reuse the simulator

Use internal/printersim from an in-module test. Each instance has isolated state. Bind to a dynamic loopback port and close it during cleanup.

```go
device := &printersim.Moonraker{DropNextAck: true}
server := httptest.NewServer(device)
t.Cleanup(server.Close)
host := strings.TrimPrefix(server.URL, "http://")
device.Observe("standby", "")
status, err := moonraker.GetStatus(host)
if err != nil || status.State != "standby" {
    t.Fatal(status, err)
}
```

The first accepted upload stores the filename and drops the HTTP reply. Uploads() exposes the count. Set Observe("offline", "") for a 503, then restore a named printing or complete observation. TestDroppedAckAcrossRestart demonstrates reopening SQLite and applying duplicate completion. TestDisconnectClearsReadiness verifies that a reconnected device needs new clearance.

Use printersim.Bambu as a sequential SDK submitter. Inspect Calls, Filename, Data, Plate, Slots, AMS, Calibrate and Bed. Set Err before submission to return a failure after reading the payload. See printer/bambu/bambu_test.go. The separate debug/tester program uses fixed ports and a stress workload. Do not run it against live devices.
