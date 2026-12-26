package db

import (
	"database/sql"
	"net"
	"strconv"
	"strings"
	"time"
)

// A missing review (including jobs from previous versions) never authorizes automation.
type Review struct {
	AutoEligible bool
	Blocked      bool
	Reason       string
}

func (d *Database) EnqueueReviewed(filename, filament, model string, seconds uint64, grams float32, thumbnail string, review Review) error {
	tx, err := d.Conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := tx.Exec(`INSERT INTO print_jobs(filename,filament_type,printer_model,estimated_time_s,status,created_at,filament_weight_g,thumbnail_url) VALUES(?,?,?,?,'PENDING',?,?,?)`, filename, filament, model, seconds, time.Now(), grams, thumbnail)
	if err != nil {
		return err
	}
	id, err := r.LastInsertId()
	if err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO job_review(job_id,eligible,blocked,reason) VALUES(?,?,?,?)", id, review.AutoEligible && !review.Blocked, review.Blocked, review.Reason); err != nil {
		return err
	}
	return tx.Commit()
}

// Moonraker URLs are constructed with http://, so an omitted port means 80.
func deviceKey(kind, address, serial string) string {
	if kind == "BAMBULAB" && strings.TrimSpace(serial) != "" {
		return "serial:" + strings.ToUpper(strings.TrimSpace(serial))
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		host = strings.Trim(address, "[]")
		port = "80"
	}
	if n, e := strconv.Atoi(port); e == nil {
		port = strconv.Itoa(n)
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if ip := net.ParseIP(host); ip != nil {
		host = ip.String()
	}
	return kind + ":" + net.JoinHostPort(host, port)
}

// Preserve conflicting legacy rows and history. Neither row may claim a job.
func indexDevices(tx *sql.Tx) error {
	rows, err := tx.Query("SELECT id,printer_type,ip_address,coalesce(serial,'') FROM printers")
	if err != nil {
		return err
	}
	defer rows.Close()
	keys := map[int64]string{}
	for rows.Next() {
		var id int64
		var kind, addr, serial string
		if err = rows.Scan(&id, &kind, &addr, &serial); err != nil {
			return err
		}
		keys[id] = deviceKey(kind, addr, serial)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM device_keys"); err != nil {
		return err
	}
	for id, key := range keys {
		if _, err = tx.Exec("INSERT INTO device_keys VALUES(?,?)", id, key); err != nil {
			return err
		}
	}
	return nil
}

const permittedDevice = `EXISTS (SELECT 1 FROM device_keys k WHERE k.printer_id=p.id
 AND NOT EXISTS (SELECT 1 FROM device_keys other WHERE other.identity=k.identity AND other.printer_id<>p.id))
 AND NOT EXISTS (SELECT 1 FROM commands cmd WHERE cmd.printer_id=p.id AND cmd.action='g28' AND cmd.state='accepted')`

func (d *Database) UniqueDevice(id int64) bool {
	var unique bool
	return d.Conn.QueryRow("SELECT count(*)=1 FROM device_keys WHERE identity=(SELECT identity FROM device_keys WHERE printer_id=?)", id).Scan(&unique) == nil && unique
}
