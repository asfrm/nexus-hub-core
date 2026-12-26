package scheduler

import (
	"io"
	"net/http"
	"net/http/httptest"
	"nexus-hub-core/api"
	"nexus-hub-core/db"
	"nexus-hub-core/dispatcher"
	"nexus-hub-core/printer/moonraker"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAutoDispatch(t *testing.T) {
	t.Chdir(t.TempDir())
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	var calls atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/printer/objects/query":
			io.WriteString(w, `{"result":{"status":{"print_stats":{"state":"standby"}}}}`)
		case "/server/files/upload":
			calls.Add(1)
			f, h, e := r.FormFile("file")
			if e != nil {
				t.Error(e)
				w.WriteHeader(400)
				return
			}
			defer f.Close()
			b, e := io.ReadAll(f)
			if e != nil || string(b) != "G1 X1" || h.Filename != "one.gcode" || r.FormValue("print") != "true" {
				t.Error("wrong upload")
			}
			w.WriteHeader(201)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer mock.Close()
	host := strings.TrimPrefix(mock.URL, "http://")
	d, e := db.NewDatabase("hub.db")
	must(e)
	defer d.Conn.Close()
	must(d.CreateCluster("farm", "M"))
	must(d.AddPrinter(1, "mock", host, "MOONRAKER", "", "", "", "", "", "", ""))
	must(d.AddSpool("PLA", "blue", "#0000ff", 100, 100, 1))
	must(os.Mkdir("uploads", 0755))
	must(os.WriteFile("uploads/one.gcode", []byte("G1 X1"), 0600))
	must(d.EnqueueReviewed("one.gcode", "PLA", "M", 30, 10, "", db.Review{AutoEligible: true}))
	status, e := moonraker.GetStatus(host)
	must(e)
	must(d.Observe(1, status.State, status.Filename))
	hub := api.NewHub()
	s := NewScheduler(d, hub, dispatcher.New(t.Context(), d, hub))
	must(d.SetAuto(true))
	s.runScheduler()
	check := func(want string) {
		t.Helper()
		j, e := d.GetJobByID(1)
		must(e)
		if j.Status != want {
			t.Fatalf("want %s got %s", want, j.Status)
		}
	}
	check("PENDING")
	// A lower-wear Bambu printer cannot accept this raw G-code file.
	must(d.AddPrinter(1, "bambu", "localhost", "BAMBULAB", "", "", "", "", "", "", ""))
	must(d.Observe(2, "idle", ""))
	must(d.Arm(2))
	must(d.Arm(1))
	jobs, e := d.GetPendingJobs()
	must(e)
	clusters, e := d.GetClustersWithPrinters()
	must(e)
	if !s.tryAssignJobWithWearLeveling(jobs[0], clusters, map[int64]float64{1: 10, 2: 0}) {
		t.Fatal("compatible printer skipped")
	}
	for until := time.Now().Add(3 * time.Second); time.Now().Before(until); {
		j, e := d.GetJobByID(1)
		must(e)
		if j.Status == "STARTING" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	check("STARTING")
	must(d.Observe(1, "complete", "one.gcode"))
	check("STARTING")
	must(d.Observe(1, "printing", "one.gcode"))
	check("PRINTING")
	must(d.Observe(1, "complete", "other.gcode"))
	check("PRINTING")
	for range 2 {
		must(d.Observe(1, "complete", "one.gcode"))
	}
	check("COMPLETED")
	h, e := d.GetPrintHistory(10)
	must(e)
	sp, e := d.GetSpools()
	must(e)
	if len(h) != 1 || len(sp) != 1 || sp[0].Remaining != 90 || calls.Load() != 1 || d.Ready(1) {
		t.Fatalf("history=%v spools=%v uploads=%d", h, sp, calls.Load())
	}
}

func TestAutoDispatchSkipsIneligibleQueueHead(t *testing.T) {
	t.Chdir(t.TempDir())
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	uploads := make(chan string, 10)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/server/files/upload":
			f, h, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			f.Close()
			uploads <- h.Filename
			w.WriteHeader(201)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer mock.Close()
	d, err := db.NewDatabase("hub.db")
	must(err)
	defer d.Conn.Close()
	must(d.CreateCluster("farm", "M"))
	must(d.AddPrinter(1, "mock", strings.TrimPrefix(mock.URL, "http://"), "MOONRAKER", "", "", "", "", "", "", ""))
	must(d.Observe(1, "standby", ""))
	must(d.Arm(1))
	must(os.Mkdir("uploads", 0755))
	for _, name := range []string{"blocked.gcode", "one.gcode"} {
		must(os.WriteFile("uploads/"+name, []byte("G1 X1"), 0600))
	}
	must(d.EnqueueReviewed("blocked.gcode", "PLA", "M", 30, 0, "", db.Review{Blocked: true}))
	must(d.EnqueueReviewed("one.gcode", "PLA", "M", 30, 0, "", db.Review{AutoEligible: true}))
	jobs, err := d.GetPendingJobs()
	must(err)
	if len(jobs) != 2 || jobs[0].AutoEligible || !jobs[1].AutoEligible {
		t.Fatalf("unexpected queue order or eligibility: %+v", jobs)
	}
	hub := api.NewHub()
	manager := dispatcher.New(t.Context(), d, hub)
	defer manager.Drain(time.Second)
	s := NewScheduler(d, hub, manager)
	must(d.SetAuto(true))
	s.runScheduler()
	select {
	case name := <-uploads:
		if name != "one.gcode" {
			t.Fatalf("uploaded %s", name)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("eligible job was not uploaded")
	}
	s.runScheduler()
	manager.Drain(time.Second)
	select {
	case name := <-uploads:
		t.Fatalf("unexpected additional upload %s", name)
	default:
	}
	blocked, err := d.GetJobByID(jobs[0].ID)
	must(err)
	if blocked.Status != "PENDING" {
		t.Fatalf("blocked job status = %s", blocked.Status)
	}
}
