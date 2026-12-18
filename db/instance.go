package db

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
)

// An exclusive transaction on a companion file leaves the live database
// readable for backups. The OS releases the lock even after a crash.
func LockInstance(path string) (func(), error) {
	abs, e := filepath.Abs(path)
	if e != nil {
		return nil, e
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	lock, e := sql.Open("sqlite", abs+".instance")
	if e != nil {
		return nil, e
	}
	lock.SetMaxOpenConns(1)
	if _, e = lock.Exec("BEGIN EXCLUSIVE"); e != nil {
		lock.Close()
		return nil, fmt.Errorf("cannot lock %s, check for another running instance: %w", abs, e)
	}
	return func() { lock.Exec("ROLLBACK"); lock.Close() }, nil
}
