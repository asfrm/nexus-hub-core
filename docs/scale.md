# Isolated fleet soak

Run the opt-in Core soak on a dedicated host or during a maintenance window. It opens 100 ephemeral loopback printer listeners and one loopback dashboard API listener. It uses a temporary SQLite database, temporary uploads and a test-only API key. It needs no physical printers, existing deployment, or dashboard browser.

From the Core checkout, capture the revision, local changes, hardware and Go version alongside the test output. The example uses two Go scheduler threads. Use the same setting when comparing runs.

```bash
set -o pipefail
{
  date -u
  git rev-parse HEAD
  git status --short
  uname -srmo
  lscpu | awk -F: '/^Model name:|^CPU\(s\):/ { print }'
  free -h
  go version
  GOMAXPROCS=2 NEXUS_SOAK_DURATION=24h go test -count=1 -timeout 25h ./web -run '^TestFleetSoak$' -v
} | tee fleet-soak.log
```

For a smoke run, set `NEXUS_SOAK_DURATION=15s` and use `-timeout 50s`. If the Go build cache is read-only, set `GOCACHE` to a writable temporary directory. The test needs permission to open and connect to loopback TCP sockets.

## Workload

- The production poller uses its five-second cadence against 70 idle, 20 printing and 10 offline Moonraker simulations. Offline devices return HTTP 503. Polling still counts those requests, and the harness suppresses only those expected 503 log lines.
- Three concurrent readers send authenticated HTTP requests to `/api/clusters`, `/api/queue` and `/api/health` every 250 ms, up to 12 requests per second. SQLite starts with 100 pending jobs. Cluster reads check that all 100 printers are present.
- At the start and every 30 seconds, two clients compete to assign the same new job to a dedicated idle simulator through `/api/jobs/assign`. The test requires one accepted request and one conflict, one submission with the exact job filename, and observed transitions to printing and completed. A job already underway can finish after the requested duration.

## Reading the result

- Route-specific p50 and p95 measure elapsed time through response decoding. Values round up to whole milliseconds and use a fixed-size histogram with an overflow bucket at three seconds. Compare with dashboard client deadlines before setting a performance budget.
- The run reports Go heap allocation and goroutines at baseline and completion, plus peaks from one-second samples. Baseline and final heap readings follow a garbage collection. Thirty-second progress samples expose sustained growth. Heap excludes native allocations and OS page cache.
- Missed polls count per-printer request shortfalls against the five-second schedule, with one tick allowed at the measurement boundaries. This count measures requests seen by simulators, including intentional 503s. The initial warmup checks that the database reflects all three state groups.
- Each job logs its submission count. The final physical submission total must match completed jobs. Unexpected filenames or uploads on other printers, assignment conflicts other than the expected competing request, lost reservations, missed polls and failed API reads fail the run.

Retain the measurements with the revision and host record when publishing a sustained result. Compare repeated full-duration runs before setting latency and resource budgets.

## Candidate measurements on 2026-12-23 UTC

The local candidate joined Core main `cbae74e` and dev `cb5c162` with
local changes before release pinning. The SHA-256 digest of the test executable
was `9a3ed177ff34623571b6f13c28e16bbc39f27f0238e082d74ba56079b941d560`. The host ran Go 1.26.8 on
Linux amd64 with an Intel Core i5-9400 and six logical CPUs. GOMAXPROCS was 2.

The 15-second smoke run recorded 300 polls across 100 printers, zero missed
polls, one submission and one completed job. Each endpoint served 60 reads.

| Endpoint | p50 | p95 |
|---|---:|---:|
| Clusters | 2 ms | 3 ms |
| Queue | 1 ms | 3 ms |
| Health | 1 ms | 2 ms |

Heap bytes at baseline, sampled peak and finish were 3,077,448, 6,529,896
and 3,676,344. Goroutine counts were 405, 419 and 415.

An earlier run was suspended for almost six hours. It failed after thawing
with an in-flight job deadline and missed polling intervals. A replacement
24-hour test started at approximately 16:43 UTC under a 50% CPU and 512 MB
memory limit. Only the replacement run contributes to the following results.


## Uninterrupted run completed 2026-12-24 at 16:43:55 UTC

**Passed.** All 100 simulators received exactly 17,280 polls apiece over
24 hours, for 1,728,000 polls with zero missed. The 2,880 jobs completed
with 2,880 submissions. Independent inspection of the log confirmed one
submission per consecutive job ID from 101 through 2980 on printer 1.

| Authenticated route | Reads | p50 | p95 |
|---|---:|---:|---:|
| /api/clusters | 345,600 | 3 ms | 4 ms |
| /api/queue | 345,600 | 2 ms | 4 ms |
| /api/health | 345,600 | 2 ms | 4 ms |

| Resource | Baseline | Sampled peak | Final |
|---|---:|---:|---:|
| Go heap, bytes | 3,074,752 | 7,971,000 | 3,511,112 |
| Goroutines | 405 | 474 | 420 |

Across twelve two-hour windows, mean heap ranged from 5.11 to 5.25 MB
and mean goroutine count from 415.12 to 415.22. Neither showed sustained
growth. The final window had 239 progress samples and each preceding
window had 240. The final sample preceded worker shutdown.

### Provisional budgets for the same host and workload

Require zero missed polls, failed reads, lost reservations and duplicate
submissions. Require one completion for every submitted job. Investigate
any route above 8 ms p95, sampled Go heap above 16 MB, or a two-hour mean
above 450 goroutines. The latency and heap thresholds allow about twice
the observed readings. The goroutine threshold allows short peaks while
flagging sustained growth. Confirm these investigation thresholds with
additional full runs before using them as release gates.

The local log is `fleet-soak-resumed.log`. Its SHA-256 digest is
`30f79835d163d3f392c9abbe4bbdcf450119cebf12b47631e428a3d2963646cd`.
This workload exercised Moonraker simulators. Real printer transfers and
Bambu device behavior still require separate validation.
