package dispatcher

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"nexus-hub-core/api"
	"nexus-hub-core/db"
	"nexus-hub-core/printer/bambu"
	"nexus-hub-core/printer/types"
	"os"
	"path/filepath"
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

func (m *Manager) Dispatch(id, cluster, printer int64, auto, ams bool, mapping []int) error {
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
			if err := ValidateTarget(p.PrinterType, job.Filename, ams, mapping); err != nil {
				return err
			}
			if m.life.Err() != nil {
				return db.ErrConflict
			}
			if p.PrinterType == "BAMBULAB" {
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
			m.workers.Go(func() { deliver(m.transfers, d, m.hub, job, p, ams, mapping) })
			return nil
		}
	}
	return db.ErrConflict
}

func deliver(ctx context.Context, d *db.Database, h *api.Hub, j db.PrintJob, p db.Printer, ams bool, mapping []int) {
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
			err = uploadToMoonraker(ctx, p.IPAddress, path)
		} else {
			// SDK calls can outlive cancellation. Only this worker owns DB writes.
			// Keep the slot until the SDK returns, even if shutdown wins.
			releaseSlot = false
			ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			result := make(chan error, 1)
			go func() {
				defer func() { <-bambuSlot }()
				result <- submitBambu(ctx, p, j, path, ams, mapping)
			}()
			next = "UNCERTAIN"
			select {
			case err = <-result:
				var preflight *beforeSubmission
				if errors.As(err, &preflight) {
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

func uploadToMoonraker(ctx context.Context, printerIP, filePath string) error {
	file, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer file.Close()

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	_, err = writer.CreateFormFile("file", filepath.Base(filePath))
	if err != nil {
		return err
	}
	// Buffer only the multipart framing and stream the file with a known length.
	prefixLen := body.Len()
	info, err := file.Stat()
	if err != nil {
		return err
	}

	if err = writer.WriteField("print", "true"); err != nil {
		return err
	}
	if err = writer.Close(); err != nil {
		return err
	}

	url := fmt.Sprintf("http://%s/server/files/upload", printerIP)
	frame := body.Bytes()
	stream := io.MultiReader(bytes.NewReader(frame[:prefixLen]), io.LimitReader(file, info.Size()), bytes.NewReader(frame[prefixLen:]))
	req, err := http.NewRequestWithContext(ctx, "POST", url, stream)
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(frame)) + info.Size()
	req.Header.Set("Content-Type", writer.FormDataContentType())

	client := &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("request to Moonraker failed: %d - %s", resp.StatusCode, string(respBody))
	}
	return nil
}

type beforeSubmission struct{ error }

func submitBambu(ctx context.Context, p db.Printer, j db.PrintJob, path string, ams bool, mapping []int) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return &beforeSubmission{err}
	}
	if err = ctx.Err(); err != nil {
		return &beforeSubmission{err}
	}
	provider := bambu.NewBambuProvider(types.PrinterConfig{PrinterID: p.ID, Address: p.IPAddress, Extra: map[string]string{"local_ip": p.IPAddress, "access_code": p.AccessCode, "serial": p.Serial}})
	if err = provider.Connect(ctx); err != nil {
		return &beforeSubmission{err}
	}
	defer provider.Disconnect()
	if err = ctx.Err(); err != nil {
		return &beforeSubmission{err}
	}
	return provider.UploadAndPrint(ctx, types.PrintJob{Filename: j.Filename, FileData: data, Metadata: map[string]interface{}{"use_ams": ams, "ams_mapping": mapping}})
}
