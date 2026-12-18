package web

import (
	"context"
	"crypto/subtle"
	"log"
	"net/http"
	"nexus-hub-core/api"
	"nexus-hub-core/db"
	"os"
	"time"
)

func protect(next http.Handler, key string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host && origin != "https://"+r.Host {
			http.Error(w, "origin denied", 403)
			return
		}
		token := r.Header.Get("X-Api-Key")
		if user, pass, ok := r.BasicAuth(); ok && user == "nexus" {
			token = pass
		}
		if len(key) < 16 || subtle.ConstantTimeCompare([]byte(token), []byte(key)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="Nexus"`)
			http.Error(w, "login required", 401)
			return
		}
		switch r.URL.Path {
		case "/server/files/upload", "/api/files/local", "/api/setup/analyze-gcode", "/api/jobs/assign", "/api/clusters/create", "/api/clusters/delete", "/api/clusters/toggle", "/api/printers/add", "/api/printers/control", "/api/bambu/bind":
			if r.Method != "POST" {
				http.Error(w, "POST required", 405)
				return
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, 100<<20)
		next.ServeHTTP(w, r)
	})
}
func StartWebEngine(ctx context.Context, d *db.Database, h *api.Hub, key string) {
	addr := os.Getenv("NEXUS_LISTEN")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	srv := &http.Server{Addr: addr, Handler: protect(routes(d, h), key), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, ReadTimeout: 5 * time.Minute}
	go func() { <-ctx.Done(); srv.Close() }()
	log.Printf("Nexus listening on %s", addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
