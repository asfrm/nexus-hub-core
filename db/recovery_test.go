package db

import (
	"testing"
	"time"
)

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
