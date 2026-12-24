package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"strings"
	"sync"
	"time"
)

type Request struct {
	AcknowledgeMissingPins                      bool
	Approval                                    string
	Rebind                                      bool
	Plan                                        *BackupPlan
	PlanID                                      string
	Search, MessageKey                          string
	Cursor                                      uint32
	Merge                                       bool
	MailRecovery                                bool
	Target, Folder                              string
	OriginalRestore, Overwrite                  bool
	DatabaseRecovery                            bool
	Destination                                 string
	Reseller                                    bool
	AlertEmail                                  string
	Targets                                     []string
	Calendar                                    Calendar
	Retention                                   Retention
	Annotation                                  Annotation
	Action, Account, ID, Path, Schedule, Before string
	OnDemand                                    bool
}
type Job struct {
	PlanID, PlanName                       string      `json:",omitempty"`
	MessageKey                             string      `json:",omitempty"`
	Merge                                  bool        `json:",omitempty"`
	Target, Folder                         string      `json:",omitempty"`
	Messages                               int         `json:",omitempty"`
	Reused, CanRestoreMail                 bool        `json:",omitempty"`
	Parent                                 string      `json:",omitempty"`
	Overwrite, CanReview, CanUndo          bool        `json:",omitempty"`
	Totals                                 *fileTotals `json:",omitempty"`
	Tables                                 int         `json:",omitempty"`
	CleanupUser                            string      `json:",omitempty"`
	CanCancel, CanFetch                    bool        `json:",omitempty"`
	ID, Action, Point, Path, State, Result string
	UID                                    uint32
	Created, Finished                      time.Time
}
type State struct {
	RecoveredFrom                 string       `json:",omitempty"`
	ExpiryHold                    bool         `json:",omitempty"`
	NextSchedule                  string       `json:",omitempty"`
	Plans                         []BackupPlan `json:",omitempty"`
	MailRecovery                  bool
	OriginalRestore               bool
	DatabaseRecovery              bool
	AlertEmail                    string
	LastAlert                     time.Time
	Calendar                      Calendar
	Retention                     Retention
	Notes                         map[string]Annotation
	Points                        []Point
	Jobs                          []Job
	Schedule, LastScheduled       string
	OnDemand                      bool
	LastRequest, Checked, Indexed time.Time
}
type Tenant struct {
	repo     Repository
	mu       sync.Mutex
	state    State
	cancel   context.CancelFunc
	browsing chan struct{}
}
type Service struct {
	vaultWake  chan struct{}
	registryMu sync.Mutex
	tenants    map[string]*Tenant
	wake       chan struct{}
	reads      chan struct{}
}

var exportLimit = errors.New("three downloads or previews are ready, apply a preview or wait for an export to expire")
var busy = errors.New("another operation is in progress")
var rateLimit = errors.New("on-demand backups are limited to one per hour")

const lifetime = 30 * time.Minute

var transient = regexp.MustCompile(`^(capture|export)-[0-9]+$`)

func openTenant(r Repository) (*Tenant, error) {
	if r.Held != nil {
		return &Tenant{repo: r}, nil
	}
	// Only the daemon owns these random staging paths. Offline recoveries
	// and completed downloads have separate names and lifetimes.
	files, err := os.ReadDir(r.Work)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if transient.MatchString(f.Name()) {
			if err = os.RemoveAll(filepath.Join(r.Work, f.Name())); err != nil {
				return nil, err
			}
		}
	}
	t := &Tenant{repo: r, browsing: make(chan struct{}, 1)}
	data, err := os.ReadFile(filepath.Join(r.Work, "state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return t, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &t.state); err != nil {
		return nil, err
	}
	if len(t.state.Jobs) > 0 && t.state.Jobs[0].State == "Running" {
		j := &t.state.Jobs[0]
		j.State = "Interrupted"
		if j.Action == "restoreDatabase" && j.CleanupUser != "" {
			if err := r.revoke(context.Background(), j, ""); err != nil {
				log.Printf("interrupted job %s needs database login cleanup", j.ID)
			}
		}
		j.Finished = time.Now()
		if err := t.save(t.state); err != nil {
			return nil, err
		}
	}
	return t, nil
}

func (t *Tenant) save(s State) error {
	if err := writeJSON(filepath.Join(t.repo.Work, "state.json"), s); err != nil {
		return err
	}
	t.state = s
	return nil
}

func (s State) active() bool {
	return len(s.Jobs) > 0 && (s.Jobs[0].State == "Queued" || s.Jobs[0].State == "Running")
}

func (t *Tenant) view() State {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state
}

func (s *Service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (t *Tenant) allowsExport(uid uint32, s State, action, p string) bool {
	if action == "prepareMail" {
		return t.mailAccess(uid, s) && mailAddress(p) != ""
	}
	if action == "previewFiles" {
		return t.fileAccess(uid, s) && validPath(p) && homePath(p) && p != "homedir/mail" && !strings.HasPrefix(p, mailRoot)
	}
	if action == "restoreDatabase" || action == "downloadDatabase" {
		return t.databaseAccess(uid, s) && databaseName(p) != ""
	}
	return !(action == "copy" && t.repo.Directory != "") && allowedPath(uid, action, p)
}

func (t *Tenant) request(q Request, uid uint32, role string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.state
	if role == "" {
		return denied
	}
	if t.repo.Held != nil {
		return onHold
	}
	var source Job
	var plan BackupPlan
	switch q.Action {
	case "resumeExpiry":
		if uid != 0 {
			return denied
		}
		if !s.ExpiryHold || q.ID != t.repo.Name {
			return invalid
		}
		if s.active() {
			return busy
		}
		if !q.AcknowledgeMissingPins {
			for id, note := range s.Notes {
				if note.Pinned && !hasPoint(s.Points, id) {
					return errors.New("unmatched recovery protections require review")
				}
			}
		}
		s.ExpiryHold = false
		return t.save(s)
	case "savePlan", "removePlan":
		if uid != 0 {
			return denied
		}
		if s.active() {
			return busy
		}
		updated, err := s.changePlan(q, t.repo.Directory != "")
		if err != nil {
			return err
		}
		return t.save(updated)
	case "annotate":
		if uid != 0 {
			return denied
		}
		if s.active() {
			return busy
		}
		if !hasPoint(s.Points, q.ID) || len(q.Annotation.Note) > 400 {
			return invalid
		}
		s.Notes = maps.Clone(s.Notes)
		if s.Notes == nil {
			s.Notes = make(map[string]Annotation)
		}
		if q.Annotation == (Annotation{}) {
			delete(s.Notes, q.ID)
		} else {
			s.Notes[q.ID] = q.Annotation
		}
		return t.save(s)
	case "policy":
		if uid != 0 {
			return denied
		}
		if q.Schedule != "" {
			stamp, err := time.Parse("15:04", q.Schedule)
			if err != nil || stamp.Format("15:04") != q.Schedule {
				return invalid
			}
		}
		if t.repo.Directory != "" && (q.OnDemand || q.DatabaseRecovery || q.OriginalRestore || q.MailRecovery) {
			return invalid
		}
		if !q.Retention.valid() || !q.Calendar.valid() || !validRecipient(q.AlertEmail) {
			return invalid
		}
		if s.active() {
			return busy
		}
		s.AlertEmail = q.AlertEmail
		s.Calendar = q.Calendar
		s.Retention = q.Retention
		s.Schedule = q.Schedule
		s.OnDemand = q.OnDemand
		s.DatabaseRecovery = q.DatabaseRecovery
		s.MailRecovery = q.MailRecovery
		s.OriginalRestore = q.OriginalRestore
		return t.save(s)
	case "cancel":
		if !s.active() || q.ID != s.Jobs[0].ID {
			return missing
		}
		if uid != 0 && s.Jobs[0].UID != uid {
			return denied
		}
		if t.cancel != nil {
			t.cancel()
			return nil
		}
		s.Jobs = slices.Clone(s.Jobs)
		s.Jobs[0].State = "Cancelled"
		s.Jobs[0].Finished = now
		return t.save(s)
	case "backup":
		if q.PlanID != "" {
			if uid != 0 {
				return denied
			}
			var err error
			plan, err = s.plan(q.PlanID)
			if err != nil {
				return err
			}
			if plan.Disabled {
				return invalid
			}
		}
		if uid != 0 {
			if !s.OnDemand {
				return denied
			}
			if now.Sub(s.LastRequest) < time.Hour {
				return rateLimit
			}
			s.LastRequest = now
		}
	case "scheduled":
		if uid != 0 {
			return denied
		}
		if s.active() {
			return busy
		}
		id, due := s.due(now)
		if !due {
			return nil
		}
		var err error
		plan, err = s.plan(id)
		if err != nil {
			return err
		}
	case "check", "index", "compact", "sync":
		if q.Action == "sync" && len(t.repo.Copies) == 0 {
			return invalid
		}
		if uid != 0 {
			return denied
		}
	case "restoreMail":
		var err error
		source, err = t.mailSource(s, q.ID, uid, now)
		if err != nil {
			return err
		}
		if q.MessageKey != "" && (q.Folder == "" || !digest.MatchString(q.MessageKey)) {
			return invalid
		}
		if q.Merge && q.Target != mailAddress(source.Path) {
			return denied
		}
		if !validMailbox(q.Target) || q.Folder != "" && !safeFolder(q.Folder) {
			return invalid
		}
	case "applyFiles", "undoFiles":
		var err error
		source, err = t.fileSource(s, q.ID, uid, q.Action == "undoFiles", now)
		if err != nil {
			return err
		}
		if q.Action == "applyFiles" && (source.Totals == nil || source.Totals.Create+source.Totals.Folders == 0 && (!q.Overwrite || source.Totals.Replace == 0)) {
			return invalid
		}
	case "copy", "download", "restoreDatabase", "downloadDatabase", "previewFiles", "prepareMail":
		if q.Action == "download" || q.Action == "downloadDatabase" || q.Action == "previewFiles" || q.Action == "prepareMail" {
			count := 0
			for _, j := range s.Jobs {
				if j.State != "Completed" || now.Sub(j.Finished) >= lifetime {
					continue
				}
				switch j.Action {
				case "download", "downloadDatabase":
					count++
				case "prepareMail":
					if _, err := os.Stat(filepath.Join(t.repo.Work, "maildata-"+j.ID)); err == nil {
						count++
					}
				case "previewFiles":
					if _, err := os.Stat(filepath.Join(t.repo.Work, "payload-"+j.ID)); err == nil {
						count++
					}
				}
			}
			if count >= 3 {
				return exportLimit
			}
		}
		if !t.allowsExport(uid, s, q.Action, q.Path) {
			return denied
		}
		if !hasPoint(s.Points, q.ID) {
			return invalid
		}
	default:
		return invalid
	}
	if s.active() {
		return busy
	}
	j := Job{ID: token(), Action: q.Action, Created: now, State: "Queued", UID: uid, PlanID: plan.ID, PlanName: plan.Name}
	if source.ID != "" {
		j.Parent, j.Path, j.Point, j.Totals = source.ID, source.Path, source.Point, source.Totals
		switch q.Action {
		case "restoreMail":
			j.Target, j.Folder, j.Merge, j.MessageKey = q.Target, q.Folder, q.Merge, q.MessageKey
		case "applyFiles":
			j.Overwrite, j.Result = q.Overwrite, undoPrefix+j.ID
		case "undoFiles":
			j.Overwrite, j.Result = source.Overwrite, source.Result
		}
	} else if q.Action == "copy" || q.Action == "download" || q.Action == "restoreDatabase" || q.Action == "downloadDatabase" || q.Action == "previewFiles" || q.Action == "prepareMail" {
		j.Path = q.Path
		j.Point = q.ID
	}
	s.Jobs = append([]Job{j}, s.Jobs[:min(99, len(s.Jobs))]...)
	return t.save(s)
}

func (t *Tenant) run(parent context.Context) bool {
	t.mu.Lock()
	s := t.state
	if len(s.Jobs) == 0 || s.Jobs[0].State != "Queued" {
		t.mu.Unlock()
		return false
	}
	s.Jobs = slices.Clone(s.Jobs)
	s.Jobs[0].State = "Running"
	if err := t.save(s); err != nil {
		t.mu.Unlock()
		log.Printf("cannot start job: %v", err)
		return false
	}
	ctx, cancel := context.WithTimeout(parent, 12*time.Hour)
	t.cancel = cancel
	t.mu.Unlock()
	defer cancel()
	j := s.Jobs[0]
	points, err := t.execute(ctx, &j)
	j.State = "Completed"
	j.Finished = time.Now()
	if err != nil {
		j.State = "Failed"
		if errors.Is(err, changed) || errors.Is(err, mailConflict) {
			j.State = "Conflict"
		}
		if errors.Is(err, omitted) || errors.Is(err, incompleteCopy) {
			j.State = "Partial"
		}
		if j.CleanupUser == "" && errors.Is(ctx.Err(), context.Canceled) {
			j.State = "Cancelled"
		}
		log.Printf("job %s %s: %v", j.ID, j.Action, err)
	}
	t.mu.Lock()
	t.cancel = nil
	s = t.state
	s.Jobs = slices.Clone(s.Jobs)
	s.Jobs[0] = j
	if points != nil {
		s.Points = points
		s.Indexed = j.Finished
	}
	if err == nil && j.Action == "check" {
		s.Checked = j.Finished
	}
	alert := s.AlertEmail != "" && (j.State == "Failed" || j.State == "Partial") && j.Finished.Sub(s.LastAlert) >= time.Hour
	if alert {
		s.LastAlert = j.Finished
	}
	saveErr := t.save(s)
	t.mu.Unlock()
	if saveErr != nil {
		log.Printf("cannot finish job: %v", saveErr)
	} else if alert {
		if err := notifyFailure(parent, s.AlertEmail, t.repo.Name, j); err != nil {
			log.Printf("job %s alert delivery failed: %v", j.ID, err)
		}
	}
	return true
}

func (t *Tenant) execute(ctx context.Context, j *Job) ([]Point, error) {
	r := t.repo
	if r.Held != nil || r.role(j.UID) == "" {
		return nil, denied
	}
	switch j.Action {
	case "sync":
		return nil, r.replicate(ctx)
	case "compact":
		return nil, r.run(ctx, r.Work, nil, "prune")
	case "check":
		return nil, r.run(ctx, r.Work, nil, "check", "--read-data")
	case "backup", "scheduled":
		state := t.view()
		plan, err := state.plan(j.PlanID)
		if err != nil {
			return nil, err
		}
		if plan.Disabled || plan.ID != "" && !plan.Scope.valid(r.Directory != "") {
			return nil, invalid
		}
		var need int64
		if r.Directory == "" {
			group := plan.group()
			for _, pt := range state.Points {
				if pt.Group == group {
					need = pt.Bytes
					break
				}
			}
		}
		if err := checkSpace(r.Work, need); err != nil {
			return nil, err
		}
		if err := r.capture(ctx, plan); err != nil {
			return nil, err
		}
		if err := r.replicate(ctx); err != nil {
			pts, lookup := r.snapshots(ctx)
			return pts, errors.Join(err, lookup)
		}
		return r.retainPlan(ctx, state, plan)
	case "index":
		return r.snapshots(ctx)
	case "restoreMail":
		return nil, t.restoreMail(ctx, j)
	case "applyFiles", "undoFiles":
		return nil, t.commitFiles(ctx, *j)
	case "copy", "download", "restoreDatabase", "downloadDatabase", "previewFiles", "prepareMail":
		pts, err := r.snapshots(ctx)
		if err != nil {
			return nil, err
		}
		if !t.allowsExport(j.UID, t.view(), j.Action, j.Path) {
			return nil, denied
		}
		if !hasPoint(pts, j.Point) {
			return nil, missing
		}
		tmp, err := os.CreateTemp(r.Work, "export-")
		if err != nil {
			return nil, err
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		n, err := r.export(ctx, j.Point, j.Path, tmp)
		if err != nil {
			return nil, err
		}
		if j.Action == "prepareMail" {
			return nil, r.prepareMail(ctx, j, n, tmp)
		}
		if j.Action == "restoreDatabase" || j.Action == "downloadDatabase" {
			if n.Type != "file" || n.Size == 0 {
				return nil, missing
			}
			if j.Action == "restoreDatabase" {
				return nil, t.recoverDatabase(ctx, j, tmp)
			}
		}
		if j.Action == "copy" || j.Action == "previewFiles" {
			folder := "TheBackup-" + j.ID[:12]
			if err := tmp.Close(); err != nil {
				return nil, err
			}
			src, err := os.Open(tmp.Name())
			if err != nil {
				return nil, err
			}
			defer src.Close()
			if j.Action == "previewFiles" {
				return nil, r.prepareFiles(ctx, j, n, src)
			}
			j.Result = folder
			return nil, r.deliver(ctx, src, n, folder)
		}
		j.Result = n.Name
		if n.Type == "dir" {
			j.Result += ".tar"
		}
		if err = tmp.Close(); err != nil {
			return nil, err
		}
		return nil, os.Rename(tmp.Name(), filepath.Join(r.Work, "download-"+j.ID))
	default:
		return nil, invalid
	}
}

func (t *Tenant) download(id string, uid uint32, now time.Time) (*os.File, string, error) {
	if !digest.MatchString(id) {
		return nil, "", invalid
	}
	state := t.view()
	for _, j := range state.Jobs {
		if j.ID == id && (j.Action == "download" || j.Action == "downloadDatabase" && t.databaseAccess(uid, state)) && j.State == "Completed" && uid == j.UID && now.Before(j.Finished.Add(lifetime)) {
			f, err := os.Open(filepath.Join(t.repo.Work, "download-"+id))
			return f, j.Result, err
		}
	}
	return nil, "", missing
}

func (t *Tenant) expire(now time.Time) {
	files, err := os.ReadDir(t.repo.Work)
	if err != nil {
		log.Printf("download cleanup: %v", err)
		return
	}
	for _, f := range files {
		kind, id, ok := strings.Cut(f.Name(), "-")
		if !ok || !digest.MatchString(id) {
			continue
		}
		ttl := lifetime
		switch kind {
		case "undo":
			ttl = undoLifetime
		case "plan", "payload", "download", "mailplan", "maildata":
		default:
			continue
		}
		state := t.view()
		if state.active() && (state.Jobs[0].Parent == id || state.Jobs[0].ID == id) {
			continue
		}
		info, err := f.Info()
		if err == nil && now.Sub(info.ModTime()) >= ttl {
			if err = os.Remove(filepath.Join(t.repo.Work, f.Name())); err != nil {
				log.Printf("download cleanup: %v", err)
			}
		}
	}
}

func (s *Service) work(ctx context.Context) {
	var workers sync.WaitGroup
	defer workers.Wait()
	const concurrency = 2
	running := make(map[*Tenant]bool)
	done := make(chan *Tenant, concurrency)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	s.signal()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case t := <-done:
			delete(running, t)
		case <-ticker.C:
		}
		for _, t := range s.registry() {
			if t.repo.Held != nil {
				continue
			}
			if ctx.Err() != nil {
				return
			}
			now := time.Now()
			t.expire(now)
			if err := t.request(Request{Action: "scheduled"}, 0, "Administrator", now); err != nil && !errors.Is(err, busy) {
				log.Printf("schedule: %v", err)
			}
			if !running[t] && t.view().active() && len(running) < concurrency {
				running[t] = true
				workers.Go(func() {
					started := t.run(ctx)
					if !started {
						select {
						case <-time.After(time.Minute):
						case <-ctx.Done():
						}
					}

					select {
					case done <- t:
					case <-ctx.Done():
					}
				})
			}
		}
	}
}

func enrol(ctx context.Context, name, repo string, allowReseller bool) error {
	if !validRepo(repo) {
		return invalid
	}
	who, owner, err := identify(name)
	if err != nil {
		return err
	}
	a := Account{Identity: who, Repo: repo, ID: token()}
	if allowReseller {
		if owner == "root" {
			return errors.New("no reseller owns this account")
		}
		res, _, err := identify(owner)
		if err != nil {
			return err
		}
		a.Reseller = &res
	}
	return initialise(ctx, a)
}

func initialise(ctx context.Context, a Account) error {
	p := filepath.Join(configDir, a.Name+".json")
	if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
		return errors.New("account already configured or inaccessible")
	}
	r, err := repository(a)
	if err != nil {
		return err
	}
	if err = createKey(r.Key); err != nil {
		return err
	}
	if err = r.run(ctx, r.Work, nil, "init"); err != nil {
		return fmt.Errorf("repository initialisation failed, key retained in %s: %w", r.Key, err)
	}
	if err = writeJSON(p, a); err != nil {
		return err
	}
	fmt.Println("Enrolled", a.Name+". Preserve the private configuration and key off site before scheduling backups.")
	return nil
}

func createKey(path string) error {
	key, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = key.WriteString(token() + "\n")
	if err != nil {
		key.Close()
		return err
	}
	if err = key.Sync(); err != nil {
		key.Close()
		return err
	}
	if err = key.Close(); err != nil {
		return err
	}
	return nil
}
