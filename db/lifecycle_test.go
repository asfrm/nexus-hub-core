package db

import (
	"sync"
	"sync/atomic"
	"testing"
)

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
