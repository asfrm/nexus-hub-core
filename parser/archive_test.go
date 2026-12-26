package parser

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strconv"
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

func TestRawRoutingEvidence(t *testing.T) {
	tests := []struct {
		name, contents, model, material string
		eligible                        bool
	}{
		{"X1.gcode", "; printer_model = Bambu Lab P1S\n", "Bambu Lab P1S", "Unknown", false},
		{"ABS.gcode", "; filament_type = PLA\n", "Unknown", "PLA", false},
		{"P1S-PLA.gcode", "G1 X1\n", "Unknown", "Unknown", false},
		{"part.gcode", "; printer_model = Voron\n; filament_type = PLA\n", "Voron", "PLA", true},
		{"part.gcode", "; printer_model = Voron\n; filament_type = PLA;PLA\n", "Voron", "PLA", false},
		{"part.gcode", "; printer_model = Voron\n; filament_type = PLA\n; model_id = X1\n", "Voron", "PLA", false},
	}
	for i, tt := range tests {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, tt.name)
			if err := os.WriteFile(path, []byte(tt.contents), 0600); err != nil {
				t.Fatal(err)
			}
			r, err := AnalyzeFile(path, dir)
			if err != nil {
				t.Fatal(err)
			}
			if r.PrinterModel != tt.model || r.FilamentType != tt.material || r.AutoEligible != tt.eligible ||
				r.Blocked || (r.ReviewReason == "") != tt.eligible {
				t.Fatalf("unexpected routing evidence %+v", r)
			}
		})
	}
}

func TestArchiveRoutingEvidence(t *testing.T) {
	const plate = "Metadata/plate_1.gcode"
	const gcode = "; printer_model = Bambu Lab P1S\n; filament_type = PLA\nG1 X123\n"
	tests := []struct {
		name                       string
		entries                    map[string]string
		eligible, blocked, invalid bool
	}{
		{name: "verified", entries: map[string]string{plate: gcode, "Metadata/project_settings.config": `{"printer_model":"P1S","filament_type":["PLA"]}`}, eligible: true},
		{name: "missing material", entries: map[string]string{plate: "; printer_model = P1S"}},
		{name: "conflicting model", entries: map[string]string{plate: gcode, "Metadata/slice_info.config": `<config><metadata key="printer_model_id" value="X1"/></config>`}},
		{name: "conflicting material", entries: map[string]string{plate: gcode, "Metadata/plate_1.json": `{"filament_type":["PETG"]}`}},
		{name: "conflicting repeated model", entries: map[string]string{plate: gcode, "Metadata/project_settings.config": `{"printer_model":"X1","printer_model":"P1S"}`}},
		{name: "conflicting repeated material", entries: map[string]string{plate: gcode, "Metadata/project_settings.config": `{"filament_type":["PETG"],"filament_type":["PLA"]}`}},
		{name: "multiple materials", entries: map[string]string{plate: gcode, "Metadata/plate_1.json": `{"filament_type":["PLA","PLA"]}`}},
		{name: "multiple plates", entries: map[string]string{plate: gcode, "Metadata/plate_2.gcode": gcode}, blocked: true},
		{name: "plate two", entries: map[string]string{"Metadata/plate_2.gcode": gcode}, blocked: true},
		{name: "unexpected location", entries: map[string]string{"plate_1.gcode": gcode}, blocked: true},
		{name: "corrupt JSON", entries: map[string]string{plate: gcode, "Metadata/plate_1.json": "{"}, invalid: true},
		{name: "corrupt XML", entries: map[string]string{plate: gcode, "Metadata/slice_info.config": "<config>"}, invalid: true},
		{name: "CRC error", entries: map[string]string{plate: gcode}, invalid: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "X1-ABS.gcode.3mf")
			var archive bytes.Buffer
			zw := zip.NewWriter(&archive)
			for name, contents := range tt.entries {
				w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := io.WriteString(w, contents); err != nil {
					t.Fatal(err)
				}
			}
			if err := zw.Close(); err != nil {
				t.Fatal(err)
			}
			data := archive.Bytes()
			if tt.name == "CRC error" {
				data = bytes.Replace(data, []byte("G1 X123"), []byte("G1 X456"), 1)
			}
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			r, err := AnalyzeFile(path, dir)
			if tt.invalid {
				if err == nil {
					t.Fatalf("expected invalid archive, got %+v", r)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if r.AutoEligible != tt.eligible || r.Blocked != tt.blocked || (r.ReviewReason == "") != tt.eligible {
				t.Fatalf("unexpected routing evidence %+v", r)
			}
			if tt.eligible && (r.Plate != 1 || r.PrinterModel != "Bambu Lab P1S" || r.ModelSource != "embedded" ||
				r.MaterialCount != 1 || r.FilamentType != "PLA" || r.ModelHint != "Bambu Lab X1" || r.MaterialHint != "ABS") {
				t.Fatalf("unexpected verified plate evidence %+v", r)
			}
		})
	}
}
