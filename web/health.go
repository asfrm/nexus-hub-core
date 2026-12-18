package web

import (
	"context"
	"encoding/json"
	"net/http"
	"nexus-hub-core/db"
	"time"
)

func healthHandler(d *db.Database, start time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		var printers, offline, active, pending, uncertain int
		err := d.Conn.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM printers),
 (SELECT count(*) FROM printers WHERE status='OFFLINE'),
 (SELECT count(*) FROM print_jobs WHERE status='PRINTING'),
 (SELECT count(*) FROM print_jobs WHERE status='PENDING'),
 (SELECT count(*) FROM print_jobs WHERE status='UNCERTAIN')`).Scan(&printers, &offline, &active, &pending, &uncertain)
		data := map[string]any{"version": Version, "timestamp": time.Now().UTC(), "uptime": time.Since(start).Truncate(time.Second).String()}
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			data["status"] = "degraded"
			data["database"] = "unavailable"
			w.WriteHeader(http.StatusServiceUnavailable)
		} else {
			data["status"] = "healthy"
			data["database"] = "connected"
			data["printers"] = printers
			data["offline"] = offline
			data["printing"] = active
			data["pending"] = pending
			data["uncertain"] = uncertain
		}
		json.NewEncoder(w).Encode(data)
	}
}
