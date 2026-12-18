package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"nexus-hub-core/dispatcher"

	"net/http"
	"nexus-hub-core/api"
	"nexus-hub-core/db"
	"nexus-hub-core/parser"
	"nexus-hub-core/printer/bambu"
	"nexus-hub-core/printer/moonraker"
	"nexus-hub-core/printer/types"
	"nexus-hub-core/slicer"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var Version = "dev"

func routes(database *db.Database, hub *api.Hub) http.Handler {
	mux := http.NewServeMux()

	// --- 1. SERVICE ROUTES ---
	mux.HandleFunc("/server/files/upload", slicer.UploadGCodeHandler(database, hub))
	mux.HandleFunc("/ws", HandleWS(hub))

	// --- 1.5 SLICER GRABBER API (OctoPrint-compatible) ---
	mux.HandleFunc("/api/files/local", handleSlicerUpload(database, hub))

	// --- 1.6 HEALTH CHECK ---
	startTime := time.Now()
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		health := map[string]interface{}{
			"status":    "healthy",
			"timestamp": time.Now().Format(time.RFC3339),
			"version":   Version,
			"uptime":    time.Since(startTime).String(),
			"database":  "connected",
			"printers":  0,
		}

		// Check database
		if err := database.Conn.Ping(); err != nil {
			health["database"] = "disconnected"
			health["status"] = "degraded"
		}

		// Count printers
		clusters, _ := database.GetClustersWithPrinters()
		for _, c := range clusters {
			health["printers"] = health["printers"].(int) + len(c.Printers)
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(health)
	})

	// --- 1.5 NEW: Completed Jobs ---
	mux.HandleFunc("/api/jobs/completed", func(w http.ResponseWriter, r *http.Request) {
		rows, err := database.Conn.Query(`
            SELECT id, filename, filament_type, printer_model, estimated_time_s, status, 
                   target_cluster_id, target_printer_id, created_at 
            FROM print_jobs 
            WHERE status = 'COMPLETED' 
            ORDER BY created_at DESC 
            LIMIT 50
        `)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer rows.Close()

		jobs := []db.PrintJob{}
		for rows.Next() {
			var j db.PrintJob
			if err := rows.Scan(&j.ID, &j.Filename, &j.Filament, &j.PrinterModel,
				&j.EstimatedTimeS, &j.Status, &j.TargetClusterID, &j.TargetPrinterID, &j.CreatedAt); err == nil {
				jobs = append(jobs, j)
			}
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(jobs)
	})

	// --- 1.7 NEW: System Stats ---
	mux.HandleFunc("/api/stats", func(w http.ResponseWriter, r *http.Request) {
		pending, _ := database.GetPendingJobs()
		active, _ := database.GetJobList()
		clusters, _ := database.GetClustersWithPrinters()

		var totalPrinters, activePrinters int
		for _, c := range clusters {
			for _, p := range c.Printers {
				totalPrinters++
				if p.Status == "PRINTING" {
					activePrinters++
				}
			}
		}

		stats := map[string]interface{}{
			"pending_jobs":    len(pending),
			"active_jobs":     len(active),
			"total_clusters":  len(clusters),
			"total_printers":  totalPrinters,
			"active_printers": activePrinters,
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(stats)
	})

	// --- 1.8 NEW: Analytics Dashboard ---
	mux.HandleFunc("/api/analytics", func(w http.ResponseWriter, r *http.Request) {
		analytics, err := database.GetSystemAnalytics()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		// Add wear stats
		wearStats, err := database.GetPrinterWearStats()
		if err == nil {
			analytics["printer_wear"] = wearStats
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(analytics)
	})

	// --- 1.9 NEW: Print History ---
	mux.HandleFunc("/api/history", func(w http.ResponseWriter, r *http.Request) {
		limit := 50
		if l := r.URL.Query().Get("limit"); l != "" {
			if parsed, err := strconv.Atoi(l); err == nil {
				limit = parsed
			}
		}

		history, err := database.GetPrintHistory(limit)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(history)
	})

	// --- 1.10 NEW: Wear Stats ---
	mux.HandleFunc("/api/printers/wear", func(w http.ResponseWriter, r *http.Request) {
		wearStats, err := database.GetPrinterWearStats()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(wearStats)
	})

	// --- 1.11 NEW: Filament Spools ---
	mux.HandleFunc("/api/spools", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			spools, err := database.GetSpools()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(spools)

		case "POST":
			var req struct {
				Material    string  `json:"material"`
				Color       string  `json:"color"`
				ColorHex    string  `json:"color_hex"`
				TotalWeight float32 `json:"total_weight_g"`
				AssignedTo  int64   `json:"assigned_printer_id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "Bad JSON", http.StatusBadRequest)
				return
			}
			if err := database.AddSpool(req.Material, req.Color, req.ColorHex, req.TotalWeight, req.TotalWeight, req.AssignedTo); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]bool{"success": true})
		}
	})

	// --- 2. VAULT & JOB LIST (Queues) ---

	// Storage (PENDING)
	mux.HandleFunc("/api/jobs", func(w http.ResponseWriter, r *http.Request) {
		jobs, err := database.GetPendingJobs()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(jobs)
	})

	// Active list (ASSIGNED / PRINTING)
	mux.HandleFunc("/api/jobs/list", func(w http.ResponseWriter, r *http.Request) {
		jobs, err := database.GetJobList()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(jobs)
	})

	// Job assignment + PRINT TRIGGER
	mux.HandleFunc("/api/jobs/assign", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			JobID      int64 `json:"job_id"`
			ClusterID  int64 `json:"cluster_id"`
			PrinterID  int64 `json:"printer_id"`
			UseAMS     bool  `json:"use_ams"`
			AMSMapping []int `json:"ams_mapping"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "Bad JSON", http.StatusBadRequest)
			return
		}

		if err := dispatcher.Dispatch(database, hub, req.JobID, req.ClusterID, req.PrinterID, false, req.UseAMS, req.AMSMapping); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(map[string]bool{"accepted": true})
	})
	mux.HandleFunc("/api/automation", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			var req struct {
				Enabled *bool `json:"enabled"`
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Enabled == nil {
				http.Error(w, "enabled required", 400)
				return
			}
			if err := database.SetAuto(*req.Enabled); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
		} else if r.Method != "GET" {
			http.Error(w, "GET or POST required", 405)
			return
		}
		on, err := database.AutoEnabled()
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]bool{"enabled": on})
	})
	mux.HandleFunc("POST /api/printers/ready", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID    int64 `json:"printer_id"`
			Clear bool  `json:"bed_clear"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || !req.Clear {
			http.Error(w, "bed clearance required", 400)
			return
		}
		if err := database.Arm(req.ID); err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("GET /api/jobs/events", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.URL.Query().Get("job_id"), 10, 64)
		if err != nil || id <= 0 {
			http.Error(w, "job_id required", 400)
			return
		}
		events, err := database.Events(id)
		if err != nil {
			http.Error(w, "history unavailable", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(events)
	})
	mux.HandleFunc("GET /api/jobs/recovery", func(w http.ResponseWriter, r *http.Request) {
		jobs, err := database.RecoveryJobs()
		if err != nil {
			http.Error(w, "queue unavailable", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(jobs)
	})
	mux.HandleFunc("POST /api/jobs/requeue", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID      int64 `json:"job_id"`
			Confirm bool  `json:"confirmed_not_printing"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || !req.Confirm || req.ID <= 0 {
			http.Error(w, "operator confirmation required", 400)
			return
		}
		job, err := database.GetJobByID(req.ID)
		if err != nil || !filepath.IsLocal(job.Filename) || filepath.Base(job.Filename) != job.Filename {
			http.Error(w, "job unavailable", 409)
			return
		}
		if f, err := os.Lstat(filepath.Join("uploads", job.Filename)); err != nil || !f.Mode().IsRegular() || f.Size() == 0 {
			http.Error(w, "missing or invalid file, upload it again", 409)
			return
		}
		if err = database.Requeue(req.ID); err != nil {
			http.Error(w, "only failed pre-start jobs can be requeued", 409)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"job_id": req.ID, "status": "PENDING", "manual_only": true})
	})
	// Explicit operator reconciliation after checking the physical printer.
	mux.HandleFunc("POST /api/jobs/resolve", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID      int64 `json:"job_id"`
			Confirm bool  `json:"confirmed_not_printing"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || !req.Confirm {
			http.Error(w, "operator confirmation required", 400)
			return
		}
		if err := database.Resolve(req.ID); err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		w.WriteHeader(204)
	})
	// --- 3. CLUSTERS & PRINTERS ---

	// Get all clusters
	mux.HandleFunc("/api/clusters", func(w http.ResponseWriter, r *http.Request) {
		clusters, err := database.GetClustersWithPrinters()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(clusters)
	})

	mux.HandleFunc("/api/clusters/create", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name  string `json:"name"`
			Model string `json:"target_model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "Bad JSON", http.StatusBadRequest)
			return
		}
		if err := database.CreateCluster(req.Name, req.Model); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]bool{"success": true})
	})

	mux.HandleFunc("/api/clusters/delete", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		if err != nil {
			http.Error(w, "Invalid ID", http.StatusBadRequest)
			return
		}
		if err := database.DeleteCluster(id); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]bool{"success": true})
	})

	mux.HandleFunc("/api/clusters/toggle", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		if err != nil {
			http.Error(w, "Invalid ID", http.StatusBadRequest)
			return
		}
		enabled, err := strconv.ParseBool(r.URL.Query().Get("enabled"))
		if err != nil {
			http.Error(w, "Invalid enabled value", http.StatusBadRequest)
			return
		}
		if err := database.ToggleCluster(id, enabled); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]bool{"success": true})
	})

	mux.HandleFunc("/api/printers/add", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ClusterID   int64  `json:"cluster_id"`
			Name        string `json:"name"`
			IP          string `json:"ip_address"`
			PrinterType string `json:"printer_type"`
			Serial      string `json:"serial"`
			AccessCode  string `json:"access_code"`
			Username    string `json:"username"`
			Password    string `json:"password"`
			AccessToken string `json:"access_token"`
			Extra       string `json:"extra"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "Bad JSON", http.StatusBadRequest)
			return
		}
		if err := database.AddPrinter(req.ClusterID, req.Name, req.IP, req.PrinterType, req.Serial, req.AccessCode, req.Username, req.Password, req.AccessToken, "", req.Extra); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		log.Printf("[API] Added printer: %s (%s) at %s", req.Name, req.Serial, req.IP)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]bool{"success": true})
	})

	mux.HandleFunc("/api/printers/control", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		if err != nil {
			http.Error(w, "Invalid ID", http.StatusBadRequest)
			return
		}
		action := r.URL.Query().Get("action")

		clusters, err := database.GetClustersWithPrinters()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		for _, c := range clusters {
			for _, p := range c.Printers {
				if p.ID == id {
					if (action == "g28" || action == "home") && !database.Available(p.ID) {
						hub.Send(api.NexusPacket{
							EventType: "SYSTEM_LOG",
							Log: &api.LogPayload{
								Module:    "WEB",
								Level:     "ERROR",
								Message:   fmt.Sprintf("Hardware safety lock: Cannot home while printing (status: %s)", p.Status),
								Timestamp: time.Now(),
							},
						})
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusForbidden)
						json.NewEncoder(w).Encode(map[string]string{
							"error":  "Cannot send G-code while printer is printing or paused",
							"status": p.Status,
						})
						return
					}

					if p.PrinterType == "BAMBULAB" {
						go sendBambuCommand(p, action, hub)
					} else {
						go func(printerIP string) {
							if err := moonraker.SendCommand(printerIP, action); err != nil {
								hub.Send(api.NexusPacket{
									EventType: "SYSTEM_LOG",
									Log: &api.LogPayload{
										Module:    "WEB",
										Level:     "ERROR",
										Message:   fmt.Sprintf("Failed to send command '%s' to printer: %v", action, err),
										Timestamp: time.Now(),
									},
								})
							}
						}(p.IPAddress)
					}
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]bool{"success": true})
	})

	// --- 4. SETUP WIZARD ---
	mux.HandleFunc("/api/setup/analyze-gcode", func(w http.ResponseWriter, r *http.Request) {
		file, handler, err := r.FormFile("file")
		if err != nil {
			http.Error(w, "No file provided", http.StatusBadRequest)
			return
		}
		defer file.Close()

		ext := strings.ToLower(filepath.Ext(handler.Filename))
		if ext != ".gcode" && ext != ".g" && ext != ".3mf" && !strings.HasSuffix(strings.ToLower(handler.Filename), ".gcode.3mf") {
			http.Error(w, "Invalid file type. Supported: .gcode, .3mf", http.StatusBadRequest)
			return
		}

		dst, err := os.CreateTemp("uploads", "analysis-*"+ext)
		tempPath := ""
		if err == nil {
			tempPath = dst.Name()
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		if _, err := io.Copy(dst, file); err != nil {
			dst.Close()
			os.Remove(tempPath)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		dst.Close()

		analysis, err := parser.AnalyzeFile(tempPath, "uploads")
		os.Remove(tempPath)

		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{
			"detected_model": analysis.PrinterModel,
			"filament_type":  analysis.FilamentType,
		})
	})

	mux.HandleFunc("/api/setup/unassigned", func(w http.ResponseWriter, r *http.Request) {
		models, err := database.GetUnassignedModels()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(models)
	})

	// --- 6. BAMBU LAB API (LAN mode only with bambusdk-go) ---

	// Bambu Bind Printer (UPDATED FOR PURE LAN MODE)
	mux.HandleFunc("/api/bambu/bind", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}

		var req struct {
			Serial     string `json:"serial"`
			Name       string `json:"name"`
			Model      string `json:"model"`
			ClusterID  int64  `json:"cluster_id"`
			IPAddress  string `json:"ip_address"`
			AccessCode string `json:"access_code"` // Added AccessCode directly to request payload
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "Bad JSON", http.StatusBadRequest)
			return
		}

		// Add printer to database
		extra := map[string]string{
			"serial":      req.Serial,
			"region":      "LAN",          // Hardcoded to LAN mode
			"access_code": req.AccessCode, // Pulling from payload
			"local_ip":    req.IPAddress,
			"mode":        "LAN", // Hardcoded to LAN mode
		}
		extraJSON, _ := json.Marshal(extra)

		err := database.AddPrinter(
			req.ClusterID,
			req.Name,
			req.IPAddress,
			"BAMBULAB",
			req.Serial,
			req.AccessCode,
			"bblp", // Default LAN user for Bambu
			"",     // Removed cloud password dependencies
			"",     // Removed cloud token dependencies
			"",
			string(extraJSON),
		)
		if err != nil {
			http.Error(w, "Failed to add printer: "+err.Error(), http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true,
			"message": fmt.Sprintf("Printer '%s' (%s) bound successfully in LAN mode", req.Name, req.Serial),
		})
	})

	// --- 5. START SERVER ---
	mux.Handle("GET /uploads/thumbnails/", http.StripPrefix("/uploads/thumbnails/", http.FileServer(http.Dir("uploads/thumbnails"))))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/debug" || r.URL.Path == "/debug.html" {
			http.ServeFile(w, r, "debug.html")
			return
		}
		http.NotFound(w, r)
	})
	return mux
}

func handleSlicerUpload(database *db.Database, hub *api.Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		log.Printf("[SLICER GRABBER] Received upload from slicer")

		uploadDir := "./uploads"

		thumbnailDir := filepath.Join(uploadDir, "thumbnails")
		if err := os.MkdirAll(uploadDir, 0755); err != nil {
			http.Error(w, "Failed to create upload directory", http.StatusInternalServerError)
			return
		}
		if err := os.MkdirAll(thumbnailDir, 0755); err != nil {
			http.Error(w, "Failed to create thumbnail directory", http.StatusInternalServerError)
			return
		}

		if err := r.ParseMultipartForm(100 << 20); err != nil {
			http.Error(w, "File too large (max 100MB)", http.StatusBadRequest)
			return
		}

		file, handler, err := r.FormFile("file")
		if err != nil {
			http.Error(w, "No file provided", http.StatusBadRequest)
			return
		}
		defer file.Close()

		ext := strings.ToLower(filepath.Ext(handler.Filename))
		// Only accept slicer-processed files containing printer commands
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

		stored, analysis, err := slicer.Store(database, handler.Filename, file)
		if err != nil {
			http.Error(w, "Upload rejected", 400)
			return
		}
		hub.Send(api.NexusPacket{
			EventType: "SYSTEM_LOG",
			Log: &api.LogPayload{
				Module:    "SLICER",
				Level:     "INFO",
				Message:   fmt.Sprintf("Slicer uploaded: %s (time: %ds, filament: %.1fg)", handler.Filename, analysis.EstimatedTimeS, analysis.FilamentWeight),
				Timestamp: time.Now(),
			},
		})

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"done": true,
			"files": map[string]interface{}{
				"local": map[string]interface{}{
					"name":      handler.Filename,
					"path":      stored,
					"display":   handler.Filename,
					"origin":    "local",
					"type":      ext,
					"size":      handler.Size,
					"date":      time.Now().Unix(),
					"thumbnail": analysis.ThumbnailURL,
					"printTime": analysis.EstimatedTimeS,
					"filament":  analysis.FilamentWeight,
				},
			},
		})
	}
}

func sendBambuCommand(p db.Printer, action string, hub *api.Hub) {
	config := types.PrinterConfig{
		PrinterID: p.ID,
		Address:   p.IPAddress,
		Extra: map[string]string{
			"local_ip":    p.IPAddress,
			"access_code": p.AccessCode,
			"serial":      p.Serial,
		},
	}
	provider := bambu.NewBambuProvider(config)

	ctx := context.Background()
	if err := provider.Connect(ctx); err != nil {
		hub.Send(api.NexusPacket{
			EventType: "SYSTEM_LOG",
			Log: &api.LogPayload{
				Module:    "WEB",
				Level:     "ERROR",
				Message:   fmt.Sprintf("Failed to connect to Bambu %s: %v", p.Name, err),
				Timestamp: time.Now(),
			},
		})
		return
	}
	defer provider.Disconnect()

	var cmd types.PrinterCommand
	switch action {
	case "pause":
		cmd.Type = "pause"
	case "resume":
		cmd.Type = "resume"
	case "stop":
		cmd.Type = "stop"
	case "g28", "home":
		cmd.Type = "g28"
	case "light_on":
		cmd.Type = "light_on"
	case "light_off":
		cmd.Type = "light_off"
	default:
		hub.Send(api.NexusPacket{
			EventType: "SYSTEM_LOG",
			Log: &api.LogPayload{
				Module:    "WEB",
				Level:     "WARN",
				Message:   fmt.Sprintf("Unknown command '%s' for Bambu %s", action, p.Name),
				Timestamp: time.Now(),
			},
		})
		return
	}

	if err := provider.SendCommand(ctx, cmd); err != nil {
		hub.Send(api.NexusPacket{
			EventType: "SYSTEM_LOG",
			Log: &api.LogPayload{
				Module:    "WEB",
				Level:     "ERROR",
				Message:   fmt.Sprintf("Failed to send command '%s' to Bambu %s: %v", action, p.Name, err),
				Timestamp: time.Now(),
			},
		})
		return
	}

	log.Printf("[WEB] Command sent successfully to Bambu %s: %s", p.Name, action)
	hub.Send(api.NexusPacket{
		EventType: "SYSTEM_LOG",
		Log: &api.LogPayload{
			Module:    "WEB",
			Level:     "INFO",
			Message:   fmt.Sprintf("Sent command '%s' to Bambu %s", action, p.Name),
			Timestamp: time.Now(),
		},
	})
}
