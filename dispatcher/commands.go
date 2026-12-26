package dispatcher

import (
	"context"
	"errors"
	"log"
	"time"

	"nexus-hub-core/api"
	"nexus-hub-core/db"

	"nexus-hub-core/printer/moonraker"
	"nexus-hub-core/printer/types"
)

// Sessions exposes only active poller-owned clients. Never reconnect for a write.
type Sessions interface {
	BambuSession(id int64) types.BambuSession
}

func (m *Manager) session(id int64) types.BambuSession {
	if m.sessions == nil {
		return nil
	}
	return m.sessions.BambuSession(id)
}

func (m *Manager) Control(id int64, action string) (api.CommandResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping || m.life.Err() != nil {
		return api.CommandResult{}, db.ErrConflict
	}
	provider := m.session(id)
	if provider != nil && (action == "home" || action == "g28") {
		if err := provider.CheckWrite(); err != nil {
			return api.CommandResult{}, err
		}
	}
	cmd, p, err := m.db.StartCommand(id, action)
	if err != nil {
		return api.CommandResult{}, err
	}
	m.workers.Go(func() { m.executeCommand(cmd, p, provider) })
	return cmd, nil
}

func (m *Manager) executeCommand(cmd api.CommandResult, p db.Printer, provider types.BambuSession) {
	ctx, cancel := context.WithTimeout(m.transfers, 30*time.Second)
	defer cancel()
	var err error
	cmd.State = "submitted"
	if ctx.Err() != nil {
		cmd.State = "rejected"
	} else if p.PrinterType == "MOONRAKER" {
		err = moonraker.SendCommandContext(ctx, p.IPAddress, cmd.Action)
	} else if provider != nil && provider == m.session(p.ID) && provider.IsConnected() {
		err = provider.SendCommand(ctx, types.PrinterCommand{Type: cmd.Action})
	} else {
		cmd.State = "rejected"
	}
	if err != nil {
		cmd.State = "unknown"
		if errors.Is(err, moonraker.ErrRejected) || errors.Is(err, types.ErrWritePrecondition) {
			cmd.State = "rejected"
		}
	}
	if err = m.db.FinishCommand(cmd); err != nil {
		log.Printf("record command %d: %v", cmd.ID, err)
		return
	}
	m.hub.Send(api.NexusPacket{EventType: "COMMAND_RESULT", Payload: cmd})
}
