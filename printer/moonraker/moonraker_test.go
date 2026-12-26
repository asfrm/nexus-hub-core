package moonraker

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDestinationPolicy(t *testing.T) {
	for _, address := range []string{"localhost:7125", "127.0.0.1", "printer.local:7125", "192.168.10.1", "[fd00::1]:7125", "[::1]"} {
		if err := ValidateAddress(address); err != nil {
			t.Errorf("%s: %v", address, err)
		}
	}
	for _, address := range []string{"", "http://printer", "user@printer", "printer/path", "printer?x", "printer#x", "printer:0", "[printer]:7125", "fd00::1:7125", "printer:65536", "192.0.2.1", "0.0.0.0", "[::]", "[fe80::1]", "[::ffff:192.0.2.1]", "printer:"} {
		if ValidateAddress(address) == nil {
			t.Errorf("accepted %q", address)
		}
	}
	for _, addr := range []string{"192.0.2.1:80", "[2001:db8::1]:7125", "169.254.1.1:80", "not-a-peer"} {
		if checkPeer(t.Context(), "tcp", addr, nil) == nil {
			t.Errorf("accepted peer %q", addr)
		}
	}
}

func TestNoRedirects(t *testing.T) {
	var followed atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { followed.Add(1) }))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, http.StatusFound) }))
	defer origin.Close()
	host := strings.TrimPrefix(origin.URL, "http://")
	path := filepath.Join(t.TempDir(), "one.gcode")
	if err := os.WriteFile(path, []byte("G1 X1"), 0600); err != nil {
		t.Fatal(err)
	}
	_, statusErr := GetStatus(host)
	_, infoErr := GetPrinterInfo(host)
	_, filesErr := GetGCodeFiles(host)
	for _, err := range []error{statusErr, infoErr, filesErr, SendCommand(host, "pause"), UploadAndPrint(host, path)} {
		if err == nil {
			t.Fatal("redirect accepted")
		}
	}
	if followed.Load() != 0 {
		t.Fatal("redirect followed")
	}
}

func TestReadDeadline(t *testing.T) {
	waiting := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		close(waiting)
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := GetStatusContext(ctx, strings.TrimPrefix(server.URL, "http://")); result <- err }()
	select {
	case <-waiting:
		cancel()
	case <-ctx.Done():
		t.Fatal("server did not receive request")
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("delayed status read ignored cancellation")
	}
}

func TestReadEndpoints(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/server/info":
			w.Write([]byte(`{"result":{"hostname":"farm"}}`))
		case "/server/files/list":
			w.Write([]byte(`{"result":{"files":[{"path":"part.gcode"}]}}`))
		default:
			w.Write([]byte("{}"))
		}
	}))
	defer s.Close()
	host := strings.TrimPrefix(s.URL, "http://")
	if _, err := GetStatus(host); err == nil {
		t.Fatal("missing state accepted")
	}
	info, err := GetPrinterInfo(host)
	if err != nil || info.HostName != "farm" {
		t.Fatal(info, err)
	}
	files, err := GetGCodeFiles(host)
	if err != nil || len(files) != 1 || files[0]["path"] != "part.gcode" {
		t.Fatal(files, err)
	}
}

func TestUploadResponsePolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "one.gcode")
	if err := os.WriteFile(path, []byte("G1 X1"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		code, size int
		ok         bool
	}{{200, 0, true}, {201, maxResponse, true}, {201, maxResponse + 1, false}, {500, 0, false}} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ContentLength <= 0 || r.FormValue("print") != "true" {
				t.Error("wrong multipart request")
			}
			w.WriteHeader(test.code)
			if test.size > 0 {
				w.Write(make([]byte, test.size))
			}
		}))
		err := UploadAndPrint(strings.TrimPrefix(server.URL, "http://"), path)
		server.Close()
		if (err == nil) != test.ok {
			t.Errorf("status %d size %d: %v", test.code, test.size, err)
		}
	}
}
