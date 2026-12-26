package printersim

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"nexus-hub-core/printer/moonraker"
	"strings"
	"testing"
)

func TestUploadOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		queue, store, started, queued bool
	}{
		{name: "started", started: true},
		{name: "queued", queue: true, queued: true},
		{name: "stored", store: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &Moonraker{QueueUpload: tc.queue, StoreOnly: tc.store}
			var body bytes.Buffer
			form := multipart.NewWriter(&body)
			file, err := form.CreateFormFile("file", "part.gcode")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = file.Write([]byte("G28")); err != nil {
				t.Fatal(err)
			}
			if err = form.WriteField("print", "true"); err != nil {
				t.Fatal(err)
			}
			if err = form.Close(); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "/server/files/upload", &body)
			req.Header.Set("Content-Type", form.FormDataContentType())
			rec := httptest.NewRecorder()
			m.ServeHTTP(rec, req)
			var result struct {
				Item    struct{ Root, Path string } `json:"item"`
				Action  string                      `json:"action"`
				Started bool                        `json:"print_started"`
				Queued  bool                        `json:"print_queued"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if rec.Code != http.StatusCreated || result.Item.Root != "gcodes" || result.Item.Path != "part.gcode" || result.Action != "create_file" || result.Started != tc.started || result.Queued != tc.queued || m.Uploads() != 1 {
				t.Fatalf("unexpected response %d %s", rec.Code, rec.Body.String())
			}
		})
	}
}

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
