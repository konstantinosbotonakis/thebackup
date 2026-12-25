package main

import (
	"cmp"
	"context"
	"errors"
	"log"
	"maps"
	"os"
	"slices"
	"sync"
	"time"
)

// A zero value keeps the behaviour of existing installations.
type Priority string

const (
	high   Priority = "high"
	normal Priority = "normal"
	low    Priority = "low"
)

func (p Priority) valid() bool { return p == "" || p == normal || p == high || p == low }

type QueuePolicy struct {
	Backup, Restore, Download, Maintenance Priority
	Retries, DelaySeconds                  int
	SlowMinutes, StaleHours                int
}

func (p QueuePolicy) valid() bool {
	return p.Backup.valid() && p.Restore.valid() && p.Download.valid() && p.Maintenance.valid() &&
		p.Retries >= 0 && p.Retries <= 3 && (p.DelaySeconds == 0 || p.DelaySeconds >= 5 && p.DelaySeconds <= 3600) &&
		p.SlowMinutes >= 0 && p.SlowMinutes <= 10080 && p.StaleHours >= 0 && p.StaleHours <= 8760
}

func (j Job) usesBackupWorker() bool { return j.capture() || j.Action == "clone" }
func (j Job) capture() bool          { return j.Action == "backup" || j.Action == "scheduled" }
func (j Job) pending() bool          { return j.State == "Queued" || j.State == "Retrying" }
func (j Job) active() bool           { return j.pending() || j.State == "Running" }
func (j Job) committing() bool {
	return j.Stage == "applyRouting" || j.Stage == "applyClone" || j.Stage == "applyDatabase" || j.Stage == "applyDBUser" || j.Stage == "applyAccount" || j.Stage == "applyDNS" || j.Stage == "applyCron" || j.Stage == "applySSL" || j.Stage == "applyFTP" || j.Stage == "applyMailbox" || j.Stage == "applyForwarders"
}
func (j Job) ready(now time.Time) bool { return j.pending() && !j.Paused && !j.RetryAt.After(now) }
func (s State) active() bool           { return slices.ContainsFunc(s.Jobs, Job.active) }
func (s State) lastFailed() bool {
	var last Job
	for _, j := range s.Jobs {
		if !j.active() && j.Finished.After(last.Finished) {
			last = j
		}
	}
	return last.State == "Failed" || last.State == "Partial" || last.State == "Interrupted"
}
func (s State) jobIndex(id string) int {
	return slices.IndexFunc(s.Jobs, func(j Job) bool { return j.ID == id })
}

func (j *Job) configure(p QueuePolicy, plan BackupPlan) {
	switch j.Action {
	case "backup", "scheduled", "clone":
		j.LimitMinutes = plan.Monitor.LimitMinutes
		j.Priority = p.Backup
		if plan.Priority != "" {
			j.Priority = plan.Priority
		}
		j.RetryLimit = p.Retries
		if j.Action == "clone" || plan.NoRetry {
			j.RetryLimit = 0
		}
	case "sync":
		j.Priority = p.Maintenance
		j.RetryLimit = p.Retries
	case "check", "index", "compact":
		j.Priority = p.Maintenance
	case "download", "downloadArchive", "downloadDatabase", "prepareMail", "previewFiles":
		j.Priority = p.Download
	default:
		j.Priority = p.Restore
	}
	if j.Priority == "" {
		j.Priority = normal
	}
	if j.RetryLimit > 0 {
		j.DelaySeconds = p.DelaySeconds
		if j.DelaySeconds == 0 {
			j.DelaySeconds = 60
		}
	}
}

func (j Job) sameWork(other Job) bool {
	if j.capture() {
		return other.capture() && other.PlanID == j.PlanID
	}
	return j.Action == other.Action && j.RouteKind == other.RouteKind && j.Point == other.Point && j.Path == other.Path && j.Parent == other.Parent &&
		j.LockSet == other.LockSet && j.Target == other.Target && j.Folder == other.Folder && j.MessageKey == other.MessageKey
}

// Never evict active jobs or the previews they depend on. Keep 100
// history rows and refuse excess work when every row is reserved.
func (s *State) enqueue(j Job, allowWaiting bool) error {
	reserved := map[string]bool{}
	for _, other := range s.Jobs {
		if other.pinnedRun() {
			reserved[other.ID] = true
		}
		if !other.active() {
			continue
		}
		if !allowWaiting || j.sameWork(other) {
			return busy
		}
		if j.UID != 0 && other.UID == j.UID && other.pending() {
			return busy
		}
		if j.Point != "" && other.State == "Running" && other.Stage == "retention" {
			return busy
		}
		reserved[other.ID] = true
		if other.Parent != "" {
			reserved[other.Parent] = true
		}
	}
	if j.Parent != "" {
		reserved[j.Parent] = true
	}
	jobs := slices.Clone(s.Jobs)
	if len(jobs) >= 100 {
		i := len(jobs) - 1
		for i >= 0 && reserved[jobs[i].ID] {
			i--
		}
		if i < 0 {
			return busy
		}
		jobs = slices.Delete(jobs, i, i+1)
	}
	s.Jobs = append([]Job{j}, jobs...)
	return nil
}

// Called with the tenant lock held. Cancelling a waiting job must not
// interrupt a different operation already running for the account.
func (t *Tenant) changeJob(s State, q Request, uid uint32, now time.Time) error {
	i := s.jobIndex(q.ID)
	if i < 0 || !s.Jobs[i].active() {
		return missing
	}
	s.Jobs = slices.Clone(s.Jobs)
	j := &s.Jobs[i]
	if uid != 0 && (q.Action != "cancel" || !t.ownsJob(uid, *j)) {
		return denied
	}
	if q.Action == "cancel" {
		if j.State == "Running" {
			if t.cancel == nil || j.committing() {
				return busy
			}
			t.cancel()
			return nil
		}
		j.State = "Cancelled"
		j.DBUser = nil
		j.Finished = now
		j.Paused = false
		j.RetryAt = time.Time{}
	} else {
		if !j.pending() {
			return busy
		}
		switch q.Action {
		case "priority":
			if !q.Priority.valid() || q.Priority == "" {
				return invalid
			}
			j.Priority = q.Priority
		case "pauseJob":
			j.Paused = true
		case "resumeJob":
			j.Paused = false
		case "retryNow":
			if j.State != "Retrying" || j.Paused {
				return invalid
			}
			j.RetryAt = now
		default:
			return invalid
		}
	}
	return t.save(s)
}

// Each 15 minutes spent waiting raises a job one level. Once at high
// priority, the oldest ready job wins, irrespective of its initial class.
func (j Job) rank(now time.Time) int {
	level := 1
	if j.Priority == high {
		level = 2
	} else if j.Priority == low {
		level = 0
	}
	since := j.Created
	if j.RetryAt.After(since) {
		since = j.RetryAt
	}
	return min(2, level+max(0, int(now.Sub(since)/(15*time.Minute))))
}

type QueueLimits struct {
	Workers, BackupWorkers int
	Paused                 bool
}

const maxWorkers = 16
const queuePath = dataDir + "/queue.json"

func (l QueueLimits) valid() bool {
	return l.Workers >= 1 && l.Workers <= maxWorkers && l.BackupWorkers >= 1 && l.BackupWorkers <= l.Workers
}

func loadLimits() (QueueLimits, error) {
	var l QueueLimits
	if err := private(queuePath, false); errors.Is(err, os.ErrNotExist) {
		return QueueLimits{Workers: 2, BackupWorkers: 2}, nil
	} else if err != nil {
		return l, err
	}
	f, err := os.Open(queuePath)
	if err != nil {
		return l, err
	}
	defer f.Close()
	if err = readJSON(f, &l); err != nil || !l.valid() {
		return l, invalid
	}
	return l, nil
}

type queueItem struct {
	Account string
	Job     Job
	Slow    bool
	uid     uint32
}
type queueView struct {
	Critical int
	Limits   QueueLimits
	Items    []queueItem
	Warnings []queueWarning
}

type queueWarning struct {
	Account  string
	LastFull time.Time
	Hours    int
}

func queueWarnings(tenants map[string]*Tenant, now time.Time) []queueWarning {
	var warnings []queueWarning
	for name, t := range tenants {
		if t.repo.Held != nil {
			continue
		}
		state := t.view()
		hours := state.QueuePolicy.StaleHours
		if hours <= 0 {
			continue
		}
		var latest time.Time
		for _, pt := range state.Points {
			if !pt.Partial && pt.Time.After(latest) {
				latest = pt.Time
			}
		}
		if latest.IsZero() || now.Sub(latest) >= time.Duration(hours)*time.Hour {
			warnings = append(warnings, queueWarning{name, latest, hours})
		}
	}
	slices.SortFunc(warnings, func(a, b queueWarning) int { return cmp.Compare(a.Account, b.Account) })
	return warnings
}

func queueItems(tenants map[string]*Tenant, now time.Time) []queueItem {
	var rows []queueItem
	for name, t := range tenants {
		state := t.view()
		for _, j := range state.Jobs {
			if j.pending() && !j.released() {
				j.Stage = "sharedStart"
			}
			if j.afterPending() {
				// The operation is finished, but its worker slot is still occupied.
				j.State, j.Stage = "Running", "afterHook"
			}
			if !j.active() {
				continue
			}
			uid := j.UID
			j.UID = 0
			j.Grant = ""
			j.DBStamp = ""
			j.CloneBinding = ""
			j.LockSet = ""
			j.DNS = nil
			j.Cron = nil
			j.SSL, j.SSLUndoHash = nil, ""
			j.DBUser = nil
			j.FTP, j.FTPUndoHash = nil, ""
			j.Mailbox = nil
			j.Routing = nil
			j.Forward, j.ForwardKinds = nil, forwardGrants{}
			j.DNSUndoHash = ""
			if j.Action != "clone" {
				j.Target = ""
			}
			j.Path, j.Folder, j.Result, j.MessageKey, j.CleanupUser = "", "", "", "", ""
			rows = append(rows, queueItem{Account: name, Job: j, Slow: j.slow(state.QueuePolicy, now), uid: uid})
		}
	}
	slices.SortFunc(rows, func(a, b queueItem) int {
		x, y := a.Job, b.Job
		order := func(j Job) int {
			switch {
			case j.State == "Running":
				return 0
			case j.Paused:
				return 5
			case !j.ready(now):
				return 4
			default:
				return 3 - j.rank(now)
			}
		}
		if n := cmp.Compare(order(x), order(y)); n != 0 {
			return n
		}
		if order(x) == 4 {
			if n := x.RetryAt.Compare(y.RetryAt); n != 0 {
				return n
			}
		}
		if n := x.Created.Compare(y.Created); n != 0 {
			return n
		}
		return cmp.Compare(x.ID, y.ID)
	})
	return rows
}

func (s *Service) queueAction(q Request, uid uint32) (Result, error) {
	if uid != 0 {
		return Result{}, denied
	}
	critical := s.monitorView(time.Now()).Critical
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	if q.Action == "queueLimits" {
		if !q.Limits.valid() {
			return Result{}, invalid
		}
		if err := writeJSON(queuePath, q.Limits); err != nil {
			return Result{}, err
		}
		s.limits = q.Limits
		s.signal()
		if !q.Limits.Paused {
			s.orphans.signal()
		}
	}
	tenants, now := s.registry(), time.Now()
	return Result{Queue: &queueView{Critical: critical, Limits: s.limits, Items: queueItems(tenants, now), Warnings: queueWarnings(tenants, now)}}, nil
}

func (s *Service) work(ctx context.Context) {
	var workers sync.WaitGroup
	defer workers.Wait()
	running := make(map[*Tenant]runningJob)
	var wholeWorker string
	done := make(chan *Tenant, maxWorkers)
	timer := time.NewTimer(0)
	defer timer.Stop()
	var nextSweep time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case t := <-done:
			if t == nil {
				wholeWorker = ""
			} else {
				delete(running, t)
			}
		case <-timer.C:
		}
		now := time.Now()
		tenants := s.registry()
		sweep := !now.Before(nextSweep)
		if sweep {
			s.factors.expire(now)
			nextSweep = now.Add(time.Minute)
		}
		for _, t := range tenants {
			if t.repo.Held != nil {
				continue
			}
			if ctx.Err() != nil {
				return
			}
			if sweep {
				t.expire(now)
			}
			if err := t.request(Request{Action: "scheduled", Enqueue: true}, 0, "Administrator", now); err != nil && !errors.Is(err, busy) {
				log.Printf("schedule: %v", err)
			}
		}
		s.queueMu.Lock()
		limits := s.limits
		next := nextSweep
		captures := 0
		creating := false
		for tenant, job := range running {
			creating = creating || tenant.repo.Held != nil
			if job.capture {
				captures++
			}
		}
		used := len(running)
		if wholeWorker != "" {
			used++
		}
		if id, run := s.advanceRuns(ctx, now, wholeWorker, used < limits.Workers, limits.Paused); run != nil {
			wholeWorker = id
			used++
			workers.Go(func() {
				survive("shared job", run)
				select {
				case done <- nil:
				case <-ctx.Done():
				}
			})
		}
		for _, row := range queueItems(tenants, now) {
			t, j := tenants[row.Account], row.Job
			if limits.Paused || used >= limits.Workers || ctx.Err() != nil {
				break
			}
			if _, exists := running[t]; exists || j.Paused || !j.pending() {
				continue
			}
			if j.RetryAt.After(now) {
				if j.RetryAt.Before(next) {
					next = j.RetryAt
				}
				continue
			}
			if creating && t.repo.Held != nil {
				continue
			}
			if j.usesBackupWorker() && captures >= limits.BackupWorkers || !guestMayRun(row.uid, limits.Workers, running) {
				continue
			}
			run, err := t.claim(ctx, j.ID, now)
			if err != nil {
				log.Printf("queue admission: %v", err)
				continue
			}
			if run == nil {
				continue
			}
			creating = creating || t.repo.Held != nil
			running[t] = runningJob{j.usesBackupWorker(), row.uid}
			used++
			if j.usesBackupWorker() {
				captures++
			}
			workers.Go(func() {
				survive("job "+j.ID, run)
				select {
				case done <- t:
				case <-ctx.Done():
				}
			})
		}
		for _, t := range tenants {
			if _, exists := running[t]; exists || limits.Paused || used >= limits.Workers || !t.comingBack() {
				continue
			}
			running[t] = runningJob{}
			used++
			workers.Go(func() {
				survive("return of "+t.repo.Name, func() { s.finishReturn(ctx, t) })
				select {
				case done <- t:
				case <-ctx.Done():
				}
			})
		}
		s.queueMu.Unlock()
		timer.Reset(time.Until(next))
	}
}

func (t *Tenant) checkpoint(j Job) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if j.Grant != "" && !t.liveGrant(j) {
		return denied
	}
	state := t.state
	i := state.jobIndex(j.ID)
	if i < 0 || state.Jobs[i].State != "Running" {
		return denied
	}
	state.Jobs = slices.Clone(state.Jobs)
	state.Jobs[i] = j
	// Consume reviews even if a later undo recreates exactly the same rules.
	if j.Stage == "applyRouting" {
		state.RoutingEpoch = maps.Clone(state.RoutingEpoch)
		if state.RoutingEpoch == nil {
			state.RoutingEpoch = make(map[routeKind]string)
		}
		state.RoutingEpoch[j.RouteKind] = j.ID
	}
	return t.save(state)
}
