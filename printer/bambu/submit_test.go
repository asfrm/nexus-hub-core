package bambu

import (
	"context"
	"errors"
	"io"
	"nexus-hub-core/printer/types"
	"testing"
)

type fakeDevice struct {
	t     *testing.T
	calls int
	err   error
}

func (f *fakeDevice) SubmitPrintJob(r io.Reader, name string, plate any, ams bool, slots []int, calibrate bool, bed string) (string, error) {
	f.calls++
	data, e := io.ReadAll(r)
	if e != nil || string(data) != "fixture" || name != "demo.gcode.3mf" || plate != 1 || !ams || slots[0] != 3 || slots[1] != 0 || slots[2] != -1 || calibrate || bed != "" {
		f.t.Fatal("incorrect SDK arguments")
	}
	return name, f.err
}
func TestSubmit(t *testing.T) {
	job := types.PrintJob{Filename: "demo.gcode.3mf", FileData: []byte("fixture"), Metadata: map[string]any{"use_ams": true, "ams_mapping": []int{3, 0}}}
	f := &fakeDevice{t: t}
	if err := submit(t.Context(), f, job); err != nil {
		t.Fatal(err)
	}
	f.err = errors.New("connection lost")
	if err := submit(t.Context(), f, job); !errors.Is(err, f.err) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(submit(ctx, f, job), context.Canceled) {
		t.Fatal("cancel ignored")
	}
	job.Filename = "raw.gcode"
	if submit(t.Context(), f, job) == nil || f.calls != 2 {
		t.Fatal("unexpected SDK call")
	}
}
