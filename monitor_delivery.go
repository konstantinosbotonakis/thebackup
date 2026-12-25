package main

import (
	"context"
	"errors"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"
)

const monitorConfig = "monitor-delivery"
const monitorStatus = dataDir + "/monitor-state"
const monitorHistoryLimit = 100

var monitorUnavailable = refuse(http.StatusConflict, "Monitor history and email are paused. Check the private monitor files and restart the service.")
var monitorChanged = refuse(http.StatusConflict, "Monitor delivery settings changed. Refresh the monitor before saving.")

type monitorDelivery struct {
	Revision, Email, Frequency string
	HourUTC                    int
	Changed                    time.Time
}

func (d monitorDelivery) valid() bool {
	if !validRecipient(d.Email) || d.HourUTC < 0 || d.HourUTC > 23 {
		return false
	}
	return d.Frequency == "" || d.Email != "" && (d.Frequency == "immediate" || d.Frequency == "daily")
}
func loadMonitorDelivery(dir string) (monitorDelivery, error) {
	var d monitorDelivery
	file := filepath.Join(dir, monitorConfig)
	if err := private(file, false); errors.Is(err, os.ErrNotExist) {
		return d, nil
	} else if err != nil {
		return d, err
	}
	f, err := os.Open(file)
	if err != nil {
		return d, err
	}
	defer f.Close()
	if readJSON(f, &d) != nil || !d.valid() || !digest.MatchString(d.Revision) || d.Changed.IsZero() {
		return monitorDelivery{}, invalid
	}
	return d, nil
}

func importMonitorDelivery(src, dst string) error {
	d, err := loadMonitorDelivery(src)
	if err != nil || d.Revision == "" {
		return err
	}
	// A replacement host must not start sending mail to an old destination.
	d.Frequency = ""
	d.Revision, d.Changed = token(), time.Now().UTC()
	return writeJSON(filepath.Join(dst, monitorConfig), d)
}

type monitorReceipt struct {
	Time             time.Time
	Revision, Status string
	Open, Cleared    int
}

type monitorDay struct {
	Revision string
	Slot     time.Time
	Cleared  int
}
type monitorJournal struct {
	Daily  monitorDay
	Open   map[string]monitorIncident
	Recent []monitorIncident
	Last   monitorReceipt
}

func readMonitorJournal(file string) (monitorJournal, error) {
	var j monitorJournal
	if err := private(file, false); errors.Is(err, os.ErrNotExist) {
		return j, nil
	} else if err != nil {
		return j, err
	}
	f, err := os.Open(file)
	if err != nil {
		return j, err
	}
	defer f.Close()
	if readJSON(f, &j) != nil || len(j.Recent) > monitorHistoryLimit {
		return monitorJournal{}, invalid
	}
	return j, nil
}

// Preserve the first breach across restarts. Closing a rule records its
// history whether the job recovered, was paused, or stopped matching.
func (j monitorJournal) reconcile(v monitorView) (monitorJournal, bool) {
	var cleared []monitorIncident
	for key, issue := range j.Open {
		if current, ok := v.active[key]; ok {
			current.Notified = issue.Notified
			v.active[key] = current
		} else {
			issue.Closed = v.Checked
			cleared = append(cleared, issue)
		}
	}
	if maps.Equal(j.Open, v.active) {
		return j, false
	}
	if len(cleared) > 0 {
		if j.Daily.Revision != "" {
			j.Daily.Cleared += len(cleared)
		}
		slices.SortFunc(cleared, func(a, b monitorIncident) int { return b.Since.Compare(a.Since) })
		j.Recent = slices.Concat(cleared, j.Recent)
		j.Recent = j.Recent[:min(len(j.Recent), monitorHistoryLimit)]
	}
	j.Open = v.active
	return j, true
}

type monitorNotice struct{ Missing, MissingClones, Running, Waiting, Cleared int }

func (n monitorNotice) count() int { return n.Missing + n.MissingClones + n.Running + n.Waiting }

// Reserve an alert durably before invoking sendmail. A crash during handoff
// leaves an unconfirmed receipt, never an automatic duplicate submission.
func (j monitorJournal) reserve(d monitorDelivery, now time.Time) (monitorJournal, monitorNotice) {
	var n monitorNotice
	if d.Frequency == "" || d.Revision == "" || !d.valid() {
		return j, n
	}
	last := j.Last
	same := last.Revision == d.Revision
	failed := same && last.Status == "Failed"
	if failed && now.Sub(last.Time) < 5*time.Minute {
		return j, n
	}
	if d.Frequency == "daily" {
		if j.Daily.Revision != d.Revision {
			j.Daily = monitorDay{Revision: d.Revision}
		}
		slot := now.UTC().Truncate(24 * time.Hour).Add(time.Duration(d.HourUTC) * time.Hour)
		if now.Before(slot) {
			slot = slot.Add(-24 * time.Hour)
		}
		if slot.Before(d.Changed) || !slot.After(j.Daily.Slot) {
			return j, n
		}
		// Record even a quiet slot. Later alerts belong to the next day.
		j.Daily.Slot = slot
		n.Cleared, j.Daily.Cleared = j.Daily.Cleared, 0
	} else {
		j.Daily = monitorDay{}
	}
	for _, issue := range j.Open {
		if d.Frequency == "immediate" && issue.Notified == d.Revision {
			continue
		}
		switch issue.Reason {
		case "missing":
			n.Missing++
		case "missingClone":
			n.MissingClones++
		case "running":
			n.Running++
		case "waiting":
			n.Waiting++
		}
	}
	if n.count()+n.Cleared == 0 {
		return j, n
	}
	j.Last = monitorReceipt{now.UTC(), d.Revision, "Unconfirmed", n.count(), n.Cleared}
	j.Open = maps.Clone(j.Open)
	for k, issue := range j.Open {
		issue.Notified = d.Revision
		j.Open[k] = issue
	}
	return j, n
}

func notifyMonitor(ctx context.Context, to string, n monitorNotice) error {
	if to == "" || !validRecipient(to) {
		return invalid
	}
	// Only fixed text and counts leave WHM. User names, plan labels, paths,
	// destinations and command output are never part of a notice.
	return sendNotice(ctx, composeNotice(to, "mail_monitor", "{missing}", strconv.Itoa(n.Missing), "{clones}", strconv.Itoa(n.MissingClones), "{running}", strconv.Itoa(n.Running), "{waiting}", strconv.Itoa(n.Waiting), "{cleared}", strconv.Itoa(n.Cleared)))
}

type monitorService struct {
	mu                       sync.Mutex
	config                   monitorDelivery
	journal                  monitorJournal
	sending                  bool
	unavailable, writeFailed bool
	wake                     chan struct{}
}

func (m *monitorService) start() error {
	settings, err := loadMonitorDelivery(configDir)
	if err != nil {
		return err
	}
	history, err := readMonitorJournal(monitorStatus)
	if err != nil {
		return err
	}
	m.config, m.journal, m.wake = settings, history, make(chan struct{}, 1)
	return nil
}

func (m *monitorService) save(q Request, now time.Time) error {
	if q.Delivery == nil || !q.Delivery.valid() {
		return invalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.unavailable {
		return monitorUnavailable
	}
	if m.sending {
		return busy
	}
	if q.Delivery.Revision != m.config.Revision {
		return monitorChanged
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
	d.Changed, d.Revision = now.UTC(), token()
	lock, err := acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = writeJSON(filepath.Join(configDir, monitorConfig), d); err != nil {
		return err
	}
	m.config = d
	return nil
}

type monitorReport struct {
	monitorView
	Delivery                 monitorDelivery
	Recent                   []monitorIncident
	Last                     monitorReceipt
	Sending                  bool
	Unavailable, WriteFailed bool
}

func (s *Service) monitorAction(q Request, uid uint32) (Result, error) {
	if uid != 0 {
		return Result{}, denied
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
		last = monitorReceipt{}
	}
	return Result{Monitoring: &monitorReport{monitorView: v, Delivery: m.config, Recent: m.journal.Recent, Last: last, Sending: m.sending, Unavailable: m.unavailable, WriteFailed: m.writeFailed}}, nil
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
func (m *monitorService) evaluate(ctx context.Context, v monitorView, file string, send func(context.Context, string, monitorNotice) error) error {
	m.mu.Lock()
	current, changed := m.journal.reconcile(v)
	reserved, n := current.reserve(m.config, v.Checked)
	deliver := n.count()+n.Cleared > 0
	if changed || deliver || reserved.Daily != m.journal.Daily {
		if err := writeJSON(file, reserved); err != nil {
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
	if e := writeJSON(file, reserved); e != nil {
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
		if err := m.evaluate(ctx, s.monitorView(time.Now()), monitorStatus, notifyMonitor); err != nil && ctx.Err() == nil {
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
