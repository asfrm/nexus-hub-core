package dispatcher

import (
	"net/http"
	"net/http/httptest"
	"nexus-hub-core/api"
	"nexus-hub-core/db"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLostAcknowledgement(t *testing.T) {
	t.Chdir(t.TempDir())
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer mock.Close()
	d, e := db.NewDatabase("test.db")
	if e != nil {
		t.Fatal(e)
	}
	defer d.Conn.Close()
	hub := api.NewHub()
	for _, e := range []error{os.Mkdir("uploads", 0755), os.WriteFile("uploads/test.gcode", []byte("G1 X1"), 0600), d.CreateCluster("c", "M"), d.AddPrinter(1, "p", strings.TrimPrefix(mock.URL, "http://"), "MOONRAKER", "", "", "", "", "", "", ""), d.AddPrintJob("test.gcode", "PLA", "M", 1), d.Observe(1, "IDLE", ""), Dispatch(d, hub, 1, 1, 1, false, false, nil)} {
		if e != nil {
			t.Fatal(e)
		}
	}
	select {
	case <-hub.GetInternalChan():
	case <-time.After(5 * time.Second):
		t.Fatal("dispatch timeout")
	}
	j, e := d.GetJobByID(1)
	if e != nil || j.Status != "UNCERTAIN" || d.Available(1) {
		t.Fatal(j, e)
	}
}
