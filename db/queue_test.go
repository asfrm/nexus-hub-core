package db

import (
	"encoding/json"
	"strings"
	"testing"
)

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
