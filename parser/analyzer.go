// Package parser provides analysis for slicer-processed files (GCODE and Sliced 3MF)
package parser

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// AnalysisResult contains parsed file information
type AnalysisResult struct {
	Filename          string  `json:"filename"`
	FileSize          int64   `json:"file_size"`
	EstimatedTimeS    int64   `json:"estimated_time_s"`
	FilamentWeight    float32 `json:"filament_weight_g"`
	FilamentType      string  `json:"filament_type"`
	ThumbnailURL      string  `json:"thumbnail_url"`
	LayerHeight       float32 `json:"layer_height"`
	Infill            string  `json:"infill"`
	NozzleTemp        float32 `json:"nozzle_temp"`
	BedTemp           float32 `json:"bed_temp"`
	HasMultiColor     bool    `json:"has_multi_color"`
	ColorCount        int     `json:"color_count"`
	PrinterModel      string  `json:"printer_model"`
	IsSliced          bool    `json:"is_sliced"`
	ModelSource       string  `json:"model_source"`
	ModelHint         string  `json:"model_hint"`
	MaterialHint      string  `json:"material_hint"`
	Plate             int     `json:"plate"`
	MaterialCount     int     `json:"material_count"`
	AutoEligible      bool    `json:"auto_eligible"`
	ReviewReason      string  `json:"review_reason"`
	Blocked           bool    `json:"blocked"`
	modelConflict     bool
	materialConflict  bool
	embeddedMaterials []string
}

var modelMap = map[string]string{
	"N1":  "Bambu Lab A1 mini",
	"N2S": "Bambu Lab A1",
	"X1":  "Bambu Lab X1",
	"X1C": "Bambu Lab X1C",
	"P1P": "Bambu Lab P1P",
	"P1S": "Bambu Lab P1S",
}

// AnalyzeFile analyzes GCODE and Sliced 3MF files
func AnalyzeFile(filePath, uploadDir string) (*AnalysisResult, error) {
	ext := strings.ToLower(filepath.Ext(filePath))

	switch ext {
	case ".3mf":
		return analyze3MF(filePath, uploadDir)
	case ".gcode", ".g":
		return analyzeGCODE(filePath, uploadDir)
	default:
		return nil, fmt.Errorf("unsupported file type: %s", ext)
	}
}

func extractFile(file *zip.File, destPath string) error {
	dir := filepath.Dir(destPath)
	_ = os.MkdirAll(dir, 0755)
	rc, err := file.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.Create(destPath)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, rc)
	return err
}

func parseTimeEstimate(timeStr string) int64 {
	var total int64
	hParts := strings.Split(timeStr, "h")
	if len(hParts) > 1 {
		h, _ := strconv.ParseInt(strings.TrimSpace(hParts[0]), 10, 64)
		total += h * 3600
		timeStr = hParts[1]
	}
	mParts := strings.Split(timeStr, "m")
	if len(mParts) > 1 {
		m, _ := strconv.ParseInt(strings.TrimSpace(mParts[0]), 10, 64)
		total += m * 60
		timeStr = mParts[1]
	}
	sParts := strings.Split(timeStr, "s")
	s, _ := strconv.ParseInt(strings.TrimSpace(sParts[0]), 10, 64)
	total += s
	return total
}

func parseFilamentUsed(line string) float32 {
	parts := strings.Split(line, "[g]")
	if len(parts) < 2 {
		return 0
	}
	valPart := strings.Split(parts[1], "=")
	if len(valPart) < 2 {
		return 0
	}
	valueStr := strings.Trim(strings.TrimSpace(valPart[1]), "; \"'")
	var weight float32
	fmt.Sscanf(valueStr, "%f", &weight)
	return weight
}

var platePath = regexp.MustCompile(`^Metadata/plate_([1-9][0-9]*)\.gcode$`)

func analyze3MF(filePath, uploadDir string) (*AnalysisResult, error) {
	result := newResult(filePath)
	r, err := zip.OpenReader(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open 3MF as zip: %w", err)
	}
	defer r.Close()

	var total uint64
	var gcode *zip.File
	seen := make(map[string]bool)
	for _, f := range r.File {
		if f.UncompressedSize64 > 512<<20 || total+f.UncompressedSize64 > 1<<30 {
			return nil, fmt.Errorf("archive too large")
		}
		total += f.UncompressedSize64
		if seen[f.Name] {
			return nil, fmt.Errorf("duplicate archive entry %q", f.Name)
		}
		seen[f.Name] = true
		if strings.HasSuffix(strings.ToLower(f.Name), ".gcode") {
			if gcode != nil {
				result.Blocked = true
			}
			gcode = f
		}
	}
	if gcode == nil {
		return nil, fmt.Errorf("missing sliced G-code")
	}
	if !result.Blocked {
		if match := platePath.FindStringSubmatch(gcode.Name); match != nil {
			result.Plate, _ = strconv.Atoi(match[1])
		}
		result.Blocked = result.Plate != 1
	}
	if result.Blocked {
		result.ReviewReason = "Bambu archives require exactly one sliced plate at Metadata/plate_1.gcode"
		result.finish()
		return result, nil
	}

	if gcode.UncompressedSize64 == 0 {
		return nil, fmt.Errorf("empty sliced G-code")
	}
	if err := parseArchiveEntry(gcode, result, parseGCODE); err != nil {
		return nil, err
	}
	for _, f := range r.File {
		switch {
		case f.Name == "Metadata/plate_1.json" || f.Name == "Metadata/project_settings.config":
			err = parseArchiveEntry(f, result, parseMetadataJSON)
		case strings.HasSuffix(f.Name, ".xml") || strings.HasSuffix(f.Name, ".model") ||
			strings.HasSuffix(f.Name, ".3mf") || f.Name == "Metadata/model_settings.config" ||
			f.Name == "Metadata/slice_info.config":
			err = parseArchiveEntry(f, result, parseMetadataXML)
		}
		if err != nil {
			return nil, err
		}
	}
	result.finish()
	for _, f := range r.File {
		ext := filepath.Ext(f.Name)
		if (ext == ".png" || ext == ".jpg") && f.UncompressedSize64 <= 8<<20 {
			safeName := result.Filename + ext
			if extractFile(f, filepath.Join(uploadDir, "thumbnails", safeName)) == nil {
				result.ThumbnailURL = "/uploads/thumbnails/" + safeName
				break
			}
		}
	}
	return result, nil
}

func parseArchiveEntry(file *zip.File, result *AnalysisResult, parse func(io.Reader, *AnalysisResult) error) error {
	rc, err := file.Open()
	if err == nil {
		defer rc.Close()
		err = parse(rc, result)
	}
	if err != nil {
		return fmt.Errorf("read %q: %w", file.Name, err)
	}
	return nil
}

func analyzeGCODE(filePath, _ string) (*AnalysisResult, error) {
	result := newResult(filePath)
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if err := parseGCODE(file, result); err != nil {
		return nil, err
	}
	result.finish()
	return result, nil
}

func newResult(filePath string) *AnalysisResult {
	result := &AnalysisResult{
		Filename:     filepath.Base(filePath),
		FilamentType: "Unknown",
		PrinterModel: "Unknown",
		IsSliced:     true,
	}
	if info, err := os.Stat(filePath); err == nil {
		result.FileSize = info.Size()
	}
	return result
}

func (r *AnalysisResult) finish() {
	name := strings.ToUpper(r.Filename)
	for _, material := range []string{"PETG", "PLA", "ABS", "ASA", "TPU", "PC", "PET", "PA", "CF"} {
		if strings.Contains(name, material) {
			r.MaterialHint = material
			break
		}
	}
	for _, model := range []string{"X1C", "X1", "P1P", "P1S", "A1"} {
		if strings.Contains(name, model) {
			r.ModelHint = "Bambu Lab " + model
			break
		}
	}
	r.HasMultiColor = r.MaterialCount > 1
	r.ColorCount = r.MaterialCount
	if r.modelConflict {
		r.ModelSource = "conflicting"
	}
	if r.ReviewReason != "" {
		return
	}
	switch {
	case r.modelConflict:
		r.ReviewReason = "Conflicting embedded printer models"
	case r.materialConflict:
		r.ReviewReason = "Conflicting embedded material metadata"
	case r.ModelSource == "":
		r.ReviewReason = "Missing embedded printer model"
	case r.MaterialCount == 0:
		r.ReviewReason = "Missing embedded material metadata"
	case r.MaterialCount > 1:
		r.ReviewReason = "Multiple materials require manual selection"
	case r.Plate == 0 && strings.HasPrefix(strings.ToLower(r.PrinterModel), "bambu lab "):
		r.ReviewReason = "Bambu dispatch requires a sliced plate 1 archive"
	default:
		r.AutoEligible = true
	}
}

func (r *AnalysisResult) recordModel(value string) {
	value = strings.TrimSpace(value)
	if value == "" || strings.EqualFold(value, "unknown") || strings.EqualFold(value, "generic") {
		return
	}
	if readable, ok := modelMap[strings.ToUpper(value)]; ok {
		value = readable
	}
	if r.ModelSource == "" {
		r.PrinterModel = value
		r.ModelSource = "embedded"
	} else if !strings.EqualFold(r.PrinterModel, value) {
		r.modelConflict = true
	}
}

func (r *AnalysisResult) recordMaterials(materials []string) {
	if len(materials) == 0 {
		return
	}
	for i, material := range materials {
		materials[i] = strings.Trim(strings.TrimSpace(material), "\"'")
		if materials[i] == "" || strings.EqualFold(materials[i], "unknown") {
			r.materialConflict = true
		}
	}
	if len(r.embeddedMaterials) == 0 {
		r.embeddedMaterials = materials
		if materials[0] != "" {
			r.FilamentType = materials[0]
		}
	} else if len(r.embeddedMaterials) != len(materials) {
		r.materialConflict = true
	} else {
		for i, material := range materials {
			if !strings.EqualFold(r.embeddedMaterials[i], material) {
				r.materialConflict = true
			}
		}
	}

	r.MaterialCount = max(r.MaterialCount, len(materials))
}

func parseGCODE(reader io.Reader, result *AnalysisResult) error {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), 8<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		comment, ok := strings.CutPrefix(line, ";")
		if !ok {
			continue
		}
		key, value, ok := strings.Cut(comment, "=")
		if !ok {
			key, value, ok = strings.Cut(comment, ":")
		}
		if ok {
			key = strings.ToLower(strings.TrimSpace(key))
			value = strings.Trim(strings.TrimSpace(value), "\"'")
			if strings.Contains(key, "estimated printing time") && result.EstimatedTimeS == 0 {
				result.EstimatedTimeS = parseTimeEstimate(value)
			} else if strings.Contains(key, "filament used") && strings.Contains(key, "[g]") && result.FilamentWeight == 0 {
				result.FilamentWeight = parseFilamentUsed(line)
			} else {
				applyMetadataValue(key, value, result)
			}
		}
	}
	return scanner.Err()
}

func parseMetadataJSON(reader io.Reader, result *AnalysisResult) error {
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return err
	}
	if len(data) > limit {
		return fmt.Errorf("metadata exceeds size limit")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	start, err := decoder.Token()
	if err != nil {
		return err
	}
	if start != json.Delim('{') {
		return fmt.Errorf("expected a metadata object")
	}
	metadata := make(map[string]json.RawMessage)
	// Every routing field contributes evidence, including repeated JSON keys.
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		key := token.(string)
		var field json.RawMessage
		if err := decoder.Decode(&field); err != nil {
			return err
		}
		switch key {
		case "printer_model", "printer_model_id", "model_id", "filament_type":
		case "estimated_time", "estimated_time_s", "filament_weights":
			metadata[key] = field
			continue
		default:
			continue
		}
		var value string
		if err := json.Unmarshal(field, &value); err == nil {
			applyMetadataValue(key, value, result)
		} else if key == "filament_type" {
			var materials []string
			if err := json.Unmarshal(field, &materials); err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
			result.recordMaterials(materials)
		} else {
			return fmt.Errorf("%s: %w", key, err)
		}
	}
	if _, err := decoder.Token(); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return fmt.Errorf("unexpected content after metadata object")
	}
	if result.EstimatedTimeS == 0 {
		var estimate string
		if json.Unmarshal(metadata["estimated_time"], &estimate) == nil {
			result.EstimatedTimeS = parseTimeEstimate(estimate)
		}
		if result.EstimatedTimeS == 0 {
			_ = json.Unmarshal(metadata["estimated_time_s"], &result.EstimatedTimeS)
		}
	}
	if result.FilamentWeight == 0 {
		var weights []float32
		if json.Unmarshal(metadata["filament_weights"], &weights) == nil && len(weights) > 0 {
			result.FilamentWeight = weights[0]
		}
	}
	return nil
}

func parseMetadataXML(reader io.Reader, result *AnalysisResult) error {
	decoder := xml.NewDecoder(reader)
	var materials []string
	var roots, depth int
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			if roots != 1 || depth != 0 {
				return fmt.Errorf("expected one XML document")
			}
			result.recordMaterials(materials)
			return nil
		}
		if err != nil {
			return err
		}
		switch element := token.(type) {
		case xml.StartElement:
			if depth == 0 {
				roots++
			}
			depth++
			var key, value, material string
			for _, attr := range element.Attr {
				switch attr.Name.Local {
				case "key", "name":
					key = attr.Value
				case "value", "content":
					value = attr.Value
				case "type":
					material = attr.Value
				case "used_g":
					if element.Name.Local == "filament" {
						applyMetadataValue("weight", attr.Value, result)
					}
				default:
					applyMetadataValue(attr.Name.Local, attr.Value, result)
				}
			}
			if element.Name.Local == "filament" {
				materials = append(materials, material)
			}
			if element.Name.Local == "metadata" && key != "" && value == "" {
				if err := decoder.DecodeElement(&value, &element); err != nil {
					return err
				}
				depth--
				value = strings.TrimSpace(value)
			}
			applyMetadataValue(key, value, result)
		case xml.EndElement:
			depth--
		}
	}
}

func applyMetadataValue(key, value string, result *AnalysisResult) {
	switch strings.ToLower(key) {
	case "printer_model", "printer_model_id", "model_id":
		result.recordModel(value)
	case "filament_type":
		if value != "" {
			result.recordMaterials(strings.Split(strings.ReplaceAll(value, ";", ","), ","))
		}
	case "estimated_time", "print_time", "prediction":
		if v, err := strconv.ParseInt(value, 10, 64); err == nil && result.EstimatedTimeS == 0 {
			result.EstimatedTimeS = v
		}
	case "weight", "layer_height", "bed_temperature", "first_layer_bed_temperature", "temperature",
		"nozzle_temperature", "first_layer_temperature":
		var target *float32
		switch key {
		case "weight":
			target = &result.FilamentWeight
		case "layer_height":
			target = &result.LayerHeight
		case "bed_temperature", "first_layer_bed_temperature":
			target = &result.BedTemp
		default:
			target = &result.NozzleTemp
		}
		if v, err := strconv.ParseFloat(value, 32); err == nil && *target == 0 {
			*target = float32(v)
		}
	}
}
