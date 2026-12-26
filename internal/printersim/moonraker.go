// Package printersim provides local, deterministic printer test doubles.
package printersim

import (
	"encoding/json"
	"net/http"
	"sync"
)

// Moonraker can be served by httptest.NewServer or the debug harness.
// Its zero value is idle. Set state and faults between operations.
type Moonraker struct {
	mu          sync.Mutex
	state, file string
	uploads     int
	DropNextAck bool // configure before serving
	QueueUpload bool // configure before serving
	StoreOnly   bool // configure before serving
}

func (m *Moonraker) Observe(state, file string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.state, m.file = state, file
}

func (m *Moonraker) Uploads() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.uploads
}

func (m *Moonraker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/server/files/upload":
		if r.Method != "POST" {
			w.WriteHeader(405)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 100<<20)
		f, h, err := r.FormFile("file")
		if err != nil {
			w.WriteHeader(400)
			return
		}
		f.Close()
		m.mu.Lock()
		m.uploads++
		started, queued := false, false
		if r.FormValue("print") == "true" && !m.StoreOnly {
			queued = m.QueueUpload
			started = !queued
		}
		if started {
			m.state, m.file = "printing", h.Filename
		}
		drop := m.DropNextAck
		m.DropNextAck = false
		m.mu.Unlock()
		if drop {
			panic(http.ErrAbortHandler)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{
			"item":   map[string]string{"root": "gcodes", "path": h.Filename},
			"action": "create_file", "print_started": started, "print_queued": queued,
		})
		return
	case "/printer/objects/query":
		m.mu.Lock()
		state, file := m.state, m.file
		m.mu.Unlock()
		if state == "" {
			state = "standby"
		}
		if state == "offline" {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"status": map[string]any{"print_stats": map[string]string{"state": state, "filename": file}}}})
		return
	case "/printer/print/pause", "/printer/print/resume", "/printer/print/cancel", "/printer/emergency_stop":
		if r.Method != "POST" {
			w.WriteHeader(405)
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		switch r.URL.Path {
		case "/printer/print/pause":
			m.state = "paused"
		case "/printer/print/resume":
			m.state = "printing"
		case "/printer/print/cancel":
			m.state = "cancelled"
		default:
			m.state = "error"
		}
		w.WriteHeader(200)
	default:
		http.NotFound(w, r)
	}
}
