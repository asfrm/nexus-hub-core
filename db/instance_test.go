package db

import "testing"

func TestSingleInstance(t *testing.T) {
	path := t.TempDir() + "/hub.db"
	unlock, e := LockInstance(path)
	if e != nil {
		t.Fatal(e)
	}
	if another, e := LockInstance(path); e == nil {
		another()
		unlock()
		t.Fatal("second lock acquired")
	}
	unlock()
	again, e := LockInstance(path)
	if e != nil {
		t.Fatal(e)
	}
	again()
}
