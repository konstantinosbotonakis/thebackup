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
	"sync"
	"time"
)

const activityFile = "activity-retention"

var activityUnavailable = refuse(http.StatusConflict, "History cleanup is paused. Check the activity retention file and restart the service.")
var activityChanged = refuse(http.StatusConflict, "The settings or eligible records changed. Preview the cleanup again.")
var activityInvalid = refuse(http.StatusBadRequest, "Use 0 to 36500 days for activity and alerts, and 0 to 8760 hours for recent jobs.")

// This policy never opens a backup repository. Recent jobs are a filtered
// view of retained activity, not a second copy of the account journal.
type activityPolicy struct {
	Revision                       string
	LogDays, AlertDays, QueueHours int
	Paused                         bool
}

func (p activityPolicy) valid() bool {
	return p.LogDays >= 0 && p.LogDays <= 36500 && p.AlertDays >= 0 && p.AlertDays <= 36500 && p.QueueHours >= 0 && p.QueueHours <= 8760
}
func loadActivity(dir string) (activityPolicy, error) {
	var p activityPolicy
	err := readPrivateJSON(filepath.Join(dir, activityFile), &p)
	if errors.Is(err, os.ErrNotExist) {
		return activityPolicy{QueueHours: 48}, nil
	}
	if err != nil || !p.valid() || !digest.MatchString(p.Revision) {
		return activityPolicy{}, activityInvalid
	}
	return p, nil
}
func importActivity(src, dst string) error {
	p, err := loadActivity(src)
	if err != nil || p.Revision == "" {
		return err
	}
	p.Revision = token()
	p.Paused = p.LogDays > 0 || p.AlertDays > 0
	return writeJSON(filepath.Join(dst, activityFile), p)
}

type cleanupResult struct {
	Checked                               time.Time
	Accounts, Jobs, Runs, Reports, Alerts int
	Protected, Deferred, Failed           int
}
type activityView struct {
	Policy   activityPolicy
	Counts   cleanupResult
	Last     *cleanupResult `json:",omitempty"`
	Approval string         `json:",omitempty"`
}
type activityStore struct {
	mu          sync.Mutex
	policy      activityPolicy
	unavailable bool
	last        *cleanupResult
}

func (s *Service) activityAction(ctx context.Context, q Request, uid uint32) (Result, error) {
	if uid != 0 {
		return Result{}, denied
	}
	a := &s.activity
	if !a.mu.TryLock() {
		return Result{}, busy
	}
	defer a.mu.Unlock()
	if a.unavailable {
		return Result{}, activityUnavailable
	}
	policy := a.policy
	if q.Action != "activityRetention" {
		if q.Activity == nil || !q.Activity.valid() {
			return Result{}, activityInvalid
		}
		if q.Activity.Revision != policy.Revision {
			return Result{}, activityChanged
		}
		policy = *q.Activity
	}
	now := time.Now().UTC()
	preview := s.activityPass(ctx, policy, now, false)
	preview.Last = a.last
	if q.Action != "saveActivityRetention" {
		return Result{Activity: &preview}, nil
	}
	if q.Approval != preview.Approval {
		return Result{}, activityChanged
	}
	if ctx.Err() != nil || q.lease != nil && !q.lease.live(time.Now()) {
		return Result{}, denied
	}
	lock, err := acquire("enrol.lock")
	if err != nil {
		return Result{}, err
	}
	disk, err := loadActivity(configDir)
	if err != nil || disk != a.policy {
		lock.Close()
		return Result{}, activityChanged
	}
	policy.Revision = token()
	err = writeJSON(filepath.Join(configDir, activityFile), policy)
	lock.Close()
	if err != nil {
		return Result{}, err
	}
	a.policy = policy
	result := s.activityPass(ctx, policy, now, true)
	a.last = &result.Counts
	return Result{Activity: &result}, nil
}

// Keep receipts needed for an open operation or unresolved outcome.
// Every other undo, review and download window is at most one day.
func removableJobs(jobs []Job, now, cutoff time.Time) (map[string]bool, int) {
	var expired map[string]bool
	protected := 0
	for i := range jobs {
		j := &jobs[i]
		if j.Finished.IsZero() || j.Finished.After(cutoff) {
			continue
		}
		if !digest.MatchString(j.ID) || !slices.Contains([]string{"Completed", "Cancelled", "Failed", "Interrupted", "Partial", "Review", "Conflict"}, j.State) || j.afterPending() || j.pinnedRun() || j.CleanupUser != "" || j.Unconfirmed || j.Action == "applyFiles" && now.Before(j.Finished.Add(undoLifetime)) {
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
			if expired[j.Parent] && (j.active() || j.afterPending() || j.pinnedRun() || j.Unconfirmed) {
				delete(expired, j.Parent)
				protected++
			}
		}
	}
	return expired, protected
}

func (s *Service) activityPass(ctx context.Context, p activityPolicy, now time.Time, apply bool) activityView {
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
					state.Jobs = slices.DeleteFunc(slices.Clone(state.Jobs), func(j Job) bool { return expired[j.ID] })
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
			next.Recent = slices.DeleteFunc(slices.Clone(next.Recent), func(a monitorIncident) bool {
				if a.Closed.IsZero() || a.Closed.After(cutoff) {
					return false
				}
				if !apply {
					ids = append(ids, reviewDigest(a))
				}
				return true
			})
			n.Alerts = len(m.journal.Recent) - len(next.Recent)
			if apply && n.Alerts > 0 {
				if err := writeJSON(monitorStatus, next); err != nil {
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
		v.Approval = reviewDigest([]any{"activity-retention-v1", p, ids, n.Deferred})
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
	var jobs []GroupJob
	for i, g := range gs.jobs {
		r := g.Report
		if r == nil || r.Time.IsZero() || r.Time.After(cutoff) || current[r.RunID] {
			continue
		}
		n.Reports++
		if !apply {
			ids = append(ids, reviewDigest([]any{g.Plan.ID, r}))
			continue
		}
		if jobs == nil {
			jobs = slices.Clone(gs.jobs)
		}
		jobs[i].Report = nil
		if g.Plan.Monitor.enabled() {
			jobs[i].Report = &GroupReport{Members: r.Members}
		}
	}
	if jobs != nil {
		lock, err := acquire("enrol.lock")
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
			disk, err := loadActivity(configDir)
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
