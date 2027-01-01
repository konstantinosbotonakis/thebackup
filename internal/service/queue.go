package service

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

	"thebackup/internal/hooks"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

func committing(j job.Job) bool {
	return j.Stage == "applyRouting" || j.Stage == "applyClone" || j.Stage == "applyDatabase" || j.Stage == "applyDBUser" || j.Stage == "applyAccount" || j.Stage == "applyDNS" || j.Stage == "applyCron" || j.Stage == "applySSL" || j.Stage == "applyFTP" || j.Stage == "applyMailbox" || j.Stage == "applyForwarders"
}

// busy also counts programs that still run after a job. A job is large, and
// there are a hundred for each account, so this looks without a copy.
func busy(j *job.Job) bool {
	switch j.State {
	case "Queued", "Retrying", "Running":
		return true
	}
	return len(j.Hooks) > 0 && hooks.AfterPending(*j)
}
func ready(j job.Job, now time.Time) bool { return j.Pending() && !j.Paused && !j.RetryAt.After(now) }
func active(s job.State) bool             { return slices.ContainsFunc(s.Jobs, job.Job.Active) }
func lastFailed(s job.State) bool {
	var last job.Job
	for _, j := range s.Jobs {
		if !j.Active() && j.Finished.After(last.Finished) {
			last = j
		}
	}
	return last.State == "Failed" || last.State == "Partial" || last.State == "Interrupted"
}

func configure(j *job.Job, p plan.QueuePolicy, item plan.BackupPlan) {
	switch j.Action {
	case "backup", "scheduled", "clone":
		j.LimitMinutes = item.Monitor.LimitMinutes
		j.Priority = p.Backup
		if item.Priority != "" {
			j.Priority = item.Priority
		}
		j.RetryLimit = p.Retries
		if j.Action == "clone" || item.NoRetry {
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
		j.Priority = plan.Normal
	}
	if j.RetryLimit > 0 {
		j.DelaySeconds = p.DelaySeconds
		if j.DelaySeconds == 0 {
			j.DelaySeconds = 60
		}
	}
}

func sameWork(j job.Job, other job.Job) bool {
	if j.Capture() {
		return other.Capture() && other.PlanID == j.PlanID
	}
	return j.Action == other.Action && j.PlanID == other.PlanID && j.RouteKind == other.RouteKind && j.Point == other.Point && j.Path == other.Path && j.Parent == other.Parent &&
		j.LockSet == other.LockSet && j.Target == other.Target && j.Folder == other.Folder && j.MessageKey == other.MessageKey
}

// Never evict active jobs or the previews they depend on. Keep 100
// history rows and refuse excess work when every row is reserved.
func enqueue(s *job.State, j job.Job, allowWaiting bool) error {
	reserved := map[string]bool{}
	for _, other := range s.Jobs {
		if other.PinnedRun() {
			reserved[other.ID] = true
		}
		if !other.Active() {
			continue
		}
		if !allowWaiting || sameWork(j, other) {
			return refuse.Busy
		}
		if j.UID != 0 && other.UID == j.UID && other.Pending() {
			return refuse.Busy
		}
		if j.Point != "" && other.State == "Running" && other.Stage == "retention" {
			return refuse.Busy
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
			return refuse.Busy
		}
		jobs = slices.Delete(jobs, i, i+1)
	}
	s.Jobs = append([]job.Job{j}, jobs...)
	return nil
}

// addUpkeep queues the cleanup and the full check that are due. They follow a
// scheduled backup, so an account without a schedule is left alone. Called with
// the tenant lock held, and saved together with the result of the backup.
func (t *Tenant) addUpkeep(s *job.State, now time.Time) {
	if t.retired || t.switching || t.managing {
		return
	}
	for _, action := range s.Upkeep(t.storageRepo().Repo, now) {
		j := job.Job{ID: system.Token(), Action: action, State: "Queued", Created: time.Now()}
		configure(&j, s.QueuePolicy, plan.BackupPlan{})
		// The same work may already wait. Otherwise the next backup asks again.
		if err := enqueue(s, j, true); err != nil && !errors.Is(err, refuse.Busy) {
			log.Printf("%s: cannot queue %s: %v", t.repo.Name, action, err)
		}
	}
}

// activeJob copies the list of jobs and finds one that has not finished.
// Called with the tenant lock held.
func activeJob(s *job.State, id string) (*job.Job, error) {
	i := s.JobIndex(id)
	if i < 0 || !s.Jobs[i].Active() {
		return nil, refuse.Missing
	}
	s.Jobs = slices.Clone(s.Jobs)
	return &s.Jobs[i], nil
}

// cancelJob ends a job. Cancelling a waiting job must not interrupt a
// different operation already running for the account.
func (t *Tenant) cancelJob(s job.State, id string, uid uint32, now time.Time) error {
	j, err := activeJob(&s, id)
	if err != nil {
		return err
	}
	if uid != 0 && !t.ownsJob(uid, *j) {
		return refuse.Denied
	}
	if j.State == "Running" {
		if t.cancel == nil || committing(*j) {
			return refuse.Busy
		}
		t.cancel()
		return nil
	}
	j.State = "Cancelled"
	j.DBUser = nil
	j.Finished = now
	j.Paused = false
	j.RetryAt = time.Time{}
	return t.save(s)
}

// changeWaiting changes a job that has not started.
func (t *Tenant) changeWaiting(s job.State, id string, edit func(*job.Job) error) error {
	j, err := activeJob(&s, id)
	if err != nil {
		return err
	}
	if !j.Pending() {
		return refuse.Busy
	}
	if err = edit(j); err != nil {
		return err
	}
	return t.save(s)
}

// Each 15 minutes spent waiting raises a job one level. Once at high
// priority, the oldest ready job wins, irrespective of its initial class.
func rank(j job.Job, now time.Time) int {
	level := 1
	if j.Priority == plan.High {
		level = 2
	} else if j.Priority == plan.Low {
		level = 0
	}
	since := j.Created
	if j.RetryAt.After(since) {
		since = j.RetryAt
	}
	return min(2, level+max(0, int(now.Sub(since)/(15*time.Minute))))
}

const queuePath = system.DataDir + "/queue.json"

func loadLimits() (plan.QueueLimits, error) {
	var l plan.QueueLimits
	if err := system.Private(queuePath, false); errors.Is(err, os.ErrNotExist) {
		return plan.QueueLimits{Workers: 2, BackupWorkers: 2}, nil
	} else if err != nil {
		return l, err
	}
	f, err := os.Open(queuePath)
	if err != nil {
		return l, err
	}
	defer f.Close()
	if err = system.ReadJSON(f, &l); err != nil || !l.Valid() {
		return l, refuse.Invalid
	}
	return l, nil
}

type queueItem struct {
	Account string
	Job     job.Job
	Slow    bool
	uid     uint32
}
type queueView struct {
	Critical int
	Limits   plan.QueueLimits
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
		if hours <= 0 || state.Off {
			continue
		}
		var latest time.Time
		for _, pt := range state.Points {
			if !pt.Partial && pt.Time.After(latest) && !pt.Time.After(now) {
				latest = pt.Time
			}
		}
		old := func(since time.Time) bool { return now.Sub(since) >= time.Duration(hours)*time.Hour }
		if !old(latest) || t.repo.MissingAccount() || t.suspended(now) || !old(t.resumedAt()) {
			continue
		}
		warnings = append(warnings, queueWarning{name, latest, hours})
	}
	slices.SortFunc(warnings, func(a, b queueWarning) int { return cmp.Compare(a.Account, b.Account) })
	return warnings
}

func queueItems(tenants map[string]*Tenant, now time.Time) []queueItem {
	var rows []queueItem
	for name, t := range tenants {
		state := t.view()
		for i := range state.Jobs {
			// Most entries are history. Do not copy them.
			if !busy(&state.Jobs[i]) {
				continue
			}
			j := state.Jobs[i]
			if j.Pending() && !released(j) {
				j.Stage = "sharedStart"
			}
			if hooks.AfterPending(j) {
				// The operation is finished, but its worker slot is still occupied.
				j.State, j.Stage = "Running", "afterHook"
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
			j.Forward, j.ForwardKinds = nil, job.ForwardGrants{}
			j.DNSUndoHash = ""
			if j.Action != "clone" {
				j.Target = ""
			}
			j.Path, j.Folder, j.Result, j.MessageKey, j.CleanupUser = "", "", "", "", ""
			rows = append(rows, queueItem{Account: name, Job: j, Slow: j.Slow(state.QueuePolicy, now), uid: uid})
		}
	}
	slices.SortFunc(rows, func(a, b queueItem) int {
		x, y := a.Job, b.Job
		order := func(j job.Job) int {
			switch {
			case j.State == "Running":
				return 0
			case j.Paused:
				return 5
			case !ready(j, now):
				return 4
			default:
				return 3 - rank(j, now)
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

func (s *Service) showQueue(context.Context, *call, noInput) (Result, error) {
	critical := s.monitorView(time.Now()).Critical
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	return s.queueReply(critical), nil
}

// queueReply needs the lock of the limits.
func (s *Service) queueReply(critical int) Result {
	tenants, now := s.registry(), time.Now()
	return Result{Queue: &queueView{Critical: critical, Limits: s.limits, Items: queueItems(tenants, now), Warnings: queueWarnings(tenants, now)}}
}

type limitChange struct{ Limits plan.QueueLimits }

func (s *Service) saveLimits(_ context.Context, _ *call, in limitChange) (Result, error) {
	critical := s.monitorView(time.Now()).Critical
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	if !in.Limits.Valid() {
		return Result{}, refuse.Invalid
	}
	if err := system.WriteJSON(queuePath, in.Limits); err != nil {
		return Result{}, err
	}
	s.limits = in.Limits
	s.signal()
	if !in.Limits.Paused {
		s.orphans.signal()
	}
	return s.queueReply(critical), nil
}

// seenPath changes its time with every look at the schedules. After a stop it
// tells which run times passed in between.
const seenPath = system.DataDir + "/schedules-seen"

func markSeen(file string, now time.Time) {
	err := os.Chtimes(file, now, now)
	if errors.Is(err, os.ErrNotExist) {
		var f *os.File
		if f, err = os.OpenFile(file, os.O_CREATE|os.O_WRONLY, 0600); err == nil {
			err = f.Close()
		}
	}
	if err != nil {
		log.Printf("cannot note the last look at the schedules: %v", err)
	}
}

// lastSeen is zero on the first start. Then no run time counts as missed.
func lastSeen(file string) time.Time {
	info, err := os.Stat(file)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

// nextMinute is the start of the next minute. Looking once in every minute of
// the clock finds each run time, also the last one of a day. It adds to now, so
// that waiting for it takes a minute at most even when the clock is set back.
func nextMinute(now time.Time) time.Time {
	return now.Add(now.Truncate(time.Minute).Add(time.Minute).Sub(now))
}

// due keeps the time of the last look until everything owed is in the queue.
func (t *Tenant) due(now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.state
	if _, due := state.Due(now); due {
		return true
	}
	// A run time that came during a backup of the same job follows after it.
	state.Jobs = nil
	if _, waits := state.Due(now); !waits {
		t.state.Seen = now
	}
	return false
}

func (s *Service) work(ctx context.Context) {
	var workers sync.WaitGroup
	defer workers.Wait()
	running := make(map[*Tenant]runningJob)
	var wholeWorker string
	done := make(chan *Tenant, plan.MaxWorkers)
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
		sweep, owed := !now.Before(nextSweep), false
		if sweep {
			s.factors.expire(now)
			nextSweep = nextMinute(now)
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
			if !t.due(now) || t.repo.MissingAccount() || t.suspended(now) {
				continue
			}
			owed = true
			if err := t.scheduleBackup(now); err != nil && !errors.Is(err, refuse.Busy) {
				log.Printf("schedule of %s: %v", t.repo.Name, err)
			}
		}
		// A run that is still owed must survive a restart.
		if sweep && !owed && s.groups.settled.Load() {
			markSeen(seenPath, now)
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
			if _, exists := running[t]; exists || j.Paused || !j.Pending() {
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
			if j.UsesBackupWorker() && captures >= limits.BackupWorkers || !guestMayRun(row.uid, limits.Workers, running) {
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
			running[t] = runningJob{j.UsesBackupWorker(), row.uid}
			used++
			if j.UsesBackupWorker() {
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

func (t *Tenant) checkpoint(j job.Job) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if j.Grant != "" && !t.liveGrant(j) {
		return refuse.Denied
	}
	state := t.state
	i := state.JobIndex(j.ID)
	if i < 0 || state.Jobs[i].State != "Running" {
		return refuse.Denied
	}
	state.Jobs = slices.Clone(state.Jobs)
	state.Jobs[i] = j
	// Consume reviews even if a later undo recreates exactly the same rules.
	if j.Stage == "applyRouting" {
		state.RoutingEpoch = maps.Clone(state.RoutingEpoch)
		if state.RoutingEpoch == nil {
			state.RoutingEpoch = make(map[plan.RouteKind]string)
		}
		state.RoutingEpoch[j.RouteKind] = j.ID
	}
	return t.save(state)
}
