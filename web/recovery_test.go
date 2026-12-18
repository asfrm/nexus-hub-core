package web

import (
	"net/http/httptest"
	"nexus-hub-core/api"
	"nexus-hub-core/db"
	"os"
	"strings"
	"testing"
)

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
	h := protect(routes(d, api.NewHub()), key)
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
