// Package bambu provides Bambu Lab printer integration via bambusdk-go
package bambu

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"nexus-hub-core/printer/types"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/asfrm/bambusdk-go/ams"
	"github.com/asfrm/bambusdk-go/filament"
	"github.com/asfrm/bambusdk-go/printer"
	"github.com/asfrm/bambusdk-go/states"
)

// BambuProvider implements PrinterProvider for Bambu Lab printers using bambusdk-go
type BambuProvider struct {
	config        types.PrinterConfig
	printer       *printer.Printer
	mu            sync.Mutex
	caps          types.PrinterCapabilities
	lastStatus    *types.PrinterStatus
	singleSession bool
	connectedOnce bool
}

// NewBambuProvider creates a new Bambu Lab printer provider
func NewBambuProvider(config types.PrinterConfig) *BambuProvider {
	bp := &BambuProvider{
		config: config,
		caps: types.PrinterCapabilities{
			HasCamera:       true,
			HasLEDControl:   true,
			HasFanControl:   true,
			HasSpeedControl: true,
			HasLaser:        false,
			MaxExtruders:    1,
		},
	}

	// Extract connection details from Extra map
	ipAddress := config.Extra["local_ip"]
	if ipAddress == "" {
		ipAddress = config.Address
	}
	accessCode := config.Extra["access_code"]
	serial := config.Extra["serial"]

	bp.printer = printer.NewPrinter(ipAddress, accessCode, serial)
	if sdk, ok := any(bp.printer.MQTTClient).(interface{ SetAutoReconnect(bool) }); ok {
		sdk.SetAutoReconnect(false)
		bp.singleSession = true
	}

	return bp
}

// Connect establishes connection to the Bambu printer
func (b *BambuProvider) Connect(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.printer.MQTTClientConnected() {
		return nil
	}
	if b.connectedOnce {
		return fmt.Errorf("retired Bambu session")
	}

	log.Printf("[BAMBU] Connecting to %s (serial: %s)", b.config.Extra["local_ip"], b.config.Extra["serial"])

	if file := os.Getenv("NEXUS_BAMBU_CA_FILE"); file != "" {
		trusted, ok := any(b.printer).(interface{ SetDeviceTrust(*x509.CertPool, string) })
		if !ok {
			return fmt.Errorf("installed Bambu SDK does not support device trust")
		}
		pem, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("read Bambu CA: %w", err)
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(pem) {
			return fmt.Errorf("invalid Bambu CA bundle")
		}
		trusted.SetDeviceTrust(roots, b.config.Address)
	}
	if err := b.printer.ConnectWithContext(ctx); err != nil {
		return fmt.Errorf("failed to connect to Bambu printer: %w", err)
	}
	b.connectedOnce = true

	log.Printf("[BAMBU] Connected successfully")
	return nil
}

// Disconnect closes the connection
func (b *BambuProvider) Disconnect() error {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.printer.Disconnect()
	log.Printf("[BAMBU] Disconnected")
	return nil
}

// IsConnected returns connection status
func (b *BambuProvider) IsConnected() bool {
	return b.printer.MQTTClientConnected()
}

func (b *BambuProvider) CheckWrite() error {
	if !b.singleSession {
		return fmt.Errorf("%w: installed Bambu SDK cannot bind writes to a single connection", types.ErrWritePrecondition)
	}
	if !b.IsConnected() {
		return fmt.Errorf("%w: Bambu session disconnected", types.ErrWritePrecondition)
	}
	return nil
}

// GetStatus returns current printer status
func (b *BambuProvider) GetStatus(ctx context.Context) (*types.PrinterStatus, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	status := &types.PrinterStatus{
		PrinterID:    b.config.PrinterID,
		Temperatures: make(map[string]float32),
		Targets:      make(map[string]float32),
		Capabilities: b.caps,
		VendorData:   make(map[string]interface{}),
	}

	// Get G-code state
	gcodeState := b.printer.GetState()
	status.State = b.mapGcodeState(gcodeState)

	// Get print status (hardware state)
	printStatus := b.printer.GetCurrentState()
	status.VendorData["print_status"] = printStatus.String()
	status.VendorData["print_status_code"] = int(printStatus)

	// Progress and time
	status.Progress = float32(b.printer.GetPercentage())
	status.TimeLeft = int64(b.printer.GetTime())

	// Layers
	status.Layer = b.printer.CurrentLayerNum()
	status.TotalLayers = b.printer.TotalLayerNum()

	// File
	status.Filename = b.printer.GcodeFile()

	// Temperatures
	status.Temperatures["nozzle"] = float32(b.printer.GetNozzleTemperature())
	status.Temperatures["bed"] = float32(b.printer.GetBedTemperature())

	chamberTemp := b.printer.GetChamberTemperature()
	if chamberTemp > 0 {
		status.Temperatures["chamber"] = float32(chamberTemp)
	}

	// Fan speed (0-255 to percentage)
	fanGear := b.printer.GetFanGear()
	partFanSpeed := fanGear % 256
	status.FanSpeed = float32(partFanSpeed) / 255.0 * 100.0

	// Speed level
	status.SpeedLevel = b.printer.GetPrintSpeed()

	// Light state
	status.VendorData["light_state"] = b.printer.GetLightState()
	status.VendorData["wifi_signal"] = b.printer.WifiSignal()

	rawAms := b.freshAMS()
	// Index by physical slot, including sparse units such as 0 and 2.
	const maxSlots = 16
	// 2. Pre-fill the array with empty slots so the indexes never shift
	spools := make([]map[string]interface{}, maxSlots)
	for i := 0; i < maxSlots; i++ {
		spools[i] = map[string]interface{}{
			"color_hex": "#555555",
			"material":  "Empty",
			"empty":     true,
		}
	}

	// 3. Populate only the slots that actually have filament
	if rawAms != nil {
		for amsIdx, amsUnit := range rawAms.AMSHub {
			for trayIdx, tray := range amsUnit.FilamentTrays {

				// Calculate absolute slot ID (0-3 for AMS 1, 4-7 for AMS 2, etc.)
				slotID := (int(amsIdx) * 4) + int(trayIdx)

				if slotID >= 0 && slotID < maxSlots {
					color := tray.TrayColor
					if len(color) >= 6 {
						color = "#" + color[:6]
					} else {
						color = "#555555"
					}

					materialName := tray.TrayInfoIdx
					if tray.TrayInfoIdx != "" {
						if fil, err := filament.FilamentByIndex(tray.TrayInfoIdx); err == nil {
							materialName = fil.Name()
						}
					}

					// Insert the filament into its TRUE physical index
					spools[slotID] = map[string]interface{}{
						"color_hex": color,
						"material":  materialName,
						"empty":     tray.TrayInfoIdx == "",
					}
				}
			}
		}
	}

	// Wrap it in a "spools" object so the frontend JS condition passes
	status.VendorData["ams"] = map[string]interface{}{
		"spools": spools,
	}

	b.lastStatus = status
	return status, nil
}

// mapGcodeState maps SDK gcode state to our state strings
func (b *BambuProvider) mapGcodeState(state states.GcodeState) string {
	switch state {
	case states.GcodeStateRunning, states.GcodeStatePrepare:
		return "PRINTING"
	case states.GcodeStatePause:
		return "PAUSED"
	case states.GcodeStateFinish:
		return "COMPLETE"
	case states.GcodeStateFailed:
		return "ERROR"
	case states.GcodeStateIdle:
		return "IDLE"
	default:
		return "OFFLINE"
	}
}

// SendCommand sends a control command to the printer
func (b *BambuProvider) SendCommand(ctx context.Context, cmd types.PrinterCommand) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.printer.MQTTClientConnected() {
		return fmt.Errorf("%w: Bambu session disconnected", types.ErrWritePrecondition)
	}

	// Hardware safety check - don't send G-code while printing
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", types.ErrWritePrecondition, err)
	}
	if cmd.Type == "g28" || cmd.Type == "home" {
		if err := b.CheckWrite(); err != nil {
			return err
		}
	}
	if cmd.Type == "gcode" || cmd.Type == "g28" || cmd.Type == "home" {
		if b.printer.IsBusy() {
			return fmt.Errorf("%w: cannot send G-code while printer is busy (%s)",
				types.ErrWritePrecondition, b.printer.GetActivityDescription())
		}
	}

	switch cmd.Type {
	case "pause", "resume", "stop", "g28", "home", "light_on", "light_off":
		if sdk, ok := any(b.printer.MQTTClient).(interface {
			SendControlWithContext(context.Context, string) error
		}); ok {
			return sdk.SendControlWithContext(ctx, cmd.Type)
		}
	}

	var err error
	switch cmd.Type {
	case "pause":
		err = b.printer.PausePrint()
	case "resume":
		err = b.printer.ResumePrint()
	case "stop":
		err = b.printer.StopPrint()
	case "g28", "home":
		err = b.printer.HomePrinter()
	case "set_fan":
		speed := 0
		if s, ok := cmd.Params["speed"].(float64); ok {
			speed = int(s * 255 / 100)
		}
		_, err = b.printer.SetPartFanSpeed(speed)
	case "set_speed":
		level := 0
		if l, ok := cmd.Params["level"].(int); ok {
			level = l
		}
		err = b.printer.SetPrintSpeed(level)
	case "light_on":
		err = b.printer.TurnLightOn()
	case "light_off":
		err = b.printer.TurnLightOff()
	case "gcode":
		if gcode, ok := cmd.Params["gcode"].(string); ok {
			_, err = b.printer.Gcode(gcode, false)
		}
	default:
		return fmt.Errorf("unsupported command: %s", cmd.Type)
	}
	if err == nil && !b.singleSession {
		return fmt.Errorf("installed Bambu SDK cannot verify command submission")
	}

	return err
}

// UploadAndPrint lets telemetry and controls continue during the FTPS transfer.
func (b *BambuProvider) UploadAndPrint(ctx context.Context, job types.PrintJob) error {
	if err := b.CheckWrite(); err != nil {
		return err
	}
	device, ok := any(b.printer).(submitter)
	if !ok {
		return fmt.Errorf("%w: installed Bambu SDK lacks separate upload and start operations", types.ErrWritePrecondition)
	}
	check := job.BeforeStart
	job.BeforeStart = func() error {
		if err := b.CheckWrite(); err != nil {
			return err
		}
		if check != nil {
			return check()
		}
		useAMS, _ := job.Metadata["use_ams"].(bool)
		slots, _ := job.Metadata["ams_mapping"].([]int)
		for _, slot := range slots {
			if useAMS && !b.TrayAvailable(slot) {
				return fmt.Errorf("%w: selected tray unavailable or stale", types.ErrWritePrecondition)
			}
		}
		return nil
	}
	return submit(ctx, device, job)
}

type submitter interface {
	UploadFileWithContext(context.Context, io.Reader, string) (string, error)
	StartPrintWithBedTypeContext(context.Context, string, any, bool, []int, []int, bool, string) error
}

// The SDK submits a 3MF plate over FTP and MQTT, not raw G-code.
func ValidateJob(filename string, ams bool, slots []int) error {
	if !strings.HasSuffix(strings.ToLower(filename), ".3mf") {
		return fmt.Errorf("a sliced 3MF file is required for Bambu")
	}
	if ams && len(slots) == 0 {
		return fmt.Errorf("select an AMS tray")
	}
	_, err := mapSlots(slots)
	return err
}
func submit(ctx context.Context, device submitter, job types.PrintJob) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(job.FileData) == 0 {
		return fmt.Errorf("empty print file")
	}
	useAMS, _ := job.Metadata["use_ams"].(bool)
	slots, _ := job.Metadata["ams_mapping"].([]int)
	if err := ValidateJob(job.Filename, useAMS, slots); err != nil {
		return err
	}
	finalMapping, err := mapSlots(slots)
	if err != nil {
		return err
	}
	log.Printf("[BAMBU] Triggering print: %s | AMS: %v | Mapping: %v", job.Filename, useAMS, finalMapping)

	path, err := device.UploadFileWithContext(ctx, bytes.NewReader(job.FileData), job.Filename)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", types.ErrWritePrecondition, err)
	}
	if job.BeforeStart != nil {
		if err := job.BeforeStart(); err != nil {
			return err
		}
	}
	return device.StartPrintWithBedTypeContext(ctx, path, 1, useAMS, finalMapping, nil, false, "")
}

// GetFileInfo retrieves information about a file
func (b *BambuProvider) GetFileInfo(ctx context.Context, filepath string) (map[string]interface{}, error) {
	// Bambu printers store files internally, this is a stub
	return map[string]interface{}{
		"name": filepath,
		"type": "local",
	}, nil
}

// ListFiles returns available files on the printer
func (b *BambuProvider) ListFiles(ctx context.Context) ([]string, error) {
	// Return empty list - Bambu doesn't expose file listing easily
	return []string{}, nil
}

// GetCapabilities returns printer capabilities
func (b *BambuProvider) GetCapabilities() types.PrinterCapabilities {
	return b.caps
}

// GetPrinter returns the underlying SDK printer instance (for advanced usage)
func (b *BambuProvider) GetPrinter() *printer.Printer {
	return b.printer
}

// GetMQTTDump returns raw MQTT data dump (for debugging)
func (b *BambuProvider) GetMQTTDump() map[string]interface{} {
	dump := b.printer.MQTTDump()
	result := make(map[string]interface{})
	for k, v := range dump {
		result[k] = v
	}
	return result
}

// GetMQTTDumpJSON returns raw MQTT data dump as JSON string (for debugging)
func (b *BambuProvider) GetMQTTDumpJSON() (string, error) {
	dump := b.printer.MQTTDump()
	jsonBytes, err := json.MarshalIndent(dump, "", "  ")
	if err != nil {
		return "", err
	}
	return string(jsonBytes), nil
}

// Each virtual filament retains its own physical tray. Unspecified trays stay unused.
func mapSlots(slots []int) ([]int, error) {
	if len(slots) > 16 {
		return nil, fmt.Errorf("too many AMS slots")
	}
	out := make([]int, 16)
	for i := range out {
		out[i] = -1
	}
	for i, v := range slots {
		if v < -1 || v >= 16 {
			return nil, fmt.Errorf("invalid AMS slot")
		}
		out[i] = v
	}
	return out, nil
}

func (b *BambuProvider) TrayAvailable(slot int) bool {
	hub := b.freshAMS()
	if hub == nil || slot < 0 || slot >= 16 {
		return false
	}
	unit := hub.AMSHub[slot/4]
	if unit == nil {
		return false
	}
	tray := unit.FilamentTrays[slot%4]
	return tray != nil && tray.TrayInfoIdx != ""
}

func (b *BambuProvider) freshAMS() *ams.AMSHub {
	if reports, ok := any(b.printer.MQTTClient).(interface {
		AMSSnapshot() (*ams.AMSHub, time.Time)
	}); ok && b.IsConnected() {
		hub, at := reports.AMSSnapshot()
		if time.Since(at) <= 15*time.Second {
			return hub
		}
	}
	return nil
}
