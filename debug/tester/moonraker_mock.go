package main

import (
	"fmt"
	"log"
	"net/http"
	"nexus-hub-core/internal/printersim"
	"time"
)

func StartMoonrakerMock(port int) {
	server := &http.Server{Addr: fmt.Sprintf("127.0.0.1:%d", port), Handler: &printersim.Moonraker{}, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := server.ListenAndServe(); err != nil {
			log.Printf("mock: %v", err)
		}
	}()
}
