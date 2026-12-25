package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"sync"
	"time"

	"thebackup/internal/monitor"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

type monitorService struct {
	mu                       sync.Mutex
	config                   monitor.Delivery
	journal                  monitor.Journal
	sending                  bool
	unavailable, writeFailed bool
	wake                     chan struct{}
}

func (m *monitorService) start() error {
	settings, err := monitor.LoadMonitorDelivery(system.ConfigDir)
	if err != nil {
		return err
	}
	// Without its history the monitor stays silent, but the recovery vault can
	// still write to this address.
	m.config = settings
	history, err := monitor.ReadMonitorJournal(monitor.Status)
	if err != nil {
		return err
	}
	m.journal, m.wake = history, make(chan struct{}, 1)
	return nil
}

func (m *monitorService) save(q Request, now time.Time) error {
	if q.Delivery == nil || !q.Delivery.Valid() {
		return refuse.Invalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.unavailable {
		return monitor.Unavailable
	}
	if m.sending {
		return refuse.Busy
	}
	if q.Delivery.Revision != m.config.Revision {
		return monitor.Changed
	}
	d := *q.Delivery
	if d.Frequency != "daily" {
		d.HourUTC = 0
	}
	if d.Frequency == "" {
		d.Email = ""
	}
	if d.Email == m.config.Email && d.HourUTC == m.config.HourUTC && d.Frequency == m.config.Frequency {
		return nil
	}
	d.Changed, d.Revision = now.UTC(), system.Token()
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = system.WriteJSON(filepath.Join(system.ConfigDir, monitor.Config), d); err != nil {
		return err
	}
	m.config = d
	return nil
}

func (s *Service) monitorAction(q Request, uid uint32) (Result, error) {
	if uid != 0 {
		return Result{}, refuse.Denied
	}
	now := time.Now()
	m := &s.monitors
	if q.Action == "saveMonitorDelivery" {
		if err := m.save(q, now); err != nil {
			return Result{}, err
		}
		m.signal()
	}
	v := s.monitorView(now)
	m.mu.Lock()
	defer m.mu.Unlock()
	last := m.journal.Last
	if last.Revision != m.config.Revision {
		last = monitor.Receipt{}
	}
	return Result{Monitoring: &monitor.Report{View: v, Delivery: m.config, Recent: m.journal.Recent, Last: last, Sending: m.sending, Unavailable: m.unavailable, WriteFailed: m.writeFailed}}, nil
}

func (m *monitorService) address() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.config.Email
}

// recipient is empty while monitor email is off. After a vault import the
// address of the old server is still there, but it gets nothing.
func (m *monitorService) recipient() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.config.Frequency == "" {
		return ""
	}
	return m.config.Email
}

func (m *monitorService) signal() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// One background worker owns delivery. Keep mail latency and retries out
// of the scheduler and the request paths.
func (m *monitorService) evaluate(ctx context.Context, v monitor.View, file string, send func(context.Context, string, monitor.Notice) error) error {
	m.mu.Lock()
	current, changed := m.journal.Reconcile(v)
	reserved, n := current.Reserve(m.config, v.Checked)
	deliver := n.Count()+n.Cleared > 0
	var unsaved error
	if changed || deliver || reserved.Daily != m.journal.Daily || m.writeFailed {
		unsaved = m.record(file, reserved)
	}
	m.sending = deliver
	to := m.config.Email
	m.mu.Unlock()
	if !deliver {
		return unsaved
	}
	err := send(ctx, to, n)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sending = false
	if err == nil {
		reserved.Last.Status = "Accepted"
	} else if ctx.Err() == nil {
		// Preserve previous acknowledgements. Retry only unsent incidents.
		current.Last = reserved.Last
		current.Last.Status = "Failed"
		reserved = current
	}
	return errors.Join(err, m.record(file, reserved))
}

// record keeps what was sent. A full disk is when alerts matter most, so they
// go out even when this cannot be saved. The running service still knows what
// it sent. After a restart one message can arrive twice, but none is lost.
func (m *monitorService) record(file string, j monitor.Journal) error {
	m.journal = j
	err := system.WriteJSON(file, j)
	m.writeFailed = err != nil
	if err != nil {
		return fmt.Errorf("cannot save the monitor history: %w", err)
	}
	return nil
}

// steadyLog writes a problem once, not at every look while it lasts.
type steadyLog struct{ last string }

func (l *steadyLog) print(text string) {
	if text != "" && text != l.last {
		log.Print(text)
	}
	l.last = text
}

func (s *Service) monitorLoop(ctx context.Context) {
	m := &s.monitors
	if m.unavailable {
		return
	}
	var problems steadyLog
	for ctx.Err() == nil {
		err := m.evaluate(ctx, s.monitorView(time.Now()), monitor.Status, monitor.NotifyMonitor)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			problems.print(fmt.Sprintf("backup monitoring could not record alerts or hand off mail: %v", err))
		} else {
			problems.print("")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		case <-m.wake:
			// Coalesce bursts from group jobs while staying responsive to edits.
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}
}
