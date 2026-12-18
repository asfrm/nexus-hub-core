package dispatcher

import (
	"bytes"
	"context"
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
	"time"
)

func Dispatch(d *db.Database, h *api.Hub, id, cluster, printer int64, auto, ams bool, mapping []int) error {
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
			if p.PrinterType != "MOONRAKER" && p.PrinterType != "BAMBULAB" {
				return fmt.Errorf("unsupported printer")
			}
			if p.PrinterType == "BAMBULAB" {
				if err := bambu.ValidateJob(job.Filename, ams, mapping); err != nil {
					return err
				}
			}
			if e = d.Reserve(id, cluster, printer, auto); e != nil {
				return e
			}
			go deliver(d, h, job, p, ams, mapping)
			return nil
		}
	}
	return db.ErrConflict
}

func deliver(d *db.Database, h *api.Hub, j db.PrintJob, p db.Printer, ams bool, mapping []int) {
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
			err = uploadToMoonraker(p.IPAddress, path)
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			provider := bambu.NewBambuProvider(types.PrinterConfig{PrinterID: p.ID, Address: p.IPAddress, Extra: map[string]string{"local_ip": p.IPAddress, "access_code": p.AccessCode, "serial": p.Serial}})
			var data []byte
			if data, err = os.ReadFile(path); err == nil {
				if err = provider.Connect(ctx); err == nil {
					defer provider.Disconnect()
					next = "UNCERTAIN"
					err = provider.UploadAndPrint(ctx, types.PrintJob{Filename: j.Filename, FileData: data, Metadata: map[string]interface{}{"use_ams": ams, "ams_mapping": mapping}})
				}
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

func uploadToMoonraker(printerIP, filePath string) error {
	file, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer file.Close()

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	part, err := writer.CreateFormFile("file", filepath.Base(filePath))
	if err != nil {
		return err
	}
	if _, err = io.Copy(part, file); err != nil {
		return err
	}

	if err = writer.WriteField("print", "true"); err != nil {
		return err
	}
	if err = writer.Close(); err != nil {
		return err
	}

	url := fmt.Sprintf("http://%s/server/files/upload", printerIP)
	req, err := http.NewRequest("POST", url, body)
	if err != nil {
		return err
	}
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
