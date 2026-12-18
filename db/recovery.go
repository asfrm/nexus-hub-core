package db

import (
	"database/sql"
	"errors"
	"time"
)

// The audit trail and lifecycle mutations commit together, including on restart.
var recoverySchema = []string{
	`CREATE TABLE IF NOT EXISTS job_events(
 id INTEGER PRIMARY KEY,job_id INTEGER NOT NULL, printer_id INTEGER NOT NULL,
 status TEXT NOT NULL, at INTEGER NOT NULL DEFAULT (unixepoch()))`,
	`CREATE INDEX IF NOT EXISTS events_for_job ON job_events(job_id,id)`,
	`CREATE TRIGGER IF NOT EXISTS job_created AFTER INSERT ON print_jobs BEGIN
 INSERT INTO job_events(job_id,printer_id,status) VALUES(NEW.id,coalesce(NEW.target_printer_id,0),NEW.status); END`,
	`CREATE TRIGGER IF NOT EXISTS job_changed AFTER UPDATE OF status ON print_jobs WHEN NEW.status<>OLD.status BEGIN
 INSERT INTO job_events(job_id,printer_id,status) VALUES(NEW.id,coalesce(NEW.target_printer_id,0),NEW.status); END`,
	`INSERT INTO job_events(job_id,printer_id,status)
 SELECT id,coalesce(target_printer_id,0),status FROM print_jobs
 WHERE NOT EXISTS(SELECT 1 FROM job_events WHERE job_id=print_jobs.id)`,
}

type JobEvent struct {
	JobID     int64     `json:"job_id"`
	PrinterID int64     `json:"printer_id"`
	Status    string    `json:"status"`
	At        time.Time `json:"at"`
}

func (d *Database) Events(id int64) ([]JobEvent, error) {
	rows, err := d.Conn.Query(`SELECT printer_id,status,at FROM job_events WHERE job_id=? ORDER BY id DESC LIMIT 100`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []JobEvent{}
	for rows.Next() {
		ev := JobEvent{JobID: id}
		var at int64
		if err = rows.Scan(&ev.PrinterID, &ev.Status, &at); err != nil {
			return nil, err
		}
		ev.At = time.Unix(at, 0).UTC()
		events = append(events, ev)
	}
	return events, rows.Err()
}

// Expiration never replays a command. Keep live transfers reserved until the
// transport returns, since a timed-out request may still reach the device.
func (d *Database) Expire(now time.Time) error {
	tx, e := d.Conn.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	_, e = tx.Exec(`UPDATE printers SET status='OFFLINE' WHERE status<>'OFFLINE' AND NOT EXISTS
 (SELECT 1 FROM observations WHERE printer_id=printers.id AND seen>=?)`, now.Unix()-15)
	if e != nil {
		return e
	}
	_, e = tx.Exec(`UPDATE print_jobs SET status='UNCERTAIN' WHERE status='STARTING' AND
 (SELECT at FROM job_events WHERE job_id=print_jobs.id ORDER BY id DESC LIMIT 1)<=?`, now.Add(-2*time.Minute).Unix())
	if e != nil {
		return e
	}
	return tx.Commit()
}

// Only pre-start failures can be requeued. Prior failures exclude the job
// from automatic dispatch, so the operator chooses a printer again.
func (d *Database) Requeue(id int64) error {
	return changed(d.Conn.Exec(`UPDATE print_jobs SET status='PENDING',completed_at=NULL,target_printer_id=0,target_cluster_id=0
 WHERE id=? AND status='FAILED' AND started_at IS NULL
 AND NOT EXISTS(SELECT 1 FROM print_history WHERE job_id=print_jobs.id)`, id))
}

// The device can report progress and even completion before the HTTP reply.
func (d *Database) FinishUpload(id int64, next string) (string, error) {
	e := d.Transition(id, "UPLOADING", next)
	if !errors.Is(e, ErrConflict) {
		return next, e
	}
	var state string
	e = d.Conn.QueryRow(`SELECT status FROM print_jobs WHERE id=? AND started_at IS NOT NULL
 AND status IN ('PRINTING','COMPLETED','FAILED','CANCELLED')`, id).Scan(&state)
	if errors.Is(e, sql.ErrNoRows) {
		return "", ErrConflict
	}
	return state, e
}

func (d *Database) RecoveryJobs() ([]PrintJob, error) {
	rows, err := d.Conn.Query(`SELECT id,filename,status,target_printer_id,target_cluster_id,created_at
 FROM print_jobs WHERE status IN ('UNCERTAIN','STARTING') OR (status='FAILED' AND started_at IS NULL)
 ORDER BY id DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []PrintJob{}
	for rows.Next() {
		var j PrintJob
		if err = rows.Scan(&j.ID, &j.Filename, &j.Status, &j.TargetPrinterID, &j.TargetClusterID, &j.CreatedAt); err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}
