package slicer

import (
	"nexus-hub-core/db"
	"os"
	"strings"
	"testing"
)

func TestUnique(t *testing.T) {
	t.Chdir(t.TempDir())
	d, e := db.NewDatabase("test.db")
	if e != nil {
		t.Fatal(e)
	}
	defer d.Conn.Close()
	a, _, e := Store(d, "demo.gcode", strings.NewReader("G1 X1"))
	if e != nil {
		t.Fatal(e)
	}
	b, _, e := Store(d, "demo.gcode", strings.NewReader("G1 X2"))
	if e != nil {
		t.Fatal(e)
	}
	data, e := os.ReadFile("uploads/" + a)
	if e != nil || a == b || string(data) != "G1 X1" {
		t.Fatal(a, b, e)
	}
}
