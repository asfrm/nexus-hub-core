package db

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Backup

func TestBackup(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "hub.db")
	dst := filepath.Join(dir, "snapshot.db")
	d, e := NewDatabase(src)
	if e != nil {
		t.Fatal(e)
	}
	defer d.Conn.Close()
	seed(t, d)
	if e = Backup(src, dst); e != nil {
		t.Fatal(e)
	}
	if Backup(src, dst) == nil {
		t.Fatal("overwrote backup")
	}
	copy, e := NewDatabase(dst)
	if e != nil {
		t.Fatal(e)
	}
	defer copy.Conn.Close()
	jobs, e := copy.GetPendingJobs()
	if e != nil || len(jobs) != 2 {
		t.Fatal(jobs, e)
	}
}

// Instance

func TestSingleInstance(t *testing.T) {
	path := t.TempDir() + "/hub.db"
	unlock, e := LockInstance(path)
	if e != nil {
		t.Fatal(e)
	}
	if another, e := LockInstance(path); e == nil {
		another()
		unlock()
		t.Fatal("second lock acquired")
	}
	unlock()
	again, e := LockInstance(path)
	if e != nil {
		t.Fatal(e)
	}
	again()
}

// Lifecycle

func seed(t *testing.T, d *Database) {
	t.Helper()
	for _, e := range []error{d.CreateCluster("farm", "M"), d.AddPrinter(1, "p", "localhost", "MOONRAKER", "", "", "", "", "", "", ""), d.AddPrintJob("1.gcode", "PLA", "M", 10), d.AddPrintJob("2.gcode", "PLA", "M", 10)} {
		if e != nil {
			t.Fatal(e)
		}
	}
}
func TestExclusive(t *testing.T) {
	d := fixture(t)
	seed(t, d)
	if d.Reserve(1, 1, 1, false) == nil {
		t.Fatal("unobserved printer")
	}
	if e := d.Observe(1, "idle", ""); e != nil {
		t.Fatal(e)
	}
	if d.Reserve(99, 1, 1, false) == nil || d.Reserve(1, 1, 99, false) == nil || d.Reserve(1, 99, 1, false) == nil {
		t.Fatal("invalid id")
	}
	var wg sync.WaitGroup
	var n atomic.Int32
	for i := range 32 {
		wg.Go(func() {
			if d.Reserve(int64(i%2+1), 1, 1, false) == nil {
				n.Add(1)
			}
		})
	}
	wg.Wait()
	if n.Load() != 1 || d.Available(1) || d.DeleteCluster(1) == nil {
		t.Fatal(n.Load())
	}
}
func TestReopen(t *testing.T) {
	path := t.TempDir() + "/test.db"
	d, e := NewDatabase(path)
	if e != nil {
		t.Fatal(e)
	}
	seed(t, d)
	for _, e := range []error{d.SetAuto(true), d.Observe(1, "IDLE", ""), d.Reserve(1, 1, 1, false), d.Transition(1, "RESERVED", "UPLOADING"), d.Conn.Close()} {
		if e != nil {
			t.Fatal(e)
		}
	}
	d, e = NewDatabase(path)
	if e != nil {
		t.Fatal(e)
	}
	defer d.Conn.Close()
	on, e := d.AutoEnabled()
	if !on || e != nil {
		t.Fatal(e)
	}
	j, e := d.GetJobByID(1)
	if e != nil || j.Status != "UNCERTAIN" || d.Available(1) {
		t.Fatal(j, e)
	}
	if e = d.Observe(1, "standby", ""); e != nil || d.Reserve(2, 1, 1, false) == nil {
		t.Fatal("overlapping dispatch")
	}
	if e = d.Resolve(1); e != nil || !d.Available(1) {
		t.Fatal(e)
	}
}

// Queue

func fixture(t *testing.T) *Database {
	t.Helper()
	d, e := NewDatabase(t.TempDir() + "/test.db")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { d.Conn.Close() })
	return d
}
func TestQueue(t *testing.T) {
	d := fixture(t)
	if e := d.AddPrintJob("old.gcode", "PLA", "M", 30); e != nil {
		t.Fatal(e)
	}
	if _, e := d.Conn.Exec("UPDATE print_jobs SET thumbnail_url=NULL, filament_weight_g=NULL"); e != nil {
		t.Fatal(e)
	}
	if e := d.Enqueue("new.gcode", "PLA", "M", 50, 10, "image"); e != nil {
		t.Fatal(e)
	}
	jobs, e := d.GetPendingJobs()
	if e != nil || len(jobs) != 2 || jobs[0].FilamentWeight != 0 || jobs[1].ThumbnailURL != "image" {
		t.Fatal(jobs, e)
	}
}
func TestRedaction(t *testing.T) {
	b, e := json.Marshal(Printer{Password: "private", Secret: "private", AccessCode: "private", AccessToken: "private", Extra: "private", Username: "private"})
	if e != nil || strings.Contains(string(b), "private") {
		t.Fatal(string(b), e)
	}
}

// Recovery

func uploading(t *testing.T) *Database {
	t.Helper()
	d := fixture(t)
	seed(t, d)
	for _, err := range []error{d.Observe(1, "idle", ""), d.Reserve(1, 1, 1, false), d.Transition(1, "RESERVED", "UPLOADING")} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return d
}
func TestEarlyTelemetryWins(t *testing.T) {
	for _, reply := range []string{"STARTING", "UNCERTAIN"} {
		t.Run(reply, func(t *testing.T) {
			d := uploading(t)
			if e := d.Observe(1, "printing", "folder/1.gcode"); e != nil {
				t.Fatal(e)
			}
			if state, e := d.FinishUpload(1, reply); e != nil || state != "PRINTING" {
				t.Fatal(state, e)
			}
			if e := d.Observe(1, "error", "1.gcode"); e != nil {
				t.Fatal(e)
			}
			if d.Requeue(1) == nil {
				t.Fatal("requeued a previously running job")
			}
			if state, e := d.FinishUpload(1, reply); e != nil || state != "FAILED" {
				t.Fatal(state, e)
			}
		})
	}
}
func TestStartExpiryAndRequeue(t *testing.T) {
	d := uploading(t)
	if _, e := d.FinishUpload(1, "STARTING"); e != nil {
		t.Fatal(e)
	}
	events, e := d.Events(1)
	if e != nil || len(events) != 4 {
		t.Fatal(events, e)
	}
	at := events[0].At
	if e = d.Expire(at.Add(119 * time.Second)); e != nil {
		t.Fatal(e)
	}
	jobs, e := d.RecoveryJobs()
	if e != nil || len(jobs) != 1 || jobs[0].Status != "STARTING" {
		t.Fatal(jobs, e)
	}
	if e = d.Expire(at.Add(120 * time.Second)); e != nil {
		t.Fatal(e)
	}
	jobs, e = d.RecoveryJobs()
	if e != nil || len(jobs) != 1 || jobs[0].Status != "UNCERTAIN" {
		t.Fatal(jobs, e)
	}
	if d.Requeue(1) == nil {
		t.Fatal("replayed unconfirmed start")
	}
	for _, e := range []error{d.Resolve(1), d.Requeue(1), d.Observe(1, "idle", ""), d.SetAuto(true), d.Arm(1)} {
		if e != nil {
			t.Fatal(e)
		}
	}
	if d.Reserve(1, 1, 1, true) == nil {
		t.Fatal("auto replay")
	}
	if e = d.Reserve(1, 1, 1, false); e != nil {
		t.Fatal(e)
	}
	events, e = d.Events(1)
	if e != nil || len(events) != 8 || events[2].Status != "FAILED" || events[3].Status != "UNCERTAIN" {
		t.Fatal(events, e)
	}
}
func TestStaleClearance(t *testing.T) {
	d := fixture(t)
	seed(t, d)
	for _, e := range []error{d.Observe(1, "idle", ""), d.Arm(1), d.Expire(time.Now().Add(20 * time.Second)), d.Observe(1, "idle", "")} {
		if e != nil {
			t.Fatal(e)
		}
	}
	if d.Ready(1) {
		t.Fatal("stale clearance survived reconnect")
	}
}

func TestMissedCompletion(t *testing.T) {
	d := uploading(t)
	for _, state := range []string{"printing", "offline", "idle", "paused", "idle"} {
		file := "1.gcode"
		if state == "idle" || state == "offline" {
			file = ""
		}
		if err := d.Observe(1, state, file); err != nil {
			t.Fatal(err)
		}
		jobs, err := d.RecoveryJobs()
		if err != nil || (len(jobs) == 1) != (state == "idle") || d.Available(1) {
			t.Fatal(state, jobs, err)
		}
		if state != "idle" && d.Resolve(1) == nil {
			t.Fatal("released without idle evidence")
		}
	}
	if err := d.Resolve(1); err != nil {
		t.Fatal(err)
	}
	if !d.Available(1) || d.Requeue(1) == nil {
		t.Fatal("incorrect recovery of started job")
	}
}

// Snapshot

func TestSnapshotRoundTrip(t *testing.T) {
	t.Chdir(t.TempDir())
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	d, e := NewDatabase("live.db")
	must(e)
	seed(t, d)
	must(d.SetAuto(true))
	must(d.Conn.Close())
	if Snapshot("live.db", "missing") == nil {
		t.Fatal("missing uploads accepted")
	}
	must(os.MkdirAll("uploads/thumbnails", 0700))
	for _, name := range []string{"1.gcode", "2.gcode", "thumbnails/sample.png"} {
		must(os.WriteFile(filepath.Join("uploads", name), []byte(name), 0600))
	}
	release, e := LockInstance("live.db")
	must(e)
	if Snapshot("live.db", "busy") == nil {
		t.Fatal("locked source accepted")
	}
	release()
	if Snapshot("live.db", "uploads/nested") == nil {
		t.Fatal("recursive snapshot")
	}
	must(Snapshot("live.db", "backup"))
	must(VerifySnapshot("backup"))
	must(RestoreSnapshot("backup", "restored"))
	if RestoreSnapshot("backup", "restored") == nil {
		t.Fatal("overwrote destination")
	}
	copy, e := NewDatabase("restored/hub.db")
	must(e)
	defer copy.Conn.Close()
	on, e := copy.AutoEnabled()
	must(e)
	jobs, e := copy.GetPendingJobs()
	must(e)
	if on || len(jobs) != 2 {
		t.Fatal(on, jobs)
	}
	b, e := os.ReadFile("restored/uploads/thumbnails/sample.png")
	must(e)
	if string(b) != "thumbnails/sample.png" {
		t.Fatal("thumbnail changed")
	}
	must(os.WriteFile("backup/uploads/1.gcode", []byte("altered"), 0600))
	if VerifySnapshot("backup") == nil || RestoreSnapshot("backup", "invalid") == nil {
		t.Fatal("corrupt backup accepted")
	}
	if _, e = os.Stat("invalid"); !os.IsNotExist(e) {
		t.Fatal("partial output")
	}
}

func BenchmarkObserveIdle(b *testing.B) {
	d, err := NewDatabase(filepath.Join(b.TempDir(), "bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer d.Conn.Close()
	if err = d.CreateCluster("c", "M"); err != nil {
		b.Fatal(err)
	}
	if err = d.AddPrinter(1, "p", "localhost", "MOONRAKER", "", "", "", "", "", "", ""); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if err = d.Observe(1, "idle", ""); err != nil {
			b.Fatal(err)
		}
	}
}
