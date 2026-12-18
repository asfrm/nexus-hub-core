package web

import (
	"log"
	"net/http"
	"nexus-hub-core/api"
	"time"

	"github.com/gorilla/websocket"
)

var upgrader websocket.Upgrader

func HandleWS(hub *api.Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			log.Printf("WS Upgrade error: %v", err)
			return
		}
		defer conn.Close()

		// Subscribe to hub broadcasts
		subChan := hub.Subscribe()

		defer hub.Unsubscribe(subChan)
		conn.SetReadLimit(4096)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
			}
		}()
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				if conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
					return
				}
			case packet, ok := <-subChan:
				if !ok {
					return
				}
				conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if conn.WriteJSON(packet) != nil {
					return
				}
			}
		}
	}
}
