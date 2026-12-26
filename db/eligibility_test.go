package db

import (
	"errors"
	"sync"
	"testing"
)

func TestVerifiedReservation(t *testing.T) {
	d := fixture(t)
	seed(t, d)
	for _, err := range []error{d.SetAuto(true), d.Observe(1, "idle", ""), d.Arm(1), d.EnqueueReviewed("blocked.3mf", "PLA", "M", 1, 0, "", Review{Blocked: true}), d.EnqueueReviewed("ok.gcode", "PLA", "M", 1, 0, "", Review{AutoEligible: true})} {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		id   int64
		auto bool
	}{{1, true}, {3, true}, {3, false}} {
		if !errors.Is(d.Reserve(c.id, 1, 1, c.auto), ErrConflict) {
			t.Fatal(c)
		}
	}
	if err := d.Reserve(4, 1, 1, true); err != nil {
		t.Fatal(err)
	}
}

func TestIdentities(t *testing.T) {
	path := t.TempDir() + "/test.db"
	d, err := NewDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	seed(t, d)
	add := func(kind, host, serial string) error {
		return d.AddPrinter(1, "other", host, kind, serial, "", "", "", "", "", "")
	}
	if add("MOONRAKER", "LOCALHOST.:080", "") != ErrConflict {
		t.Fatal("alias accepted")
	}
	if err = add("BAMBULAB", "a", "Serial"); err != nil {
		t.Fatal(err)
	}
	if add("BAMBULAB", "b", " serial ") != ErrConflict {
		t.Fatal("duplicate serial")
	}
	if _, err = d.Conn.Exec("INSERT INTO printers(cluster_id,name,ip_address) VALUES(1,'alias','localhost:80')"); err != nil {
		t.Fatal(err)
	}
	d.Conn.Close()
	d, err = NewDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Conn.Close()
	if err = d.Observe(1, "idle", ""); err != nil {
		t.Fatal(err)
	}
	if d.Available(1) || d.Reserve(1, 1, 1, false) != ErrConflict {
		t.Fatal("legacy duplicate could dispatch")
	}
}

func TestHomeAgainstReservation(t *testing.T) {
	d := fixture(t)
	if err := d.CreateCluster("b", "M"); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{d.AddPrinter(1, "p", "local", "BAMBULAB", "test", "", "", "", "", "", ""), d.Observe(1, "idle", ""), d.Arm(1), d.SetAuto(true), d.EnqueueReviewed("one.3mf", "PLA", "M", 1, 0, "", Review{AutoEligible: true})} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if d.Reserve(1, 1, 1, true) != ErrConflict {
		t.Fatal("missing external spool confirmation")
	}
	if err := d.ArmWithMaterial(1, true); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var home, claim error
	wg.Go(func() { _, _, home = d.StartCommand(1, "home") })
	wg.Go(func() { claim = d.Reserve(1, 1, 1, true) })
	wg.Wait()
	if (home == nil) == (claim == nil) {
		t.Fatal(home, claim)
	}
	if d.Ready(1) {
		t.Fatal("stale clearance")
	}
	if home == nil {
		cmd, err := d.Command(1)
		if err != nil {
			t.Fatal(err)
		}
		if err = d.Observe(1, "idle", ""); err != nil {
			t.Fatal(err)
		}
		if d.Available(1) {
			t.Fatal("home still pending")
		}
		cmd.State = "submitted"
		if err = d.FinishCommand(cmd); err != nil {
			t.Fatal(err)
		}
		if d.Available(1) {
			t.Fatal("missing post-home report")
		}
	}
}

func TestUnknownOutcome(t *testing.T) {
	d := uploading(t)
	for _, err := range []error{d.AddSpool("PLA", "blue", "#0000ff", 100, 100, 1), d.Observe(1, "printing", "1.gcode"), d.Observe(1, "idle", ""), d.Resolve(1), d.Observe(1, "complete", "1.gcode")} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if d.Resolve(1) != ErrConflict || d.Requeue(1) != ErrConflict {
		t.Fatal("replayed resolution")
	}
	h, err := d.GetPrintHistory(2)
	if err != nil || len(h) != 1 || h[0].Status != "UNKNOWN" {
		t.Fatal(h, err)
	}
	stats, err := d.GetSystemAnalytics()
	if err != nil || stats["unknown_outcomes"] != 1 {
		t.Fatal(stats, err)
	}
	sp, err := d.GetSpools()
	if err != nil || len(sp) != 1 || sp[0].Remaining != 100 {
		t.Fatal(sp, err)
	}
}

func TestUpgradeBlocksUnreviewedArchives(t *testing.T) {
	path := t.TempDir() + "/hub.db"
	d, err := NewDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	seed(t, d)
	if _, err = d.Conn.Exec("UPDATE print_jobs SET filename='legacy.3MF' WHERE id=1; DROP TABLE job_review"); err != nil {
		t.Fatal(err)
	}
	if err = d.Conn.Close(); err != nil {
		t.Fatal(err)
	}
	d, err = NewDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Conn.Close()
	if err = d.Observe(1, "idle", ""); err != nil {
		t.Fatal(err)
	}
	if err = d.Reserve(1, 1, 1, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("unverified archive admitted after upgrade: %v", err)
	}
	if err = d.Reserve(2, 1, 1, false); err != nil {
		t.Fatalf("manual G-code reservation: %v", err)
	}
}
