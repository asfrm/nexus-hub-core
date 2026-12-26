package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nexus-hub-core/api"
	"nexus-hub-core/db"
	"nexus-hub-core/dispatcher"
	"nexus-hub-core/internal/printersim"
	"nexus-hub-core/printer"
)

const soakPrinters = 100
const soakPollInterval = 5 * time.Second

type soakDevice struct {
	mock  printersim.Moonraker
	polls atomic.Int64
	mu    sync.Mutex
	job   string
	hits  int
	extra int
}

func (d *soakDevice) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/server/files/upload" {
		f, header, err := r.FormFile("file")
		d.mu.Lock()
		if err == nil && header.Filename == d.job {
			d.hits++
		} else {
			d.extra++
		}
		d.mu.Unlock()
		if err == nil {
			f.Close()
		}
	}
	d.mock.ServeHTTP(w, r)
	if r.URL.Path == "/printer/objects/query" {
		d.polls.Add(1)
	}
}

// A fixed-size millisecond histogram retains memory independent of test duration.
type soakReadStats struct {
	buckets [3001]int64
	count   int64
	first   error
}

func (s *soakReadStats) record(elapsed time.Duration, err error) {
	if s.first == nil && err != nil {
		s.first = err
	}
	s.count++
	ms := (elapsed + time.Millisecond - 1) / time.Millisecond
	s.buckets[min(int(ms), len(s.buckets)-1)]++
}

func (s *soakReadStats) percentile(p int64) time.Duration {
	rank := (p*s.count + 99) / 100
	var count int64
	for ms, samples := range s.buckets {
		count += samples
		if count >= rank {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return 0
}

type soakLog struct{ io.Writer }

func (w soakLog) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("[MOONRAKER POLLER] Failed to get status for scale-offline-")) &&
		bytes.Contains(p, []byte("HTTP status 503")) {
		return len(p), nil
	}
	return w.Writer.Write(p)
}

func TestFleetSoak(t *testing.T) {
	value := os.Getenv("NEXUS_SOAK_DURATION")
	if value == "" {
		t.Skip("set NEXUS_SOAK_DURATION to opt in")
	}
	duration, err := time.ParseDuration(value)
	if err != nil || duration < 10*time.Second {
		t.Fatalf("NEXUS_SOAK_DURATION must be at least 10s, got %q", value)
	}
	t.Chdir(t.TempDir())
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir("uploads", 0700))
	database, err := db.NewDatabase("soak.db")
	must(err)
	defer database.Conn.Close()

	logOutput := log.Writer()
	log.SetOutput(soakLog{logOutput})
	defer log.SetOutput(logOutput)

	must(database.CreateCluster("scale", "M"))
	var fleet [soakPrinters]soakDevice
	for i := range fleet {
		device := &fleet[i]
		name := fmt.Sprintf("scale-%03d", i)
		switch {
		case i >= 90:
			name = fmt.Sprintf("scale-offline-%03d", i)
			device.mock.Observe("offline", "")
		case i >= 70:
			device.mock.Observe("printing", "external.gcode")
		default:
			device.mock.Observe("standby", "")
		}
		server := httptest.NewServer(device)
		defer server.Close()
		must(database.AddPrinter(1, name, strings.TrimPrefix(server.URL, "http://"), "MOONRAKER", "", "", "", "", "", "", ""))
		must(database.AddPrintJob(fmt.Sprintf("backlog-%03d.gcode", i), "PLA", "M", 1))
	}

	ctx, cancel := context.WithCancel(t.Context())
	hub := api.NewHub()
	defer hub.Close()
	manager := dispatcher.New(ctx, database, hub)
	poller := printer.NewPoller(database, hub)
	apiServer := httptest.NewServer(protect(routes(database, hub, manager), soakKey))
	defer apiServer.Close()
	client := apiServer.Client()
	client.Timeout = 3 * time.Second

	var pollerDone sync.WaitGroup
	pollerDone.Go(func() { poller.Start(ctx) })
	defer func() {
		cancel()
		pollerDone.Wait()
		manager.Drain(5 * time.Second)
	}()

	must(soakWait(ctx, 15*time.Second, func() (bool, error) {
		clusters, err := database.GetClustersWithPrinters()
		if err != nil {
			return false, err
		}
		var idle, active, offline int
		for _, p := range clusters[0].Printers {
			switch p.Status {
			case "IDLE":
				idle++
			case "PRINTING":
				active++
			case "OFFLINE":
				offline++
			}
		}
		return idle == 70 && active == 20 && offline == 10, nil
	}))

	baselinePolls := soakPollCounts(&fleet)
	var mem runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&mem)
	baseHeap, baseGoroutines := mem.HeapAlloc, runtime.NumGoroutine()
	peakHeap, peakGoroutines := baseHeap, baseGoroutines
	start := time.Now()
	fmt.Printf("soak platform=%s/%s go=%s logical_cpus=%d gomaxprocs=%d duration=%s printers=%d\n",
		runtime.GOOS, runtime.GOARCH, runtime.Version(), runtime.NumCPU(), runtime.GOMAXPROCS(0), duration, len(fleet))

	stopReads := make(chan struct{})
	var reads sync.WaitGroup
	paths := []string{"/api/clusters", "/api/queue", "/api/health"}
	stats := make([]soakReadStats, len(paths))
	for i, path := range paths {
		reads.Go(func() {
			tick := time.NewTicker(250 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-stopReads:
					return
				case <-tick.C:
					begin := time.Now()
					err := soakRead(client, apiServer.URL, path)
					// Measure through response validation, including reading the body.
					stats[i].record(time.Since(begin), err)
				}
			}
		})
	}
	defer func() {
		close(stopReads)
		reads.Wait()
		for i, path := range paths {
			s := &stats[i]
			t.Logf("%s requests=%d p50=%s p95=%s (millisecond buckets)", path, s.count, s.percentile(50), s.percentile(95))
			if s.first != nil || s.count == 0 {
				t.Errorf("%s reads=%d first error=%v", path, s.count, s.first)
			}
		}
	}()

	sample := time.NewTicker(time.Second)
	defer sample.Stop()
	repeat := time.NewTicker(30 * time.Second)
	defer repeat.Stop()
	end := time.NewTimer(duration)
	defer end.Stop()

	completed := 0
	next := make(chan error, 1)
	dispatch := func(number int) {
		// The coordinator waits for this job before scheduling another.
		go func() { next <- soakDispatch(ctx, database, client, apiServer.URL, &fleet[0], number) }()
	}
	dispatch(1)
	inFlight := true
	finished := false
	for !finished || inFlight {
		select {
		case <-end.C:
			finished = true
		case err := <-next:
			inFlight = false
			if err != nil {
				t.Error(err)
				finished = true
			} else {
				completed++
			}
		case <-repeat.C:
			if !finished && !inFlight {
				dispatch(completed + 1)
				inFlight = true
			}
			fmt.Printf("soak elapsed=%s jobs=%d heap_bytes=%d goroutines=%d\n", time.Since(start).Round(time.Second), completed, mem.HeapAlloc, runtime.NumGoroutine())
		case <-sample.C:
			runtime.ReadMemStats(&mem)
			peakHeap = max(peakHeap, mem.HeapAlloc)
			peakGoroutines = max(peakGoroutines, runtime.NumGoroutine())
		}
	}

	elapsed := time.Since(start)
	// Allow one partial poll period at the measurement boundaries.
	expected := max(0, int64(elapsed/soakPollInterval)-1)
	counts := soakPollCounts(&fleet)
	var polls, missed, minPolls, maxPolls int64
	minPolls = counts[0] - baselinePolls[0]
	for i, count := range counts {
		count -= baselinePolls[i]
		polls += count
		missed += max(0, expected-count)
		minPolls = min(minPolls, count)
		maxPolls = max(maxPolls, count)
	}
	runtime.GC()
	runtime.ReadMemStats(&mem)
	t.Logf("elapsed=%s polls=%d per_printer=%d..%d expected_min_per_printer=%d missed_polls=%d",
		elapsed.Round(time.Millisecond), polls, minPolls, maxPolls, expected, missed)
	t.Logf("heap_bytes baseline=%d sampled_peak=%d final=%d goroutines baseline=%d sampled_peak=%d final=%d",
		baseHeap, peakHeap, mem.HeapAlloc, baseGoroutines, peakGoroutines, runtime.NumGoroutine())
	for i := range fleet {
		device := &fleet[i]
		device.mu.Lock()
		extra := device.extra
		device.mu.Unlock()
		want := 0
		if i == 0 {
			want = completed
		}
		if uploaded := device.mock.Uploads(); uploaded != want || extra != 0 {
			t.Errorf("printer=%d physical submissions=%d unexpected=%d expected=%d", i+1, uploaded, extra, want)
		}
	}
	if completed == 0 {
		t.Error("no jobs completed")
	}
	t.Logf("physical submissions=%d completed_jobs=%d", fleet[0].mock.Uploads(), completed)
	if missed != 0 {
		t.Errorf("missed %d scheduled polls", missed)
	}
}

const soakKey = "fixture-only-scale-key"

func soakPollCounts(fleet *[soakPrinters]soakDevice) [soakPrinters]int64 {
	var counts [soakPrinters]int64
	for i := range fleet {
		counts[i] = fleet[i].polls.Load()
	}
	return counts
}

func soakRead(client *http.Client, base, path string) error {
	req, err := http.NewRequest(http.MethodGet, base+path, nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth("nexus", soakKey)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s returned %d", path, resp.StatusCode)
	}
	if path == "/api/clusters" {
		var clusters []db.Cluster
		if err := json.NewDecoder(resp.Body).Decode(&clusters); err != nil {
			return err
		}
		if len(clusters) != 1 || len(clusters[0].Printers) != soakPrinters {
			return fmt.Errorf("incomplete fleet in %s response", path)
		}
		return nil
	}
	var object map[string]json.RawMessage
	return json.NewDecoder(resp.Body).Decode(&object)
}

func soakWait(ctx context.Context, timeout time.Duration, check func() (bool, error)) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		ok, err := check()
		if ok || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

func soakDispatch(ctx context.Context, database *db.Database, client *http.Client, base string, device *soakDevice, number int) error {
	filename := fmt.Sprintf("soak-%06d.gcode", number)
	if err := os.WriteFile("uploads/"+filename, []byte("G1 X1\n"), 0600); err != nil {
		return err
	}
	defer os.Remove("uploads/" + filename)
	if err := database.AddPrintJob(filename, "PLA", "M", 1); err != nil {
		return err
	}
	var id int64
	if err := database.Conn.QueryRow("SELECT id FROM print_jobs WHERE filename=?", filename).Scan(&id); err != nil {
		return err
	}
	device.mu.Lock()
	device.job = filename
	device.hits = 0
	device.mu.Unlock()
	assign := func() int {
		body := fmt.Sprintf(`{"job_id":%d,"cluster_id":1,"printer_id":1}`, id)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/jobs/assign", strings.NewReader(body))
		if err != nil {
			return 0
		}
		req.SetBasicAuth("nexus", soakKey)
		resp, err := client.Do(req)
		if err != nil {
			return 0
		}
		defer resp.Body.Close()
		io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	first := make(chan int, 1)
	go func() { first <- assign() }()
	second := assign()
	other := <-first
	if min(second, other) != http.StatusAccepted || max(second, other) != http.StatusConflict {
		return fmt.Errorf("job %d assignments returned %d and %d", id, second, other)
	}
	for _, want := range []string{"PRINTING", "COMPLETED"} {
		if err := soakWait(ctx, 12*time.Second, func() (bool, error) {
			job, err := database.GetJobByID(id)
			return job.Status == want, err
		}); err != nil {
			return fmt.Errorf("job %d waiting for %s: %w", id, want, err)
		}
		if want == "PRINTING" {
			device.mock.Observe("complete", filename)
		}
	}
	device.mu.Lock()
	uploads := device.hits
	device.mu.Unlock()
	fmt.Printf("soak job_id=%d printer_id=1 submissions=%d\n", id, uploads)
	if uploads != 1 {
		return fmt.Errorf("job %d received %d physical submissions", id, uploads)
	}
	return nil
}
