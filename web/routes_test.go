package web

import (
	"github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"nexus-hub-core/api"
	"nexus-hub-core/db"
	"strings"
	"testing"
	"time"
)

func TestProtectedRoutes(t *testing.T) {
	d, e := db.NewDatabase(t.TempDir() + "/test.db")
	if e != nil {
		t.Fatal(e)
	}
	defer d.Conn.Close()
	key := "test-only-secret"
	hub := api.NewHub()
	srv := httptest.NewServer(protect(routes(d, hub), key))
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
