package bambu

import (
	"context"
	"errors"
	"github.com/asfrm/bambusdk-go/states"
	"nexus-hub-core/internal/printersim"
	"nexus-hub-core/printer/types"
	"testing"
)

// Provider

func TestBambuMapping(t *testing.T) {
	b := new(BambuProvider)
	for k, want := range map[states.GcodeState]string{states.GcodeStateIdle: "IDLE", states.GcodeStateRunning: "PRINTING", states.GcodeStatePause: "PAUSED", states.GcodeStateFinish: "COMPLETE", states.GcodeStateFailed: "ERROR", "unexpected": "OFFLINE"} {
		if b.mapGcodeState(k) != want {
			t.Fatal(k)
		}
	}
	slots, e := mapSlots([]int{2, 1})
	if e != nil || len(slots) != 16 || slots[0] != 2 || slots[1] != 1 || slots[2] != -1 {
		t.Fatal(slots, e)
	}
	if _, e := mapSlots([]int{16}); e == nil {
		t.Fatal("invalid slot accepted")
	}
}

// Submit

func TestSubmit(t *testing.T) {
	job := types.PrintJob{Filename: "demo.gcode.3mf", FileData: []byte("fixture"), Metadata: map[string]any{"use_ams": true, "ams_mapping": []int{3, 0}}}
	f := &printersim.Bambu{}
	if err := submit(t.Context(), f, job); err != nil {
		t.Fatal(err)
	}
	if string(f.Data) != "fixture" || f.Filename != job.Filename || f.Plate != 1 || !f.AMS || len(f.Slots) != 16 || f.Slots[0] != 3 || f.Slots[1] != 0 || f.Slots[2] != -1 || f.Calibrate || f.Bed != "" {
		t.Fatal("incorrect SDK arguments")
	}
	f.Err = errors.New("connection lost")
	if err := submit(t.Context(), f, job); !errors.Is(err, f.Err) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(submit(ctx, f, job), context.Canceled) {
		t.Fatal("cancel ignored")
	}
	job.Filename = "raw.gcode"
	if submit(t.Context(), f, job) == nil || f.Calls != 2 {
		t.Fatal("unexpected SDK call")
	}
}
