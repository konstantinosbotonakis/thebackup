package service

import (
	"context"
	"log"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"thebackup/internal/files"
	"thebackup/internal/groups"
	"thebackup/internal/hooks"
	"thebackup/internal/job"
	"thebackup/internal/monitor"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

var activityUnavailable = refuse.New(http.StatusConflict, "History cleanup is paused. Check the activity retention file and restart the service.")
var activityChanged = refuse.New(http.StatusConflict, "The settings or eligible records changed. Preview the cleanup again.")

type cleanupResult struct {
	Checked                               time.Time
	Accounts, Jobs, Runs, Reports, Alerts int
	Protected, Deferred, Failed           int
}
type activityView struct {
	Policy   job.ActivityPolicy
	Counts   cleanupResult
	Last     *cleanupResult `json:",omitempty"`
	Approval string         `json:",omitempty"`
}
type activityStore struct {
	mu          sync.Mutex // One cleanup at a time. It can write a thousand files.
	shown       sync.Mutex // Protects a change of the policy, so that pages need not wait for a cleanup.
	policy      job.ActivityPolicy
	unavailable bool
	last        *cleanupResult
}

func (a *activityStore) queueHours() int {
	a.shown.Lock()
	defer a.shown.Unlock()
	return a.policy.QueueHours
}

type activityInput struct {
	Activity *job.ActivityPolicy
	Approval string
}

// begin locks the settings. Nobody waits for a cleanup that is running.
func (a *activityStore) begin() error {
	if !a.mu.TryLock() {
		return refuse.Busy
	}
	if a.unavailable {
		a.mu.Unlock()
		return activityUnavailable
	}
	return nil
}

func (a *activityStore) proposed(p *job.ActivityPolicy) (job.ActivityPolicy, error) {
	if p == nil || !p.Valid() {
		return job.ActivityPolicy{}, refuse.ActivityInvalid
	}
	if p.Revision != a.policy.Revision {
		return job.ActivityPolicy{}, activityChanged
	}
	return *p, nil
}

func (s *Service) activityPreview(ctx context.Context, policy job.ActivityPolicy, now time.Time) activityView {
	preview := s.activityPass(ctx, policy, now, false)
	preview.Last = s.activity.last
	return preview
}

func (s *Service) showActivityRule(ctx context.Context, _ *call, _ noInput) (Result, error) {
	a := &s.activity
	if err := a.begin(); err != nil {
		return Result{}, err
	}
	defer a.mu.Unlock()
	preview := s.activityPreview(ctx, a.policy, time.Now().UTC())
	return Result{Activity: &preview}, nil
}

func (s *Service) previewActivityRule(ctx context.Context, _ *call, in activityInput) (Result, error) {
	a := &s.activity
	if err := a.begin(); err != nil {
		return Result{}, err
	}
	defer a.mu.Unlock()
	policy, err := a.proposed(in.Activity)
	if err != nil {
		return Result{}, err
	}
	preview := s.activityPreview(ctx, policy, time.Now().UTC())
	return Result{Activity: &preview}, nil
}

func (s *Service) saveActivityRule(ctx context.Context, c *call, in activityInput) (Result, error) {
	a := &s.activity
	if err := a.begin(); err != nil {
		return Result{}, err
	}
	defer a.mu.Unlock()
	policy, err := a.proposed(in.Activity)
	if err != nil {
		return Result{}, err
	}
	now := time.Now().UTC()
	if in.Approval != s.activityPreview(ctx, policy, now).Approval {
		return Result{}, activityChanged
	}
	if ctx.Err() != nil || c.ended() {
		return Result{}, refuse.Denied
	}
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return Result{}, err
	}
	disk, err := job.LoadActivity(system.ConfigDir)
	if err != nil || disk != a.policy {
		lock.Close()
		return Result{}, activityChanged
	}
	policy.Revision = system.Token()
	err = system.WriteJSON(filepath.Join(system.ConfigDir, job.ActivityFile), policy)
	lock.Close()
	if err != nil {
		return Result{}, err
	}
	a.shown.Lock()
	a.policy = policy
	a.shown.Unlock()
	result := s.activityPass(ctx, policy, now, true)
	a.last = &result.Counts
	return Result{Activity: &result}, nil
}

// Keep receipts needed for an open operation or unresolved outcome.
// Every other undo, review and download window is at most one day.
func removableJobs(jobs []job.Job, now, cutoff time.Time) (map[string]bool, int) {
	var expired map[string]bool
	protected := 0
	for i := range jobs {
		j := &jobs[i]
		if j.Finished.IsZero() || j.Finished.After(cutoff) {
			continue
		}
		if !system.Digest.MatchString(j.ID) || !slices.Contains([]string{"Completed", "Cancelled", "Failed", "Interrupted", "Partial", "Review", "Conflict"}, j.State) || hooks.AfterPending(*j) || j.PinnedRun() || j.CleanupUser != "" || j.Unconfirmed || j.Action == "applyFiles" && now.Before(j.Finished.Add(files.UndoLifetime)) {
			protected++
			continue
		}
		if expired == nil {
			expired = map[string]bool{}
		}
		expired[j.ID] = true
	}
	if len(expired) > 0 {
		seen := make(map[string]bool, len(expired))
		for i := range jobs {
			j := &jobs[i]
			if expired[j.ID] {
				if seen[j.ID] {
					delete(expired, j.ID)
					protected++
				}
				seen[j.ID] = true
			}
			if expired[j.Parent] && (j.Active() || hooks.AfterPending(*j) || j.PinnedRun() || j.Unconfirmed) {
				delete(expired, j.Parent)
				protected++
			}
		}
	}
	return expired, protected
}

func (s *Service) activityPass(ctx context.Context, p job.ActivityPolicy, now time.Time, apply bool) activityView {
	v := activityView{Policy: p, Counts: cleanupResult{Checked: now}}
	n := &v.Counts
	var ids []string
	if p.LogDays > 0 && !p.Paused {
		cutoff := now.AddDate(0, 0, -p.LogDays)
		tenants := s.registry()
		for _, name := range slices.Sorted(maps.Keys(tenants)) {
			if ctx.Err() != nil {
				n.Deferred++
				return v
			}
			t := tenants[name]
			if t.repo.Held != nil {
				continue
			}
			t.mu.Lock()
			state := t.state
			expired, protected := removableJobs(state.Jobs, now, cutoff)
			n.Protected += protected
			if len(expired) > 0 {
				switch {
				case t.retired || t.managing || t.switching:
					n.Deferred++
				case !apply:
					for _, id := range slices.Sorted(maps.Keys(expired)) {
						ids = append(ids, t.repo.ID+id)
					}
					n.Accounts++
					n.Jobs += len(expired)
				default:
					state.Jobs = slices.DeleteFunc(slices.Clone(state.Jobs), func(j job.Job) bool { return expired[j.ID] })
					if err := t.save(state); err != nil {
						n.Failed++
					} else {
						n.Accounts++
						n.Jobs += len(expired)
					}
				}
			}
			t.mu.Unlock()
		}
		b := &s.runs
		b.mu.Lock()
		rows := slices.DeleteFunc(slices.Clone(b.items), func(r groupRun) bool {
			if r.Phase != "Done" || r.Finished.IsZero() || r.Finished.After(cutoff) {
				return false
			}
			if r.hasSchedule() {
				n.Protected++
				return false
			}
			if !apply {
				ids = append(ids, r.ID)
			}
			return true
		})
		n.Runs = len(b.items) - len(rows)
		if apply && n.Runs > 0 && b.publish(rows) != nil {
			n.Runs = 0
			n.Failed++
			rows = b.items
		}
		b.mu.Unlock()
		ids = s.groups.clearOldReports(cutoff, rows, apply, n, ids)
	}
	if p.AlertDays > 0 && !p.Paused {
		cutoff := now.AddDate(0, 0, -p.AlertDays)
		m := &s.monitors
		m.mu.Lock()
		// Delivery publishes a previously reserved journal when sendmail
		// returns. Never race that write or disturb open incident deduplication.
		if m.unavailable || m.sending || m.writeFailed {
			n.Deferred++
		} else {
			next := m.journal
			next.Recent = slices.DeleteFunc(slices.Clone(next.Recent), func(a monitor.Incident) bool {
				if a.Closed.IsZero() || a.Closed.After(cutoff) {
					return false
				}
				if !apply {
					ids = append(ids, system.ReviewDigest(a))
				}
				return true
			})
			n.Alerts = len(m.journal.Recent) - len(next.Recent)
			if apply && n.Alerts > 0 {
				if err := system.WriteJSON(monitor.Status, next); err != nil {
					n.Alerts = 0
					n.Failed++
				} else {
					m.journal = next
				}
			}
		}
		m.mu.Unlock()
	}
	if !apply {
		v.Approval = system.ReviewDigest([]any{"activity-retention-v1", p, ids, n.Deferred})
	}
	return v
}

// Group monitors need the last evaluated membership even after the
// operator-facing report expires. Never invalidate the job or its timers.
func (gs *groupStore) clearOldReports(cutoff time.Time, keep []groupRun, apply bool, n *cleanupResult, ids []string) []string {
	gs.mu.Lock()
	defer gs.mu.Unlock()
	current := make(map[string]bool, len(keep))
	for _, r := range keep {
		current[r.ID] = true
	}
	var jobs []groups.GroupJob
	for i, g := range gs.jobs {
		r := g.Report
		if r == nil || r.Time.IsZero() || r.Time.After(cutoff) || current[r.RunID] {
			continue
		}
		n.Reports++
		if !apply {
			ids = append(ids, system.ReviewDigest([]any{g.Plan.ID, r}))
			continue
		}
		if jobs == nil {
			jobs = slices.Clone(gs.jobs)
		}
		jobs[i].Report = nil
		if monitor.Enabled(g.Plan.Monitor) {
			jobs[i].Report = &groups.GroupReport{Members: r.Members}
		}
	}
	if jobs != nil {
		lock, err := system.Acquire("enrol.lock")
		if err != nil {
			n.Reports = 0
			n.Deferred++
			return ids
		}
		defer lock.Close()
		if err = gs.publish(jobs); err != nil {
			n.Failed++
			n.Reports = 0
		}
	}
	return ids
}

func (s *Service) activityLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	a := &s.activity
	for ctx.Err() == nil {
		a.mu.Lock()
		p := a.policy
		if !p.Paused && (p.LogDays > 0 || p.AlertDays > 0) {
			disk, err := job.LoadActivity(system.ConfigDir)
			if err != nil || disk != p {
				log.Print("activity cleanup skipped: review retention settings and restart the service")
			} else {
				result := s.activityPass(ctx, p, time.Now().UTC(), true)
				a.last = &result.Counts
				if result.Counts.Failed > 0 {
					log.Print("some activity records could not be retired")
				}
			}
		}
		a.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
