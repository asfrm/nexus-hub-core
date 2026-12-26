package bambu

import (
	"context"
	"errors"
	"github.com/asfrm/bambusdk-go/states"
	"io"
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

type splitSubmission struct {
	Data           []byte
	Filename       string
	Plate          any
	AMS, Calibrate bool
	Slots          []int
	Bed            string
	Uploads, Calls int
	Err            error
}

func (s *splitSubmission) UploadFileWithContext(_ context.Context, data io.Reader, _ string) (string, error) {
	s.Uploads++
	var err error
	s.Data, err = io.ReadAll(data)
	return "uploaded.3mf", err
}

func (s *splitSubmission) StartPrintWithBedTypeContext(_ context.Context, path string, plate any, ams bool, slots, _ []int, calibrate bool, bed string) error {
	s.Calls++
	s.Filename, s.Plate, s.AMS, s.Slots, s.Calibrate, s.Bed = path, plate, ams, slots, calibrate, bed
	return s.Err
}

func TestSubmit(t *testing.T) {
	job := types.PrintJob{Filename: "demo.gcode.3mf", FileData: []byte("fixture"), Metadata: map[string]any{"use_ams": true, "ams_mapping": []int{3, 0}}}
	f := &splitSubmission{}
	if err := submit(t.Context(), f, job); err != nil {
		t.Fatal(err)
	}
	if string(f.Data) != "fixture" || f.Filename != "uploaded.3mf" || f.Plate != 1 || !f.AMS || len(f.Slots) != 16 || f.Slots[0] != 3 || f.Slots[1] != 0 || f.Slots[2] != -1 || f.Calibrate || f.Bed != "" {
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
	job.BeforeStart = func() error { return types.ErrWritePrecondition }
	if !errors.Is(submit(t.Context(), f, job), types.ErrWritePrecondition) || f.Uploads != 3 || f.Calls != 2 {
		t.Fatal("precondition must block start after upload")
	}
	job.Filename = "raw.gcode"
	if submit(t.Context(), f, job) == nil || f.Calls != 2 {
		t.Fatal("unexpected SDK call")
	}
}
