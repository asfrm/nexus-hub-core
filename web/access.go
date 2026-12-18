package web

import (
	"context"
	"crypto/subtle"
	"log"
	"net"
	"net/http"
	"nexus-hub-core/api"
	"nexus-hub-core/db"
	"nexus-hub-core/dispatcher"
	"time"
)

func protect(next http.Handler, key string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host && origin != "https://"+r.Host {
			http.Error(w, "origin denied", http.StatusForbidden)
			return
		}
		token := r.Header.Get("X-Api-Key")
		if user, pass, ok := r.BasicAuth(); ok && user == "nexus" {
			token = pass
		}
		if len(key) < 16 || subtle.ConstantTimeCompare([]byte(token), []byte(key)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="Nexus"`)
			http.Error(w, "login required", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/server/files/upload", "/api/files/local", "/api/setup/analyze-gcode", "/api/jobs/assign", "/api/clusters/create", "/api/clusters/delete", "/api/clusters/toggle", "/api/printers/add", "/api/printers/control", "/api/bambu/bind":
			if r.Method != "POST" {
				http.Error(w, "POST required", http.StatusMethodNotAllowed)
				return
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, 100<<20)
		next.ServeHTTP(w, r)
	})
}

func Serve(ctx context.Context, listener net.Listener, d *db.Database, h *api.Hub, manager *dispatcher.Manager, key string) error {
	srv := &http.Server{Handler: protect(routes(d, h, manager), key), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, ReadTimeout: 5 * time.Minute}
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		deadline, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(deadline); err != nil {
			log.Printf("shutdown: %v", err)
			srv.Close()
		}
	}()
	log.Printf("Nexus Core API listening on %s", listener.Addr())
	if err := srv.Serve(listener); err != http.ErrServerClosed {
		return err
	}
	<-done
	return nil
}
