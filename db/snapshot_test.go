package db

import (
	"os"
	"path/filepath"
	"testing"
)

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
