package dispatcher

import (
	"context"
	"net/http"
	"net/http/httptest"
	"nexus-hub-core/api"
	"nexus-hub-core/db"
	"nexus-hub-core/internal/printersim"
	"nexus-hub-core/printer/moonraker"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLostAcknowledgement(t *testing.T) {
	t.Chdir(t.TempDir())
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer mock.Close()
	d, e := db.NewDatabase("test.db")
	if e != nil {
		t.Fatal(e)
	}
	defer d.Conn.Close()
	hub := api.NewHub()
	for _, e := range []error{os.Mkdir("uploads", 0755), os.WriteFile("uploads/test.gcode", []byte("G1 X1"), 0600), d.CreateCluster("c", "M"), d.AddPrinter(1, "p", strings.TrimPrefix(mock.URL, "http://"), "MOONRAKER", "", "", "", "", "", "", ""), d.AddPrintJob("test.gcode", "PLA", "M", 1), d.Observe(1, "IDLE", ""), New(t.Context(), d, hub).Dispatch(1, 1, 1, false, false, nil)} {
		if e != nil {
			t.Fatal(e)
		}
	}
	select {
	case <-hub.GetInternalChan():
	case <-time.After(5 * time.Second):
		t.Fatal("dispatch timeout")
	}
	j, e := d.GetJobByID(1)
	if e != nil || j.Status != "UNCERTAIN" || d.Available(1) {
		t.Fatal(j, e)
	}
}

func TestBusyBambuDoesNotReserve(t *testing.T) {
	d, err := db.NewDatabase(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Conn.Close()
	for _, err := range []error{
		d.CreateCluster("farm", "M"),
		d.AddPrinter(1, "p", "localhost", "BAMBULAB", "", "", "", "", "", "", ""),
		d.AddPrintJob("one.gcode.3mf", "PLA", "M", 1),
		d.Observe(1, "idle", ""), d.Arm(1),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	bambuSlot <- struct{}{}
	defer func() { <-bambuSlot }()
	if err := New(t.Context(), d, api.NewHub()).Dispatch(1, 1, 1, false, false, nil); err != db.ErrConflict {
		t.Fatal(err)
	}
	j, err := d.GetJobByID(1)
	if err != nil || j.Status != "PENDING" || !d.Ready(1) {
		t.Fatal(j, err)
	}
}

func TestDroppedAckAcrossRestart(t *testing.T) {
	t.Chdir(t.TempDir())
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	device := &printersim.Moonraker{DropNextAck: true}
	server := httptest.NewServer(device)
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "http://")
	d, err := db.NewDatabase("restart.db")
	must(err)
	defer func() {
		if d != nil {
			d.Conn.Close()
		}
	}()
	must(os.Mkdir("uploads", 0700))
	must(os.WriteFile("uploads/job.gcode", []byte("G1 X1"), 0600))
	must(d.CreateCluster("c", "M"))
	must(d.AddPrinter(1, "p", host, "MOONRAKER", "", "", "", "", "", "", ""))
	must(d.AddPrintJob("job.gcode", "PLA", "M", 1))
	must(d.Observe(1, "idle", ""))
	hub := api.NewHub()
	must(New(t.Context(), d, hub).Dispatch(1, 1, 1, false, false, nil))
	select {
	case <-hub.GetInternalChan():
	case <-time.After(5 * time.Second):
		t.Fatal("dispatch timeout")
	}
	check := func(want string) {
		t.Helper()
		j, err := d.GetJobByID(1)
		must(err)
		if j.Status != want || device.Uploads() != 1 {
			t.Fatal(j.Status, device.Uploads())
		}
	}
	check("UNCERTAIN")
	must(d.Conn.Close())
	d, err = db.NewDatabase("restart.db")
	must(err)
	must(d.Observe(1, "idle", ""))
	if d.Available(1) || New(t.Context(), d, hub).Dispatch(1, 1, 1, false, false, nil) == nil {
		t.Fatal("unsafe replay")
	}
	check("UNCERTAIN")
	poll := func() { s, err := moonraker.GetStatus(host); must(err); must(d.Observe(1, s.State, s.Filename)) }
	poll()
	check("PRINTING")
	device.Observe("complete", "job.gcode")
	poll()
	poll()
	check("COMPLETED")
	history, err := d.GetPrintHistory(10)
	must(err)
	if len(history) != 1 {
		t.Fatal(history)
	}
}

func TestShutdownDuringUpload(t *testing.T) {
	for _, ack := range []bool{true, false} {
		name := "timeout"
		if ack {
			name = "acknowledged"
		}
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			started, release := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					t.Error(err)
					return
				}
				if calls.Add(1) == 1 {
					close(started)
				}
				select {
				case <-release:
					w.WriteHeader(201)
				case <-r.Context().Done():
				}
			}))
			defer server.Close()
			defer func() {
				select {
				case <-release:
				default:
					close(release)
				}
			}()
			d, err := db.NewDatabase("state.db")
			must(err)
			defer d.Conn.Close()
			must(os.Mkdir("uploads", 0700))
			must(os.WriteFile("uploads/b.gcode", []byte("G1 X1"), 0600))
			must(d.CreateCluster("c", "M"))
			second := httptest.NewServer(server.Config.Handler)
			defer second.Close()
			for i, name := range []string{"b", "c"} {
				id := int64(i + 1)
				must(d.AddPrinter(1, name, strings.TrimPrefix([]string{server.URL, second.URL}[i], "http://"), "MOONRAKER", "", "", "", "", "", "", ""))
				must(d.AddPrintJob(name+".gcode", "PLA", "M", 1))
				must(d.Observe(id, "idle", ""))
			}
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			m := New(ctx, d, api.NewHub())
			must(m.Dispatch(1, 1, 1, false, false, nil))
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("upload did not start")
			}
			stop()
			if m.Dispatch(2, 1, 2, false, false, nil) != db.ErrConflict {
				t.Fatal("admitted during shutdown")
			}
			if ack {
				close(release)
				m.Drain(time.Second)
			} else {
				m.Drain(20 * time.Millisecond)
			}
			j, err := d.GetJobByID(1)
			must(err)
			if (ack && j.Status != "STARTING") || (!ack && j.Status != "UNCERTAIN") {
				t.Fatal(j.Status)
			}
			must(d.Conn.Close())
			reopened, err := db.NewDatabase("state.db")
			must(err)
			defer reopened.Conn.Close()
			must(reopened.Observe(1, "idle", ""))
			j, err = reopened.GetJobByID(1)
			must(err)
			if j.Status != "UNCERTAIN" || reopened.Available(1) || reopened.Requeue(1) == nil || calls.Load() != 1 {
				t.Fatal(j, calls.Load())
			}
		})
	}
}
