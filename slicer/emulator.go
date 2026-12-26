package slicer

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"nexus-hub-core/api"
	"nexus-hub-core/db"
	"nexus-hub-core/parser"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func UploadGCodeHandler(database *db.Database, hub *api.Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uploadDir := "./uploads"
		if err := os.MkdirAll(uploadDir, 0755); err != nil {
			http.Error(w, "Failed to create upload directory", http.StatusInternalServerError)
			return
		}

		// Read multipart form with 100MB limit
		r.ParseMultipartForm(100 << 20)
		file, handler, err := r.FormFile("file")
		if err != nil {
			http.Error(w, "Upload error", http.StatusBadRequest)
			return
		}
		defer file.Close()

		// Validate file extension
		ext := strings.ToLower(filepath.Ext(handler.Filename))
		allowedExts := map[string]bool{
			".gcode":     true,
			".g":         true,
			".3mf":       true,
			".gcode.3mf": true,
		}

		if !allowedExts[ext] && !strings.HasSuffix(strings.ToLower(handler.Filename), ".gcode.3mf") {
			http.Error(w, "Invalid file type. Supported: .gcode, .3mf (sliced only)", http.StatusBadRequest)
			return
		}
		stored, meta, err := Store(database, handler.Filename, file)
		if err != nil {
			http.Error(w, "Upload rejected", 400)
			return
		}
		// Log to system
		hub.Send(api.NexusPacket{
			EventType: "SYSTEM_LOG",
			Log: &api.LogPayload{
				Module:    "SLICER",
				Level:     "INFO",
				Message:   fmt.Sprintf("Task '%s' accepted for cluster: [%s] (Filament: %s)", handler.Filename, meta.PrinterModel, meta.FilamentType),
				Timestamp: time.Now(),
			},
		})

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"result": map[string]interface{}{
				"action": "upload",
				"item": map[string]string{
					"path": stored,
				},
			},
		})
	}
}

// Store keeps the original suffix for slicer detection while separating repeated names.
func Store(d *db.Database, name string, src io.Reader) (string, *parser.AnalysisResult, error) {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || strings.ContainsAny(name, "*:") {
		return "", nil, fmt.Errorf("invalid name")
	}
	if err := os.MkdirAll("uploads/thumbnails", 0755); err != nil {
		return "", nil, err
	}
	f, err := os.CreateTemp("uploads", "job-*-"+name)
	if err != nil {
		return "", nil, err
	}
	path := f.Name()
	ok := false
	defer func() {
		if !ok {
			os.Remove(path)
		}
	}()
	n, err := io.Copy(f, src)
	closeErr := f.Close()
	if err != nil || closeErr != nil || n == 0 {
		return "", nil, fmt.Errorf("incomplete upload")
	}
	a, err := parser.AnalyzeFile(path, "uploads")
	if err != nil {
		return "", nil, err
	}
	stored := filepath.Base(path)
	if a.MaterialCount > 1 {
		a.Blocked = true
		a.AutoEligible = false
		a.ReviewReason = "Multiple materials need a complete tray mapping, which is not yet supported"
	}
	if err = d.EnqueueReviewed(stored, a.FilamentType, a.PrinterModel, uint64(a.EstimatedTimeS), a.FilamentWeight, a.ThumbnailURL, db.Review{AutoEligible: a.AutoEligible, Blocked: a.Blocked, Reason: a.ReviewReason}); err != nil {
		return "", nil, err
	}
	ok = true
	return stored, a, nil
}
