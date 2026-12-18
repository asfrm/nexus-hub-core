package parser

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func TestRequirePlate(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"Metadata/plate_1.json", "Metadata/plate_1.gcode"} {
		file := filepath.Join(dir, "fixture.gcode.3mf")
		f, e := os.Create(file)
		if e != nil {
			t.Fatal(e)
		}
		z := zip.NewWriter(f)
		w, e := z.Create(name)
		if e != nil {
			t.Fatal(e)
		}
		w.Write([]byte("G1 X1"))
		z.Close()
		f.Close()
		_, e = AnalyzeFile(file, dir)
		if (e == nil) != (name == "Metadata/plate_1.gcode") {
			t.Fatal(name, e)
		}
	}
}
