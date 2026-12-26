package printer

import (
	"context"

	"log"
	"nexus-hub-core/api"
	"nexus-hub-core/db"
	"nexus-hub-core/printer/bambu"
	"nexus-hub-core/printer/moonraker"
	"nexus-hub-core/printer/types"
	"strings"
	"sync"
	"time"
)

// Poller manages periodic status checks for all printers
type Poller struct {
	workers        sync.WaitGroup
	database       *db.Database
	hub            *api.Hub
	interval       time.Duration
	mu             sync.Mutex
	polling        map[int64]bool
	bambuProviders map[int64]*bambu.BambuProvider
}

// NewPoller creates a new printer status poller
func NewPoller(database *db.Database, hub *api.Hub) *Poller {
	return &Poller{
		database:       database,
		hub:            hub,
		interval:       5 * time.Second,
		polling:        make(map[int64]bool),
		bambuProviders: make(map[int64]*bambu.BambuProvider),
	}
}

// Start begins the polling loop
func (p *Poller) Start(ctx context.Context) {
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	defer p.workers.Wait()

	for {
		select {
		case <-ctx.Done():
			log.Println("Printer poller shutting down...")
			return
		case <-ticker.C:
			if err := p.database.Expire(time.Now()); err != nil {
				log.Printf("expire stale state: %v", err)
			}
			p.pollAllPrinters(ctx)
		}
	}
}

func (p *Poller) pollAllPrinters(ctx context.Context) {
	clusters, err := p.database.GetClustersWithPrinters()
	if err != nil {
		log.Printf("Failed to get clusters for polling: %v", err)
		return
	}

	for _, cluster := range clusters {
		if !cluster.IsEnabled {
			continue
		}

		for _, printer := range cluster.Printers {
			p.mu.Lock()
			if !p.polling[printer.ID] {
				p.polling[printer.ID] = true
				p.workers.Go(func() {
					defer func() { p.mu.Lock(); delete(p.polling, printer.ID); p.mu.Unlock() }()
					p.pollPrinter(ctx, printer)
				})
			}
			p.mu.Unlock()
		}
	}
}

func (p *Poller) pollPrinter(ctx context.Context, printer db.Printer) {
	switch printer.PrinterType {
	case "BAMBULAB":
		p.pollBambuPrinter(ctx, printer)
	case "MOONRAKER":
		p.pollMoonrakerPrinter(ctx, printer)
	}
}

func (p *Poller) pollMoonrakerPrinter(ctx context.Context, printer db.Printer) {
	status, err := moonraker.GetStatusContext(ctx, printer.IPAddress)
	if err != nil {
		p.observe(printer.ID, "OFFLINE", "")
		log.Printf("[MOONRAKER POLLER] Failed to get status for %s: %v", printer.Name, err)
		return
	}

	state := strings.ToUpper(status.State)
	p.observe(printer.ID, state, status.Filename)
	p.hub.Send(api.NexusPacket{
		EventType: "PRINTER_STATUS",
		Payload: map[string]interface{}{
			"printer_id":    printer.ID,
			"printer_name":  printer.Name,
			"printer_type":  "MOONRAKER",
			"status":        state,
			"filename":      status.Filename,
			"progress":      status.Progress,
			"time_left":     status.TimeLeft,
			"nozzle_temper": status.TempNozzle,
			"bed_temper":    status.TempBed,
		},
	})
}

func (p *Poller) BambuSession(id int64) types.BambuSession {
	p.mu.Lock()
	defer p.mu.Unlock()
	if provider := p.bambuProviders[id]; provider != nil {
		return provider
	}
	return nil
}

// The per-printer polling worker owns the only MQTT session for its lifetime.
func (p *Poller) pollBambuPrinter(ctx context.Context, pr db.Printer) {
	if !p.database.UniqueDevice(pr.ID) {
		return
	}
	config := types.PrinterConfig{
		PrinterID: pr.ID,
		Address:   pr.IPAddress,
		Extra: map[string]string{
			"local_ip":    pr.IPAddress,
			"access_code": pr.AccessCode,
			"serial":      pr.Serial,
		},
	}
	prov := bambu.NewBambuProvider(config)

	// Use a separate context with timeout for connection
	connCtx, cancel := context.WithTimeout(ctx, 10*time.Second)

	err := prov.Connect(connCtx)
	cancel()
	if err != nil {
		prov.Disconnect()
		log.Printf("[BAMBU] Failed to connect to %s: %v", pr.Name, err)
		return
	}

	p.mu.Lock()
	p.bambuProviders[pr.ID] = prov
	p.mu.Unlock()

	// Start status listener
	sdkPrinter := prov.GetPrinter()
	updateChan := sdkPrinter.GetUpdateChannel()

	defer prov.Disconnect()
	watch := time.NewTicker(p.interval)
	defer watch.Stop()
	defer func() {
		p.mu.Lock()
		delete(p.bambuProviders, pr.ID)
		p.mu.Unlock()
		// A closed update channel can precede the watchdog. Never carry
		// clearance or tray selection into the replacement session.
		p.observe(pr.ID, "OFFLINE", "")
		p.hub.Send(api.NexusPacket{EventType: "PRINTER_STATUS", Payload: map[string]any{
			"printer_id": pr.ID, "printer_name": pr.Name, "printer_type": "BAMBULAB",
			"status": "OFFLINE", "ams_data": nil,
		}})
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-watch.C:
			// A retired session cannot report another event. Allow the next poll
			// to reconnect, and retire subscriptions for removed devices.
			if !prov.IsConnected() || !p.database.UniqueDevice(pr.ID) {
				return
			}
			continue
		case _, ok := <-updateChan:
			if !ok {
				return
			}
		}
		s, err := prov.GetStatus(ctx)
		if err != nil {
			continue
		}

		p.observe(pr.ID, s.State, s.Filename)
		p.hub.Send(api.NexusPacket{
			EventType: "PRINTER_STATUS",
			Payload: map[string]interface{}{
				"printer_id":    pr.ID,
				"printer_name":  pr.Name,
				"printer_type":  "BAMBULAB",
				"status":        s.State,
				"filename":      s.Filename,
				"progress":      s.Progress,
				"time_left":     s.TimeLeft,
				"nozzle_temper": s.Temperatures["nozzle"],
				"bed_temper":    s.Temperatures["bed"],
				"ams_data":      s.VendorData["ams"],
			},
		})
	}
}

func (p *Poller) observe(id int64, state, file string) {
	if err := p.database.Observe(id, state, file); err != nil {
		log.Printf("printer %d: %v", id, err)
	}
}
