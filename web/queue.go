package web

import (
	"context"
	"encoding/json"
	"net/http"
	"nexus-hub-core/db"
	"time"
)

type queueRow struct {
	ReviewReason string `json:"review_reason,omitempty"`
	Blocked      bool   `json:"blocked"`
	ID           int64  `json:"id"`
	Filename     string `json:"filename"`
	Model        string `json:"model"`
	Printer      string `json:"printer"`
	Status       string `json:"status"`
	Manual       bool   `json:"manual_only"`
}

func queueHandler(d *db.Database) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		rows, e := d.Conn.QueryContext(ctx, `SELECT j.id,j.filename,j.printer_model,coalesce(p.name,''),j.status,
 coalesce(r.reason,'Unverified legacy metadata'),coalesce(r.blocked,0),j.status='PENDING' AND (coalesce(r.eligible,0)=0 OR j.printer_model IN ('','Unknown','Generic') OR EXISTS(SELECT 1 FROM job_events WHERE job_id=j.id AND status='FAILED'))
 FROM print_jobs j LEFT JOIN job_review r ON r.job_id=j.id LEFT JOIN printers p ON p.id=j.target_printer_id
 WHERE j.status IN ('PENDING','RESERVED','UPLOADING','STARTING','UNCERTAIN','PRINTING','ASSIGNED')
 OR (j.status='FAILED' AND j.started_at IS NULL)
 ORDER BY CASE j.status WHEN 'UNCERTAIN' THEN 0 WHEN 'PENDING' THEN 2 WHEN 'FAILED' THEN 3 ELSE 1 END,j.id LIMIT 51`)
		if e != nil {
			http.Error(w, "queue unavailable", http.StatusServiceUnavailable)
			return
		}
		defer rows.Close()
		list := []queueRow{}
		for rows.Next() {
			var j queueRow
			if e = rows.Scan(&j.ID, &j.Filename, &j.Model, &j.Printer, &j.Status, &j.ReviewReason, &j.Blocked, &j.Manual); e != nil {
				http.Error(w, "invalid queue record", http.StatusInternalServerError)
				return
			}
			list = append(list, j)
		}
		if rows.Err() != nil {
			http.Error(w, "queue interrupted", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"jobs": list[:min(50, len(list))], "more": len(list) > 50})
	}
}
