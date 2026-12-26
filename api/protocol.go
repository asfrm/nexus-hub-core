package api

import (
	"context"
	"sync"
	"time"
)

// NexusPacket represents a message in the system
type NexusPacket struct {
	EventType string      `json:"event_type"`
	Payload   interface{} `json:"payload"`
	Log       *LogPayload `json:"log,omitempty"`
}

// LogPayload contains log message data
type LogPayload struct {
	Module    string    `json:"module"`
	Message   string    `json:"message"`
	Level     string    `json:"level"`
	Timestamp time.Time `json:"timestamp"`
}

// Hub manages pub-sub broadcasting to multiple subscribers
type Hub struct {
	closed       bool
	subscribers  map[<-chan NexusPacket]chan NexusPacket
	internalChan chan NexusPacket
	mu           sync.RWMutex
}

// NewHub creates a new Hub instance
func NewHub() *Hub {
	return &Hub{
		subscribers:  make(map[<-chan NexusPacket]chan NexusPacket),
		internalChan: make(chan NexusPacket, 100),
	}
}

// Run starts the hub's main loop
func (h *Hub) Run(ctx context.Context) {
	go func() {
		<-ctx.Done()
		h.Close()
	}()
}

// Subscribe creates a new subscriber channel
func (h *Hub) Subscribe() <-chan NexusPacket {
	ch := make(chan NexusPacket, 100)
	h.mu.Lock()
	if h.closed {
		close(ch)
	} else {
		h.subscribers[ch] = ch
	}
	h.mu.Unlock()
	return ch
}

// Publish sends a packet to all subscribers
func (h *Hub) Publish(packet NexusPacket) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	for _, ch := range h.subscribers {
		select {
		case ch <- packet:
		default:
			// Skip slow subscribers to avoid blocking
		}
	}
}

// GetInternalChan returns the internal channel for sending packets
func (h *Hub) GetInternalChan() <-chan NexusPacket {
	return h.internalChan
}

// Send publishes a packet to the internal channel and all subscribers
func (h *Hub) Send(packet NexusPacket) {
	h.mu.RLock()
	if h.closed {
		h.mu.RUnlock()
		return
	}
	select {
	case h.internalChan <- packet:
	default:
	}
	h.mu.RUnlock()
	h.Publish(packet)
}

// Close shuts down the hub and closes all subscriber channels
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.closed {
		return
	}
	h.closed = true
	for _, ch := range h.subscribers {
		close(ch)
		delete(h.subscribers, ch)
	}
	close(h.internalChan)
}

func (h *Hub) Unsubscribe(ch <-chan NexusPacket) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c, ok := h.subscribers[ch]; ok {
		delete(h.subscribers, ch)
		close(c)
	}
}

// CommandResult distinguishes transport submission from execution by the device.
type CommandResult struct {
	ID        int64  `json:"command_id"`
	PrinterID int64  `json:"printer_id"`
	Action    string `json:"action"`
	State     string `json:"state"`
}
