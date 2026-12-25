package service

import (
	"context"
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
	history, err := monitor.ReadMonitorJournal(monitor.Status)
	if err != nil {
		return err
	}
	m.config, m.journal, m.wake = settings, history, make(chan struct{}, 1)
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
	if changed || deliver || reserved.Daily != m.journal.Daily {
		if err := system.WriteJSON(file, reserved); err != nil {
			m.writeFailed = true
			m.mu.Unlock()
			return err
		}
		m.journal = reserved
	}
	m.writeFailed = false
	m.sending = deliver
	to := m.config.Email
	m.mu.Unlock()
	if !deliver {
		return nil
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
	if e := system.WriteJSON(file, reserved); e != nil {
		m.writeFailed = true
		return e
	}
	m.journal = reserved
	return err
}

func (s *Service) monitorLoop(ctx context.Context) {
	m := &s.monitors
	if m.unavailable {
		return
	}
	for ctx.Err() == nil {
		if err := m.evaluate(ctx, s.monitorView(time.Now()), monitor.Status, monitor.NotifyMonitor); err != nil && ctx.Err() == nil {
			log.Printf("backup monitoring could not record alerts or hand off mail: %v", err)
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
