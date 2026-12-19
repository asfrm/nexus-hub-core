package web

import (
	"encoding/json"
	"fmt"
	"github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"nexus-hub-core/api"
	"nexus-hub-core/db"
	"nexus-hub-core/dispatcher"
	"os"
	"strings"
	"testing"
	"time"
)

// Access

func TestAccess(t *testing.T) {
	key := "test-only-secret"
	h := protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }), key)
	for _, tc := range []struct {
		token, origin string
		want          int
	}{{"", "", 401}, {key, "https://other.invalid", 403}, {key, "", 204}} {
		r := httptest.NewRequest("GET", "/ws", nil)
		r.Header.Set("X-Api-Key", tc.token)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatal(w.Code)
		}
	}
}

// Health

func TestHealthFailure(t *testing.T) {
	d, e := db.NewDatabase(t.TempDir() + "/test.db")
	if e != nil {
		t.Fatal(e)
	}
	d.Conn.Close()
	w := httptest.NewRecorder()
	healthHandler(d, time.Now())(w, httptest.NewRequest("GET", "/api/health", nil))
	if w.Code != 503 || !strings.Contains(w.Body.String(), "degraded") {
		t.Fatal(w.Code, w.Body.String())
	}
}

// Queue

func TestQueuePriority(t *testing.T) {
	d, e := db.NewDatabase(t.TempDir() + "/test.db")
	if e != nil {
		t.Fatal(e)
	}
	defer d.Conn.Close()
	for range 55 {
		if e = d.AddPrintJob("test.gcode", "PLA", "Generic", 5); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = d.Conn.Exec("UPDATE print_jobs SET status='UNCERTAIN' WHERE id=55"); e != nil {
		t.Fatal(e)
	}
	w := httptest.NewRecorder()
	queueHandler(d)(w, httptest.NewRequest("GET", "/api/queue", nil))
	var result struct {
		Jobs []queueRow
		More bool
	}
	if e = json.Unmarshal(w.Body.Bytes(), &result); e != nil || !result.More || len(result.Jobs) != 50 || result.Jobs[0].ID != 55 || !result.Jobs[1].Manual {
		t.Fatal(e, w.Body.String())
	}
}

// Recovery

func TestRecoveryRoutes(t *testing.T) {
	t.Chdir(t.TempDir())
	d, err := db.NewDatabase("test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Conn.Close()
	for _, e := range []error{d.CreateCluster("c", "M"), d.AddPrinter(1, "p", "localhost", "MOONRAKER", "", "", "", "", "", "", ""), d.AddPrintJob("one.gcode", "PLA", "M", 20), d.Observe(1, "idle", ""), d.Reserve(1, 1, 1, false), d.Transition(1, "RESERVED", "UPLOADING"), d.Transition(1, "UPLOADING", "UNCERTAIN")} {
		if e != nil {
			t.Fatal(e)
		}
	}
	key := "test-only-secret"
	hub := api.NewHub()
	h := protect(routes(d, hub, dispatcher.New(t.Context(), d, hub)), key)
	call := func(method, path, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, "/api/jobs/"+path, strings.NewReader(body))
		r.Header.Set("X-Api-Key", key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	payload := `{"job_id":1,"confirmed_not_printing":true}`
	if !strings.Contains(call("GET", "recovery", "", 200), "UNCERTAIN") {
		t.Fatal("job missing")
	}
	call("POST", "requeue", payload, 409)
	call("POST", "resolve", `{"job_id":1}`, 400)
	call("POST", "resolve", payload, 204)
	call("POST", "requeue", payload, 409)
	if e := os.Mkdir("uploads", 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile("uploads/one.gcode", []byte("G1 X1"), 0600); e != nil {
		t.Fatal(e)
	}
	call("POST", "requeue", payload, 200)
	call("POST", "requeue", payload, 409)
	if !strings.Contains(call("GET", "events?job_id=1", "", 200), "FAILED") {
		t.Fatal("missing audit entry")
	}
}

// Routes

func TestProtectedRoutes(t *testing.T) {
	d, e := db.NewDatabase(t.TempDir() + "/test.db")
	if e != nil {
		t.Fatal(e)
	}
	defer d.Conn.Close()
	key := "test-only-secret"
	hub := api.NewHub()
	srv := httptest.NewServer(protect(routes(d, hub, dispatcher.New(t.Context(), d, hub)), key))
	defer srv.Close()
	for _, tc := range []struct {
		path string
		auth bool
		want int
	}{{"/", true, 404}, {"/debug.html", true, 404}, {"/api/health", false, 401}, {"/api/health", true, 200}, {"/api/printers/control", true, 405}, {"/api/automation", true, 200}} {
		r, _ := http.NewRequest("GET", srv.URL+tc.path, nil)
		if tc.auth {
			r.SetBasicAuth("nexus", key)
		}
		resp, e := srv.Client().Do(r)
		if e != nil {
			t.Fatal(e)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Fatal(tc, resp.StatusCode)
		}
	}
	c, _, e := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/ws", http.Header{"X-Api-Key": {key}})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	done := make(chan struct{})
	defer close(done)
	go func() {
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				hub.Send(api.NexusPacket{EventType: "TEST"})
			}
		}
	}()
	var packet api.NexusPacket
	if e = c.ReadJSON(&packet); e != nil || packet.EventType != "TEST" {
		t.Fatal(e)
	}
}

func BenchmarkQueue100(b *testing.B) {
	b.Chdir(b.TempDir())
	d, err := db.NewDatabase("bench.db")
	if err != nil {
		b.Fatal(err)
	}
	defer d.Conn.Close()
	for i := range 100 {
		if err := d.AddPrintJob(fmt.Sprintf("%d.gcode", i), "PLA", "M", 1); err != nil {
			b.Fatal(err)
		}
	}
	key := "test-only-secret"
	handler := protect(queueHandler(d), key)
	req := httptest.NewRequest(http.MethodGet, "/api/queue", nil)
	req.Header.Set("X-Api-Key", key)
	b.ReportAllocs()
	for b.Loop() {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"more":true`) {
			b.Fatal(w.Code)
		}
	}
}

func TestPrinterRegistrationAddress(t *testing.T) {
	d, err := db.NewDatabase(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Conn.Close()
	if err = d.CreateCluster("c", "M"); err != nil {
		t.Fatal(err)
	}
	hub := api.NewHub()
	key := "test-only-secret"
	handler := protect(routes(d, hub, dispatcher.New(t.Context(), d, hub)), key)
	for _, tc := range []struct {
		address string
		want    int
	}{{"192.0.2.1:7125", 400}, {"printer.local:7125", 200}} {
		body, err := json.Marshal(map[string]any{"name": "test", "cluster_id": 1, "printer_type": "MOONRAKER", "ip_address": tc.address})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/printers/add", strings.NewReader(string(body)))
		req.Header.Set("X-Api-Key", key)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Fatal(tc, w.Code)
		}
	}
	cs, err := d.GetClustersWithPrinters()
	if err != nil || len(cs) != 1 || len(cs[0].Printers) != 1 || cs[0].Printers[0].IPAddress != "printer.local:7125" {
		t.Fatal("unexpected saved printer", err)
	}
}
