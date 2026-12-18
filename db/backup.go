package db

import (
	"database/sql"
	"fmt"
	"os"
)

// Backup avoids application startup migrations and leaves the running queue alone.
func Backup(source, dest string) error {
	if _, err := os.Stat(source); err != nil {
		return err
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	conn, err := sql.Open("sqlite", source)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err = conn.Exec("VACUUM INTO ?", dest); err != nil {
		os.Remove(dest)
		return fmt.Errorf("snapshot: %w", err)
	}
	return nil
}
