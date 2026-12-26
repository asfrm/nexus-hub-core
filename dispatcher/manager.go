package dispatcher

import (
	"context"
	"errors"
	"fmt"
	"log"
	"nexus-hub-core/api"
	"nexus-hub-core/db"
	"nexus-hub-core/printer/bambu"
	"nexus-hub-core/printer/moonraker"
	"nexus-hub-core/printer/types"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

var bambuSlot = make(chan struct{}, 1)

func ValidateTarget(kind, filename string, ams bool, mapping []int) error {
	if kind != "MOONRAKER" && kind != "BAMBULAB" {
		return fmt.Errorf("unsupported printer")
	}
	if kind == "BAMBULAB" {
		if err := bambu.ValidateJob(filename, ams, mapping); err != nil {
			return err
		}
	}
	return nil
}

// Manager shares admission and delivery ownership across HTTP and scheduling.
type Manager struct {
	sessions  Sessions
	life      context.Context
	transfers context.Context
	cancel    context.CancelFunc
	db        *db.Database
	hub       *api.Hub
	mu        sync.Mutex
	stopping  bool
	workers   sync.WaitGroup
}

func New(life context.Context, d *db.Database, h *api.Hub) *Manager {
	transfers, cancel := context.WithCancel(context.Background())
	return &Manager{life: life, transfers: transfers, cancel: cancel, db: d, hub: h}
}

// Drain closes admission first. After grace, interrupt network waits, then
// join the workers that commit outcomes before the caller closes SQLite.
func (m *Manager) Drain(grace time.Duration) {
	m.mu.Lock()
	m.stopping = true
	m.mu.Unlock()
	timer := time.AfterFunc(grace, m.cancel)
	m.workers.Wait()
	timer.Stop()
	m.cancel()
}

// UseSessions attaches the poller before the scheduler and HTTP server start.
func (m *Manager) UseSessions(s Sessions) { m.sessions = s }
func (m *Manager) Dispatch(id, cluster, printer int64, auto, ams bool, mapping []int) error {
	return m.dispatch(id, cluster, printer, auto, &ams, mapping)
}
func (m *Manager) Assign(id, cluster, printer int64, ams *bool, mapping []int) error {
	return m.dispatch(id, cluster, printer, false, ams, mapping)
}
func (m *Manager) dispatch(id, cluster, printer int64, auto bool, choice *bool, mapping []int) error {
	ams := choice != nil && *choice
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping || m.life.Err() != nil {
		return db.ErrConflict
	}
	d := m.db
	job, e := d.GetJobByID(id)
	if e != nil {
		return e
	}
	if !filepath.IsLocal(job.Filename) || filepath.Base(job.Filename) != job.Filename {
		return fmt.Errorf("invalid job path")
	}
	cs, e := d.GetClustersWithPrinters()
	if e != nil {
		return e
	}
	for _, c := range cs {
		if c.ID != cluster {
			continue
		}
		for _, p := range c.Printers {
			if p.ID != printer {
				continue
			}
			if p.PrinterType == "MOONRAKER" {
				if err := moonraker.ValidateAddress(p.IPAddress); err != nil {
					return err
				}
			}
			if p.PrinterType == "BAMBULAB" {
				if choice == nil {
					return fmt.Errorf("choose AMS or external spool")
				}
				if !ams && len(mapping) != 0 {
					return fmt.Errorf("unexpected tray for external spool")
				}
				if ams && len(mapping) != 1 {
					return fmt.Errorf("select one occupied tray")
				}
			}
			if err := ValidateTarget(p.PrinterType, job.Filename, ams, mapping); err != nil {
				return err
			}
			if m.life.Err() != nil {
				return db.ErrConflict
			}
			var provider types.BambuSession
			if p.PrinterType == "BAMBULAB" {
				provider = m.session(p.ID)
				if provider == nil || !provider.IsConnected() {
					return db.ErrConflict
				}
				if err := provider.CheckWrite(); err != nil {
					return err
				}
				if ams && !provider.TrayAvailable(mapping[0]) {
					return fmt.Errorf("selected tray unavailable or stale")
				}
				// Acquire before reservation so an upload never waits on stale clearance.
				select {
				case bambuSlot <- struct{}{}:
				default:
					return db.ErrConflict
				}
			}
			if e = d.Reserve(id, cluster, printer, auto); e != nil {
				if p.PrinterType == "BAMBULAB" {
					<-bambuSlot
				}
				return e
			}
			mapping = slices.Clone(mapping)
			m.workers.Go(func() { m.deliver(m.transfers, d, m.hub, job, p, provider, ams, mapping) })
			return nil
		}
	}
	return db.ErrConflict
}

func (m *Manager) deliver(ctx context.Context, d *db.Database, h *api.Hub, j db.PrintJob, p db.Printer, provider types.BambuSession, ams bool, mapping []int) {
	releaseSlot := p.PrinterType == "BAMBULAB"
	defer func() {
		if releaseSlot {
			<-bambuSlot
		}
	}()
	if err := d.Transition(j.ID, "RESERVED", "UPLOADING"); err != nil {
		log.Printf("reserve %d: %v", j.ID, err)
		return
	}
	path := filepath.Join("uploads", j.Filename)
	next := "FAILED"
	_, err := os.Stat(path)
	if err == nil {
		if p.PrinterType == "MOONRAKER" {
			next = "UNCERTAIN"
			err = moonraker.UploadAndPrintContext(ctx, p.IPAddress, path)
		} else {
			// SDK calls can outlive cancellation. Only this worker owns DB writes.
			// Keep the slot until the SDK returns, even if shutdown wins.
			releaseSlot = false
			ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			result := make(chan error, 1)
			go func() {
				defer func() { <-bambuSlot }()
				result <- m.submitBambu(ctx, p, j, path, provider, ams, mapping)
			}()
			next = "UNCERTAIN"
			select {
			case err = <-result:
				if errors.Is(err, types.ErrWritePrecondition) {
					next = "FAILED"
				}
			case <-ctx.Done():
				err = ctx.Err()
			}
		}
	}
	level := "INFO"
	if err == nil {
		next = "STARTING"
	} else {
		level = "ERROR"
		log.Printf("dispatch job %d: %v", j.ID, err)
	}
	confirmed, e := d.FinishUpload(j.ID, next)
	if e != nil {
		log.Printf("job %d transition: %v", j.ID, e)
		return
	}
	if confirmed == "PRINTING" || confirmed == "COMPLETED" {
		level = "INFO"
	}
	h.Send(api.NexusPacket{EventType: "SYSTEM_LOG", Log: &api.LogPayload{Module: "DISPATCH", Level: level, Message: fmt.Sprintf("Job %d on printer %d: %s", j.ID, p.ID, confirmed), Timestamp: time.Now()}})
}

func (m *Manager) submitBambu(ctx context.Context, p db.Printer, j db.PrintJob, path string, provider types.BambuSession, ams bool, mapping []int) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%w: %w", types.ErrWritePrecondition, err)
	}
	check := func() error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("%w: %w", types.ErrWritePrecondition, err)
		}
		if provider == nil || provider != m.session(p.ID) || !provider.IsConnected() {
			return fmt.Errorf("%w: Bambu session changed or disconnected", types.ErrWritePrecondition)
		}
		if ams && !provider.TrayAvailable(mapping[0]) {
			return fmt.Errorf("%w: selected tray unavailable or stale", types.ErrWritePrecondition)
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	return provider.UploadAndPrint(ctx, types.PrintJob{Filename: j.Filename, FileData: data,
		Metadata: map[string]interface{}{"use_ams": ams, "ams_mapping": mapping}, BeforeStart: check})
}
