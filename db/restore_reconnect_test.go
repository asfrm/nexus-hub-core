package db

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRestoreActivePrintReconnect(t *testing.T) {
	t.Chdir(t.TempDir())
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	d, err := NewDatabase("live.db")
	must(err)
	seed(t, d)
	must(d.AddSpool("PLA", "blue", "#0000ff", 100, 100, 1))
	_, err = d.Conn.Exec("UPDATE print_jobs SET filament_weight_g=10 WHERE id=1")
	must(err)
	must(d.Observe(1, "idle", ""))
	must(d.Reserve(1, 1, 1, false))
	must(d.Transition(1, "RESERVED", "UPLOADING"))
	must(d.Observe(1, "printing", "1.gcode"))
	must(d.Conn.Close())

	must(os.MkdirAll("uploads", 0700))
	if Snapshot("live.db", "missing") == nil {
		t.Fatal("snapshot accepted missing active file")
	}
	for _, name := range []string{"1.gcode", "2.gcode"} {
		must(os.WriteFile(filepath.Join("uploads", name), []byte(name), 0600))
	}
	must(Snapshot("live.db", "backup"))
	must(RestoreSnapshot("backup", "restored"))
	d, err = NewDatabase("restored/hub.db")
	must(err)
	defer d.Conn.Close()
	enabled, err := d.AutoEnabled()
	must(err)
	if enabled {
		t.Fatal("restored automation enabled")
	}
	// A disconnected device cannot resolve or release the active reservation.
	must(d.Observe(1, "offline", ""))
	if d.Available(1) || d.Resolve(1) == nil || d.Reserve(2, 1, 1, false) == nil {
		t.Fatal("disconnected printer released")
	}
	// A historical report for another file cannot finish the restored job.
	must(d.Observe(1, "complete", "2.gcode"))
	must(d.Observe(1, "printing", "1.gcode"))
	must(d.Observe(1, "complete", "1.gcode"))
	must(d.Observe(1, "complete", "1.gcode"))
	must(d.Observe(1, "idle", ""))
	if d.Requeue(1) == nil || d.Reserve(1, 1, 1, true) == nil {
		t.Fatal("completed job replayed")
	}
	var count int
	must(d.Conn.QueryRow("SELECT count(*) FROM print_history WHERE job_id=1").Scan(&count))
	if count != 1 {
		t.Fatalf("history entries = %d", count)
	}
	var remaining float64
	must(d.Conn.QueryRow("SELECT remaining_weight_g FROM spools WHERE assigned_printer_id=1").Scan(&remaining))
	if remaining != 90 {
		t.Fatalf("remaining spool weight = %v", remaining)
	}
}

func TestRestoreStaleIdleRequiresResolution(t *testing.T) {
	t.Chdir(t.TempDir())
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	d, err := NewDatabase("live.db")
	must(err)
	seed(t, d)
	must(d.AddSpool("PLA", "blue", "#0000ff", 100, 100, 1))
	must(d.Observe(1, "idle", ""))
	must(d.Reserve(1, 1, 1, false))
	must(d.Transition(1, "RESERVED", "UPLOADING"))
	must(d.Observe(1, "printing", "1.gcode"))
	must(d.Conn.Close())
	must(os.MkdirAll("uploads", 0700))
	for _, name := range []string{"1.gcode", "2.gcode"} {
		must(os.WriteFile(filepath.Join("uploads", name), []byte(name), 0600))
	}
	must(Snapshot("live.db", "backup"))
	must(RestoreSnapshot("backup", "restored"))
	d, err = NewDatabase("restored/hub.db")
	must(err)
	defer d.Conn.Close()
	must(d.Observe(1, "idle", ""))
	must(d.Expire(time.Now().Add(time.Minute)))
	if d.Resolve(1) == nil {
		t.Fatal("stale idle accepted")
	}
	must(d.Observe(1, "idle", ""))
	must(d.Resolve(1))
	if d.Resolve(1) == nil || d.Requeue(1) == nil {
		t.Fatal("resolved started job replayed")
	}
	must(d.Observe(1, "complete", "1.gcode"))
	var count int
	must(d.Conn.QueryRow("SELECT count(*) FROM print_history WHERE job_id=1 AND status='UNKNOWN'").Scan(&count))
	if count != 1 {
		t.Fatalf("unknown history entries = %d", count)
	}
	var remaining float64
	must(d.Conn.QueryRow("SELECT remaining_weight_g FROM spools WHERE assigned_printer_id=1").Scan(&remaining))
	if remaining != 100 {
		t.Fatalf("unknown outcome debited spool: %v", remaining)
	}
}
