//go:build sdkparity

package moonraker

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/asfrm/moonrakersdk-go"
	"nexus-hub-core/internal/printersim"
)

// Run with the companion module in go.work. Each adapter gets a separate
// simulator so parity checks can never issue duplicate physical writes.
func TestSDKParity(t *testing.T) {
	file := filepath.Join(t.TempDir(), "fixture.gcode")
	if err := os.WriteFile(file, []byte("G1 X1"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"started", "stored", "queued", "lost"} {
		for _, adapter := range []string{"native", "sdk"} {
			t.Run(mode+"/"+adapter, func(t *testing.T) {
				sim := &printersim.Moonraker{StoreOnly: mode == "stored", QueueUpload: mode == "queued", DropNextAck: mode == "lost"}
				server := httptest.NewServer(sim)
				defer server.Close()
				addr := strings.TrimPrefix(server.URL, "http://")
				if err := ValidateAddress(addr); err != nil {
					t.Fatal(err)
				}
				client := sdk.New(server.URL, sdk.WithHTTPClient(&http.Client{Transport: transport, Timeout: 5 * time.Second}))
				var err error
				if adapter == "native" {
					err = UploadAndPrintContext(t.Context(), addr, file)
				} else {
					var result *sdk.UploadResult
					result, err = client.Files.Upload(t.Context(), sdk.UploadOptions{FilePath: file, StartPrint: true})
					if err == nil && (result.PrintStarted != (mode == "started") || result.PrintQueued != (mode == "queued") || result.Item.Path != "fixture.gcode") {
						t.Fatal(result)
					}
				}
				if (err != nil) != (mode == "lost") || sim.Uploads() != 1 {
					t.Fatal(err, sim.Uploads())
				}
				observed, err := GetStatusContext(t.Context(), addr)
				if err != nil {
					t.Fatal(err)
				}
				other, err := client.GetPrinterStatus(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if observed.State != other.PrintState || observed.Filename != other.Filename || (observed.State == "printing") != (mode == "started" || mode == "lost") {
					t.Fatal(observed, other)
				}
				sim.Observe("offline", "")
				if _, err = GetStatusContext(t.Context(), addr); err == nil {
					t.Fatal("native accepted offline")
				}
				if _, err = client.GetPrinterStatus(t.Context()); err == nil {
					t.Fatal("SDK accepted offline")
				}
			})
		}
	}
}

func TestSDKStatusParity(t *testing.T) {
	for _, mode := range []string{"redirect", "oversize", "incomplete", "previous-file"} {
		t.Run(mode, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/printer/objects/query" {
					t.Error("followed status redirect")
				} else {
					switch mode {
					case "redirect":
						http.Redirect(w, r, "/other", http.StatusFound)
						return
					case "oversize":
						_, _ = w.Write([]byte(strings.Repeat(" ", maxResponse)))
					case "incomplete":
						_, _ = w.Write([]byte(`{"result":{"status":{"print_stats":{}}}}`))
						return
					}
				}
				_, _ = w.Write([]byte(`{"result":{"status":{"print_stats":{"state":"complete","filename":"previous.gcode"}}}}`))
			}))
			defer server.Close()
			addr := strings.TrimPrefix(server.URL, "http://")
			if err := ValidateAddress(addr); err != nil {
				t.Fatal(err)
			}
			client := sdk.New(server.URL, sdk.WithHTTPClient(&http.Client{Transport: transport, Timeout: 5 * time.Second}))
			native, first := GetStatusContext(t.Context(), addr)
			other, second := client.GetPrinterStatus(t.Context())
			if mode != "previous-file" {
				if first == nil || second == nil {
					t.Fatalf("expected rejection from both adapters, native=%v SDK=%v", first, second)
				}
				return
			}
			if first != nil || second != nil || native.State != "complete" || native.State != other.PrintState || native.Filename != "previous.gcode" || native.Filename != other.Filename {
				t.Fatalf("historical observation lost, native=%v (%v) SDK=%v (%v)", native, first, other, second)
			}
		})
	}
}
