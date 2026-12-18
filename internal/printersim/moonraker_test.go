package printersim

import (
	"net/http/httptest"
	"nexus-hub-core/printer/moonraker"
	"strings"
	"testing"
)

func TestControlsAndReconnect(t *testing.T) {
	m := &Moonraker{}
	s := httptest.NewServer(m)
	defer s.Close()
	host := strings.TrimPrefix(s.URL, "http://")
	m.Observe("offline", "")
	if _, err := moonraker.GetStatus(host); err == nil {
		t.Fatal("offline succeeded")
	}
	m.Observe("printing", "part.gcode")
	for _, step := range []struct{ action, state string }{{"pause", "paused"}, {"resume", "printing"}, {"stop", "cancelled"}, {"estop", "error"}} {
		if err := moonraker.SendCommand(host, step.action); err != nil {
			t.Fatal(err)
		}
		status, err := moonraker.GetStatus(host)
		if err != nil || status.State != step.state || status.Filename != "part.gcode" {
			t.Fatal(status, err)
		}
	}
}
