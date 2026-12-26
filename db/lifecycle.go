package db

import (
	"database/sql"
	"errors"
	"path"
	"strings"
	"time"
)

var ErrConflict = errors.New("job or printer unavailable, stale, busy or incompatible")

func changed(r sql.Result, e error) error {
	if e != nil {
		return e
	}
	n, e := r.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}
func (d *Database) AutoEnabled() (bool, error) {
	var on bool
	e := d.Conn.QueryRow("SELECT coalesce((SELECT value FROM settings WHERE key='auto'),'0')='1'").Scan(&on)
	return on, e
}
func (d *Database) SetAuto(on bool) error {
	_, e := d.Conn.Exec("INSERT OR REPLACE INTO settings VALUES('auto',?)", map[bool]string{true: "1", false: "0"}[on])
	return e
}

// A single conditional write serializes competing manual and automatic claims.
func (d *Database) Reserve(job, cluster, printer int64, auto bool) error {
	return changed(d.Conn.Exec(`UPDATE print_jobs SET status='RESERVED',target_cluster_id=?,target_printer_id=?
 WHERE id=? AND status='PENDING'
 AND NOT EXISTS(SELECT 1 FROM job_review WHERE job_id=print_jobs.id AND blocked=1)
 AND EXISTS(SELECT 1 FROM printers p JOIN clusters c ON c.id=p.cluster_id JOIN observations o ON o.printer_id=p.id
 WHERE p.id=? AND `+permittedDevice+` AND c.id=? AND c.is_enabled=1 AND p.status='IDLE' AND o.seen>=?
 AND (c.target_model=print_jobs.printer_model OR (?=0 AND print_jobs.printer_model IN ('','Unknown','Generic')))
 AND (?=0 OR (EXISTS(SELECT 1 FROM job_review WHERE job_id=print_jobs.id AND eligible=1)
 AND (p.printer_type<>'BAMBULAB' OR EXISTS(SELECT 1 FROM external_ready WHERE printer_id=p.id))
 AND print_jobs.printer_model NOT IN ('','Unknown','Generic') AND NOT EXISTS(SELECT 1 FROM job_events WHERE job_id=print_jobs.id AND status='FAILED') AND EXISTS(SELECT 1 FROM ready WHERE printer_id=p.id AND expires>=unixepoch()) AND (SELECT value FROM settings WHERE key='auto')='1')))
 AND NOT EXISTS(SELECT 1 FROM print_jobs WHERE target_printer_id=? AND status IN ('RESERVED','ASSIGNED','UPLOADING','STARTING','PRINTING','UNCERTAIN'))`, cluster, printer, job, printer, cluster, time.Now().Unix()-15, auto, auto, printer))
}
func (d *Database) Transition(id int64, from, to string) error {
	switch from + ":" + to {
	case "RESERVED:UPLOADING", "RESERVED:FAILED", "UPLOADING:FAILED", "UPLOADING:STARTING", "UPLOADING:UNCERTAIN", "UNCERTAIN:FAILED", "STARTING:FAILED":
	default:
		return ErrConflict
	}
	return changed(d.Conn.Exec("UPDATE print_jobs SET status=? WHERE id=? AND status=?", to, id, from))
}

// Observe associates events with the exact uploaded file. A historical completion
// cannot finish a new job until a matching active print has been seen.
func (d *Database) Observe(printer int64, state, file string) error {
	state = strings.ToUpper(state)
	file = path.Base(strings.ReplaceAll(file, "\\", "/"))
	terminal := ""
	switch state {
	case "STANDBY", "IDLE":
		state = "IDLE"
	case "COMPLETE", "FINISHED":
		terminal = "COMPLETED"
		state = "IDLE"
	case "CANCELLED", "CANCELED":
		terminal = "CANCELLED"
		state = "IDLE"
	case "ERROR", "FAILED":
		terminal = "FAILED"
		state = "ERROR"
	case "PRINTING", "PAUSED":
	default:
		state = "OFFLINE"
	}
	tx, e := d.Conn.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = changed(tx.Exec("UPDATE printers SET status=? WHERE id=?", state, printer)); e != nil {
		return e
	}
	if _, e = tx.Exec("INSERT OR REPLACE INTO observations VALUES(?,?)", printer, time.Now().Unix()); e != nil {
		return e
	}
	if file == "." || file == "/" {
		return tx.Commit()
	}
	now := time.Now()
	if state == "PRINTING" || state == "PAUSED" {
		_, e = tx.Exec(`UPDATE print_jobs SET status='PRINTING',started_at=coalesce(started_at,?) WHERE target_printer_id=? AND filename=? AND status IN ('UPLOADING','STARTING','UNCERTAIN')`, now, printer, file)
		if e != nil {
			return e
		}
	}
	if terminal == "" {
		return tx.Commit()
	}
	var id int64
	var start time.Time
	var grams float64
	var material string
	e = tx.QueryRow(`SELECT id,started_at,coalesce(filament_weight_g,0),coalesce(filament_type,'') FROM print_jobs WHERE target_printer_id=? AND filename=? AND status='PRINTING' AND started_at IS NOT NULL`, printer, file).Scan(&id, &start, &grams, &material)
	if errors.Is(e, sql.ErrNoRows) {
		return tx.Commit()
	}
	if e != nil {
		return e
	}
	seconds := max(int64(now.Sub(start).Seconds()), 0)
	if e = changed(tx.Exec("UPDATE print_jobs SET status=?,completed_at=? WHERE id=? AND status='PRINTING'", terminal, now, id)); e != nil {
		return e
	}
	if e = changed(tx.Exec(`INSERT INTO print_history(job_id,filename,filament_type,printer_model,printer_id,printer_name,cluster_id,cluster_name,estimated_time_s,actual_time_s,status,started_at,completed_at)
 SELECT j.id,j.filename,j.filament_type,j.printer_model,p.id,p.name,c.id,c.name,j.estimated_time_s,?,j.status,j.started_at,j.completed_at FROM print_jobs j JOIN printers p ON p.id=j.target_printer_id JOIN clusters c ON c.id=j.target_cluster_id WHERE j.id=?`, seconds, id)); e != nil {
		return e
	}
	ok := terminal == "COMPLETED"
	_, e = tx.Exec(`INSERT INTO printer_stats(printer_id,total_print_time_s,total_prints,successful_prints,failed_prints) VALUES(?,?,1,?,?)
 ON CONFLICT(printer_id) DO UPDATE SET total_print_time_s=total_print_time_s+excluded.total_print_time_s,total_prints=total_prints+1,successful_prints=successful_prints+excluded.successful_prints,failed_prints=failed_prints+excluded.failed_prints,last_updated=CURRENT_TIMESTAMP`, printer, seconds, ok, !ok)
	if e != nil {
		return e
	}
	if ok && grams > 0 && material != "" && material != "Unknown" {
		_, e = tx.Exec(`UPDATE spools SET remaining_weight_g=max(0,remaining_weight_g-?) WHERE id=(SELECT min(id) FROM spools WHERE assigned_printer_id=? AND material=? GROUP BY assigned_printer_id HAVING count(*)=1)`, grams, printer, material)
		if e != nil {
			return e
		}
	}
	return tx.Commit()
}

// A missed terminal event must not release a printer without confirmation.
// Both recovery listing and resolution require the same fresh idle evidence.
const recoverable = "(status IN ('UNCERTAIN','STARTING') OR (status='PRINTING' AND EXISTS (SELECT 1 FROM printers p JOIN observations o ON o.printer_id=p.id WHERE p.id=print_jobs.target_printer_id AND p.status='IDLE' AND o.seen>=unixepoch()-15)))"

func (d *Database) Resolve(id int64) error {
	tx, err := d.Conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Only observed starts have history. No duration or spool delta can be
	// inferred from a missing terminal report.
	if err = changed(tx.Exec("UPDATE print_jobs SET status=CASE WHEN started_at IS NULL THEN 'FAILED' ELSE 'UNKNOWN' END,completed_at=? WHERE id=? AND "+recoverable, time.Now(), id)); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO print_history(job_id,filename,filament_type,printer_model,printer_id,printer_name,cluster_id,cluster_name,estimated_time_s,actual_time_s,status,failure_reason,started_at,completed_at)
 SELECT j.id,j.filename,coalesce(j.filament_type,''),j.printer_model,p.id,p.name,c.id,c.name,coalesce(j.estimated_time_s,0),0,j.status,'Operator resolved missed completion. Duration and consumption unknown.',j.started_at,j.completed_at
 FROM print_jobs j JOIN printers p ON p.id=j.target_printer_id JOIN clusters c ON c.id=j.target_cluster_id WHERE j.id=? AND j.status='UNKNOWN'`, id)
	if err != nil {
		return err
	}
	return tx.Commit()
}
func (d *Database) Available(id int64) bool {
	var n int
	e := d.Conn.QueryRow(`SELECT count(*) FROM printers p JOIN observations o ON p.id=o.printer_id WHERE p.id=? AND `+permittedDevice+` AND p.status='IDLE' AND o.seen>=? AND NOT EXISTS(SELECT 1 FROM print_jobs WHERE target_printer_id=p.id AND status IN ('RESERVED','ASSIGNED','UPLOADING','STARTING','UNCERTAIN','PRINTING'))`, id, time.Now().Unix()-15).Scan(&n)
	return e == nil && n == 1
}

// One clearance permits one automatic dispatch. It expires on restart or any non-idle report.
func (d *Database) Arm(id int64) error {
	return d.ArmWithMaterial(id, false)
}
func (d *Database) ArmWithMaterial(id int64, external bool) error {
	tx, err := d.Conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = changed(tx.Exec(`INSERT OR REPLACE INTO ready SELECT p.id,unixepoch()+900 FROM printers p JOIN observations o ON o.printer_id=p.id WHERE p.id=? AND `+permittedDevice+` AND p.status='IDLE' AND o.seen>=unixepoch()-15 AND NOT EXISTS(SELECT 1 FROM print_jobs WHERE target_printer_id=p.id AND status IN ('RESERVED','ASSIGNED','UPLOADING','STARTING','PRINTING','UNCERTAIN'))`, id)); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM external_ready WHERE printer_id=?", id); err != nil {
		return err
	}
	if external {
		if _, err = tx.Exec("INSERT INTO external_ready VALUES(?)", id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (d *Database) Ready(id int64) bool {
	var n int
	return d.Conn.QueryRow("SELECT count(*) FROM ready WHERE printer_id=? AND expires>=unixepoch()", id).Scan(&n) == nil && n == 1 && d.Available(id)
}
