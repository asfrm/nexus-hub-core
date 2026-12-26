package db

import (
	"errors"
	"nexus-hub-core/api"
	"slices"
)

var ErrUnsupported = errors.New("unsupported printer action")

func Actions(kind string) []string {
	switch kind {
	case "MOONRAKER":
		return []string{"pause", "resume", "stop", "estop"}
	case "BAMBULAB":
		return []string{"pause", "resume", "stop", "g28", "light_on", "light_off"}
	}
	return nil
}

// StartCommand serializes home admission with Reserve on the same connection.
// Stop and emergency stop remain available during printing.
func (d *Database) StartCommand(id int64, action string) (api.CommandResult, Printer, error) {
	var p Printer
	var cmd api.CommandResult
	tx, err := d.Conn.Begin()
	if err != nil {
		return cmd, p, err
	}
	defer tx.Rollback()
	err = tx.QueryRow("SELECT id,printer_type,ip_address FROM printers WHERE id=?", id).Scan(&p.ID, &p.PrinterType, &p.IPAddress)
	if err != nil {
		return cmd, p, err
	}
	if action == "home" {
		action = "g28"
	}
	if !slices.Contains(Actions(p.PrinterType), action) {
		return cmd, p, ErrUnsupported
	}
	if action == "g28" {
		err = changed(tx.Exec(`UPDATE printers AS p SET status='OFFLINE' WHERE p.id=? AND `+permittedDevice+`
 AND p.status='IDLE' AND EXISTS(SELECT 1 FROM observations WHERE printer_id=p.id AND seen>=unixepoch()-15)
 AND NOT EXISTS(SELECT 1 FROM print_jobs WHERE target_printer_id=p.id AND status IN ('RESERVED','ASSIGNED','UPLOADING','STARTING','PRINTING','UNCERTAIN'))`, id))
		if err != nil {
			return cmd, p, err
		}
	}
	r, err := tx.Exec("INSERT INTO commands(printer_id,action,state) VALUES(?,?,'accepted')", id, action)
	if err != nil {
		return cmd, p, err
	}
	n, err := r.LastInsertId()
	if err != nil {
		return cmd, p, err
	}
	cmd = api.CommandResult{ID: n, PrinterID: id, Action: action, State: "accepted"}
	return cmd, p, tx.Commit()
}

func (d *Database) FinishCommand(cmd api.CommandResult) error {
	tx, err := d.Conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = changed(tx.Exec("UPDATE commands SET state=? WHERE id=? AND state='accepted'", cmd.State, cmd.ID)); err != nil {
		return err
	}
	if cmd.Action == "g28" {
		// Discard reports received while the movement was being submitted.
		if _, err = tx.Exec("DELETE FROM observations WHERE printer_id=?", cmd.PrinterID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d *Database) Command(id int64) (api.CommandResult, error) {
	var cmd api.CommandResult
	err := d.Conn.QueryRow("SELECT id,printer_id,action,state FROM commands WHERE id=?", id).Scan(&cmd.ID, &cmd.PrinterID, &cmd.Action, &cmd.State)
	return cmd, err
}
