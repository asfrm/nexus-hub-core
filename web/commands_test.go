package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nexus-hub-core/api"
	"nexus-hub-core/db"
	"nexus-hub-core/dispatcher"
)

func TestCommandOutcomes(t *testing.T) {
	for _, tc := range []struct {
		code  int
		state string
	}{{200, "submitted"}, {409, "rejected"}, {0, "unknown"}} {
		t.Run(tc.state, func(t *testing.T) {
			started := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/printer/print/pause" {
					t.Error("wrong action")
				}
				close(started)
				if tc.code == 0 {
					<-r.Context().Done()
					return
				}
				w.WriteHeader(tc.code)
			}))
			defer server.Close()
			d, err := db.NewDatabase(t.TempDir() + "/test.db")
			if err != nil {
				t.Fatal(err)
			}
			defer d.Conn.Close()
			if err = d.CreateCluster("c", "M"); err != nil {
				t.Fatal(err)
			}
			if err = d.AddPrinter(1, "p", strings.TrimPrefix(server.URL, "http://"), "MOONRAKER", "", "", "", "", "", "", ""); err != nil {
				t.Fatal(err)
			}
			h := api.NewHub()
			events := h.Subscribe()
			m := dispatcher.New(t.Context(), d, h)
			defer m.Drain(0)
			handler := protect(routes(d, h, m), "test-only-secret")
			request := func(method, path string, want int) api.CommandResult {
				t.Helper()
				r := httptest.NewRequest(method, path, nil)
				r.Header.Set("X-Api-Key", "test-only-secret")
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				if w.Code != want {
					t.Fatalf("%s: %d", path, w.Code)
				}
				var c api.CommandResult
				if want < 300 {
					if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil {
						t.Fatal(err)
					}
				}
				return c
			}
			request("POST", "/api/printers/control?id=999&action=pause", 404)
			request("POST", "/api/printers/control?id=1&action=home", 422)
			request("GET", "/api/commands/77", 404)
			accepted := request("POST", "/api/printers/control?id=1&action=pause", 202)
			if accepted.ID == 0 || accepted.State != "accepted" {
				t.Fatal(accepted)
			}
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("command not sent")
			}
			m.Drain(time.Second / 10)
			final := request("GET", fmt.Sprintf("/api/commands/%d", accepted.ID), 200)
			if final.State != tc.state {
				t.Fatal(final)
			}
			select {
			case e := <-events:
				if e.EventType != "COMMAND_RESULT" || e.Payload != final {
					t.Fatal(e)
				}
			default:
				t.Fatal("missing event")
			}
		})
	}
}
