package dispatcher

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"nexus-hub-core/api"
	"nexus-hub-core/db"
	"nexus-hub-core/printer/types"
)

type activeSession struct {
	started   chan struct{}
	commanded chan struct{}
}

func (s *activeSession) BambuSession(id int64) types.BambuSession {
	if id != 1 {
		return nil
	}
	return s
}
func (s *activeSession) IsConnected() bool           { return true }
func (s *activeSession) CheckWrite() error           { return nil }
func (s *activeSession) TrayAvailable(slot int) bool { return slot == 8 }
func (s *activeSession) UploadAndPrint(ctx context.Context, job types.PrintJob) error {
	close(s.started)
	<-ctx.Done()
	return ctx.Err()
}
func (s *activeSession) SendCommand(ctx context.Context, c types.PrinterCommand) error {
	if c.Type == "stop" {
		close(s.commanded)
	}
	return nil
}
func sharedSessionDB(t *testing.T) *db.Database {
	t.Helper()
	t.Chdir(t.TempDir())
	d, err := db.NewDatabase("state.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Conn.Close() })
	for _, err := range []error{
		os.Mkdir("uploads", 0700), os.WriteFile("uploads/test.3mf", []byte("fixture"), 0600),
		d.CreateCluster("c", "M"), d.AddPrinter(1, "p", "localhost", "BAMBULAB", "fixture", "", "", "", "", "", ""),
		d.EnqueueReviewed("test.3mf", "PLA", "M", 1, 0, "", db.Review{}), d.Observe(1, "idle", ""),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func TestSharedSession(t *testing.T) {
	d := sharedSessionDB(t)
	m := New(t.Context(), d, api.NewHub())
	defer m.Drain(0)
	session := &activeSession{make(chan struct{}), make(chan struct{})}
	m.UseSessions(session)
	yes := true
	if m.Assign(1, 1, 1, nil, nil) == nil || m.Assign(1, 1, 1, &yes, []int{0}) == nil {
		t.Fatal("unconfirmed tray accepted")
	}
	if err := m.Assign(1, 1, 1, &yes, []int{8}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-session.started:
	case <-time.After(time.Second):
		t.Fatal("no submission")
	}
	if _, err := m.Control(1, "g28"); err != db.ErrConflict {
		t.Fatal(err)
	}
	cmd, err := m.Control(1, "stop")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-session.commanded:
	case <-time.After(time.Second):
		t.Fatal("stop blocked by transfer")
	}
	if err := d.Observe(1, "printing", "test.3mf"); err != nil {
		t.Fatal(err)
	}
	m.Drain(0)
	if result, err := d.Command(cmd.ID); err != nil || result.State != "submitted" {
		t.Fatal(result, err)
	}
	if job, err := d.GetJobByID(1); err != nil || job.Status != "PRINTING" {
		t.Fatal(job, err)
	}
	select {
	case bambuSlot <- struct{}{}:
		<-bambuSlot
	case <-time.After(time.Second):
		t.Fatal("slot not released")
	}
}

type rotatingSessions struct {
	first, replacement *activeSession
	calls              atomic.Int32
}

func (s *rotatingSessions) BambuSession(id int64) types.BambuSession {
	if s.calls.Add(1) == 1 {
		return s.first
	}
	return s.replacement
}

func TestBambuDoesNotWriteToReplacement(t *testing.T) {
	for _, action := range []string{"print", "stop"} {
		t.Run(action, func(t *testing.T) {
			d := sharedSessionDB(t)
			m := New(t.Context(), d, api.NewHub())
			defer m.Drain(0)
			first := &activeSession{make(chan struct{}), make(chan struct{})}
			replacement := &activeSession{make(chan struct{}), make(chan struct{})}
			m.UseSessions(&rotatingSessions{first: first, replacement: replacement})
			if action == "print" {
				if err := m.Dispatch(1, 1, 1, false, true, []int{8}); err != nil {
					t.Fatal(err)
				}
				m.Drain(time.Second)
				if job, err := d.GetJobByID(1); err != nil || job.Status != "FAILED" {
					t.Fatal(job, err)
				}
			} else {
				cmd, err := m.Control(1, action)
				if err != nil {
					t.Fatal(err)
				}
				m.Drain(time.Second)
				if result, err := d.Command(cmd.ID); err != nil || result.State != "rejected" {
					t.Fatal(result, err)
				}
			}
			for _, session := range []*activeSession{first, replacement} {
				select {
				case <-session.started:
					t.Fatal("upload attempted")
				case <-session.commanded:
					t.Fatal("control attempted")
				default:
				}
			}
		})
	}
}

func TestCanceledBambuCommandIsRejected(t *testing.T) {
	d := sharedSessionDB(t)
	m := New(t.Context(), d, api.NewHub())
	session := &activeSession{make(chan struct{}), make(chan struct{})}
	m.UseSessions(session)
	cmd, p, err := d.StartCommand(1, "stop")
	if err != nil {
		t.Fatal(err)
	}
	m.Drain(0)
	m.executeCommand(cmd, p, session)
	if result, err := d.Command(cmd.ID); err != nil || result.State != "rejected" {
		t.Fatal(result, err)
	}
	select {
	case <-session.commanded:
		t.Fatal("canceled control was submitted")
	default:
	}
}
