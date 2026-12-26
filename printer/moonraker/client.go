package moonraker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

func UploadAndPrint(printerIP, filePath string) error {
	return UploadAndPrintContext(context.Background(), printerIP, filePath)
}

func UploadAndPrintContext(ctx context.Context, printerIP, filePath string) error {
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

	frame := body.Bytes()
	stream := io.MultiReader(bytes.NewReader(frame[:prefixLen]), io.LimitReader(file, info.Size()), bytes.NewReader(frame[prefixLen:]))
	req, err := request(ctx, http.MethodPost, printerIP, "/server/files/upload", stream)
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(frame)) + info.Size()
	req.Header.Set("Content-Type", writer.FormDataContentType())

	_, err = execute(req, 60*time.Second, true)
	return err
}

// SendCommand submits a supported printer control action.
func SendCommand(printerIP, action string) error {
	return SendCommandContext(context.Background(), printerIP, action)
}

var ErrRejected = errors.New("printer rejected command")

func SendCommandContext(ctx context.Context, printerIP, action string) error {
	var endpoint string
	switch action {
	case "pause":
		endpoint = "/printer/print/pause"
	case "resume":
		endpoint = "/printer/print/resume"
	case "stop":
		endpoint = "/printer/print/cancel"
	case "estop":
		endpoint = "/printer/emergency_stop"
	default:
		return fmt.Errorf("unknown action: %s", action)
	}

	req, err := request(ctx, http.MethodPost, printerIP, endpoint, nil)
	if err != nil {
		return err
	}
	_, err = execute(req, 30*time.Second, false)
	return err
}
