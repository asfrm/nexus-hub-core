package web

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"nexus-hub-core/db"
	"nexus-hub-core/dispatcher"
	"nexus-hub-core/printer/types"
)

func commandRoutes(mux *http.ServeMux, d *db.Database, m *dispatcher.Manager) {
	mux.HandleFunc("POST /api/printers/control", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		if err != nil || id <= 0 {
			http.Error(w, "invalid printer id", http.StatusBadRequest)
			return
		}
		cmd, err := m.Control(id, r.URL.Query().Get("action"))
		if err != nil {
			switch {
			case errors.Is(err, sql.ErrNoRows):
				http.Error(w, "printer not found", http.StatusNotFound)
			case errors.Is(err, db.ErrUnsupported):
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			case errors.Is(err, db.ErrConflict):
				http.Error(w, err.Error(), http.StatusConflict)
			case errors.Is(err, types.ErrWritePrecondition):
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
			default:
				http.Error(w, "command unavailable", http.StatusServiceUnavailable)
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(cmd)
	})
	mux.HandleFunc("GET /api/commands/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			http.Error(w, "invalid command id", http.StatusBadRequest)
			return
		}
		cmd, err := d.Command(id)
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "command not found", http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, "command unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(cmd)
	})
}
