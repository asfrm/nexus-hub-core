package printer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"nexus-hub-core/api"
	"nexus-hub-core/db"
	"nexus-hub-core/internal/printersim"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestInvalidTelemetryRevokesClearance(t *testing.T) {
	const idle = `{"result":{"status":{"print_stats":{"state":"standby"}}}}`
	for _, scenario := range []string{"non-success", "oversized", "deadline"} {
		t.Run(scenario, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch scenario {
				case "non-success":
					w.WriteHeader(http.StatusServiceUnavailable)
				case "oversized":
					w.Write([]byte(strings.Repeat(" ", (1<<20)+1)))
				case "deadline":
					<-r.Context().Done()
					return
				}
				w.Write([]byte(idle))
			}))
			defer server.Close()
			d, err := db.NewDatabase(filepath.Join(t.TempDir(), "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer d.Conn.Close()
			p := db.Printer{ID: 1, Name: "test", IPAddress: strings.TrimPrefix(server.URL, "http://"), PrinterType: "MOONRAKER"}
			for _, err := range []error{d.CreateCluster("c", "M"), d.AddPrinter(1, p.Name, p.IPAddress, p.PrinterType, "", "", "", "", "", "", ""), d.Observe(1, "idle", ""), d.Arm(1)} {
				if err != nil {
					t.Fatal(err)
				}
			}
			if !d.Ready(1) {
				t.Fatal("fixture not armed")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()
			NewPoller(d, api.NewHub()).pollPrinter(ctx, p)
			clusters, err := d.GetClustersWithPrinters()
			if err != nil || clusters[0].Printers[0].Status != "OFFLINE" || d.Available(1) {
				t.Fatal("expected offline", err)
			}
			if err = d.Observe(1, "idle", ""); err != nil || d.Ready(1) {
				t.Fatal("stale clearance survived", err)
			}
		})
	}
}
