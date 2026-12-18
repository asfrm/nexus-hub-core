package bambu

import (
	"github.com/asfrm/bambusdk-go/states"
	"testing"
)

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
