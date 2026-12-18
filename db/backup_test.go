package db

import (
	"path/filepath"
	"testing"
)

func TestBackup(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "hub.db")
	dst := filepath.Join(dir, "snapshot.db")
	d, e := NewDatabase(src)
	if e != nil {
		t.Fatal(e)
	}
	defer d.Conn.Close()
	seed(t, d)
	if e = Backup(src, dst); e != nil {
		t.Fatal(e)
	}
	if Backup(src, dst) == nil {
		t.Fatal("overwrote backup")
	}
	copy, e := NewDatabase(dst)
	if e != nil {
		t.Fatal(e)
	}
	defer copy.Conn.Close()
	jobs, e := copy.GetPendingJobs()
	if e != nil || len(jobs) != 2 {
		t.Fatal(jobs, e)
	}
}
