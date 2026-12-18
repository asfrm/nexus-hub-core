package web

import (
	"net/http/httptest"
	"nexus-hub-core/db"
	"strings"
	"testing"
	"time"
)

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
