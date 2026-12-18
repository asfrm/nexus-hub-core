package printer

import (
	"net/http/httptest"
	"nexus-hub-core/api"
	"nexus-hub-core/db"
	"nexus-hub-core/internal/printersim"
	"path/filepath"
	"strings"
	"testing"
)

func TestDisconnectClearsReadiness(t *testing.T) {
	device := new(printersim.Moonraker)
	server := httptest.NewServer(device)
	defer server.Close()
	d, err := db.NewDatabase(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Conn.Close()
	p := db.Printer{ID: 1, Name: "test", IPAddress: strings.TrimPrefix(server.URL, "http://"), PrinterType: "MOONRAKER"}
	if err = d.CreateCluster("c", "M"); err != nil {
		t.Fatal(err)
	}
	if err = d.AddPrinter(1, p.Name, p.IPAddress, p.PrinterType, "", "", "", "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	poller := NewPoller(d, api.NewHub())
	poller.pollPrinter(t.Context(), p)
	if err = d.Arm(p.ID); err != nil || !d.Ready(p.ID) {
		t.Fatal("arm", err)
	}
	device.Observe("offline", "")
	poller.pollPrinter(t.Context(), p)
	if d.Available(p.ID) {
		t.Fatal("offline printer available")
	}
	device.Observe("standby", "")
	poller.pollPrinter(t.Context(), p)
	if !d.Available(p.ID) || d.Ready(p.ID) {
		t.Fatal("reconnected printer should require fresh clearance")
	}
}
