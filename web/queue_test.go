package web

import (
	"encoding/json"
	"net/http/httptest"
	"nexus-hub-core/db"
	"testing"
)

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
