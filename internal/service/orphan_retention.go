package service

import (
	"context"
	"errors"
	"log"
	"maps"
	"os"
	"slices"
	"sync"
	"time"

	"thebackup/internal/history"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

// Authorizations are local to the reviewed host. They must not be
// reactivated by importing a configuration vault on another server.
const orphanFile = system.DataDir + "/orphan-retention"

type orphanRule struct {
	history.OrphanStatus
	Binding, Inventory string
}
type orphanStore struct {
	mu          sync.Mutex
	file        string
	rules       map[string]orphanRule
	unavailable bool
	wake        chan struct{}
}

func (b *orphanStore) open(file string) error {
	b.file = file
	b.wake = make(chan struct{}, 1)
	b.rules = map[string]orphanRule{}
	err := system.ReadPrivateJSON(file, &b.rules)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || b.rules == nil {
		return orphanUnavailable
	}
	changed := false
	for id, r := range b.rules {
		if r.ID != id || !system.Digest.MatchString(id) || !system.Username.MatchString(r.Account) || !system.Digest.MatchString(r.Revision) || !system.Digest.MatchString(r.Binding) || !system.Digest.MatchString(r.Inventory) || r.Days < 0 || r.Days > 36500 || r.Removed < 0 {
			return orphanUnavailable
		}
		switch r.State {
		case "Running":
			// The previous worker could have finished a forget before losing
			// power. Reconcile from a new preview, never replay the authorization.
			r.State, r.Next, r.Revision = "Interrupted", time.Time{}, system.Token()
			r.Problem = orphanProblem(nil)
			b.rules[id] = r
			changed = true
		case "Scheduled":
			if r.Next.IsZero() {
				return orphanUnavailable
			}
		case "Paused", "Complete", "Interrupted", "Blocked", "Review":
			if !r.Next.IsZero() {
				return orphanUnavailable
			}
		default:
			return orphanUnavailable
		}
	}
	if changed {
		return system.WriteJSON(file, b.rules)
	}
	return nil
}

func (b *orphanStore) signal() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// An operator may have removed or changed the file to stop a schedule.
// Never restore a stale authorization from the daemon's in-memory copy.
func (b *orphanStore) unchanged() bool {
	var disk map[string]orphanRule
	err := system.ReadPrivateJSON(b.file, &disk)
	return errors.Is(err, os.ErrNotExist) && len(b.rules) == 0 || err == nil && disk != nil && maps.Equal(disk, b.rules)
}

func (b *orphanStore) running(rule *orphanRule) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	current := b.rules[rule.ID]
	return !b.unavailable && current.State == "Running" && current.Revision == rule.Revision && b.unchanged()
}

func (b *orphanStore) snapshot() (map[string]orphanRule, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unavailable {
		return nil, orphanUnavailable
	}
	return b.rules, nil
}

// Every transition replaces its revision. Concurrent previews cannot
// overwrite a pause, a worker claim or an earlier completed selection.
func (b *orphanStore) commit(r *orphanRule) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unavailable || !b.unchanged() {
		b.unavailable = true
		return orphanUnavailable
	}
	if b.rules[r.ID].Revision != r.Revision {
		return orphanChanged
	}
	next := maps.Clone(b.rules)
	updated := *r
	updated.Revision = system.Token()
	next[r.ID] = updated
	if err := system.WriteJSON(b.file, next); err != nil {
		b.unavailable = true
		return orphanUnavailable
	}
	b.rules = next
	*r = updated
	return nil
}

func (s *Service) showOrphanRules(context.Context, *call, noInput) (Result, error) {
	rules, err := s.orphans.snapshot()
	if err != nil {
		return Result{}, err
	}
	var res Result
	for _, id := range slices.Sorted(maps.Keys(rules)) {
		res.OrphanRules = append(res.OrphanRules, rules[id].OrphanStatus)
	}
	return res, nil
}

// orphanName is one earlier history of an account, as the caller last saw it.
type orphanName struct{ HistoryID, Reviewed string }

// idleRule finds the rule of a history while nothing is removed from it.
func (s *Service) idleRule(name string, in orphanName) (orphanRule, error) {
	rules, err := s.orphans.snapshot()
	if err != nil {
		return orphanRule{}, err
	}
	if !system.Digest.MatchString(in.HistoryID) || !system.Username.MatchString(name) {
		return orphanRule{}, refuse.Invalid
	}
	rule := rules[in.HistoryID]
	if rule.Revision != in.Reviewed || rule.Account != "" && rule.Account != name {
		return rule, orphanChanged
	}
	if rule.State == "Running" {
		return rule, refuse.Busy
	}
	return rule, nil
}

func (s *Service) pauseOrphan(_ context.Context, c *call, in orphanName) (Result, error) {
	rule, err := s.idleRule(c.account, in)
	if err != nil {
		return Result{}, err
	}
	if rule.State != "Scheduled" || rule.Days == 0 {
		return Result{}, orphanChanged
	}
	rule.State, rule.Next = "Paused", time.Time{}
	if err = s.orphans.commit(&rule); err != nil {
		return Result{}, err
	}
	return Result{OrphanRules: []history.OrphanStatus{rule.OrphanStatus}}, nil
}

type orphanInput struct {
	HistoryID, Reviewed, Approval, Confirmation string
	OrphanDays                                  int
}

func (s *Service) planOrphan(ctx context.Context, name string, in orphanInput) (orphanRule, orphanPlan, error) {
	rule, err := s.idleRule(name, orphanName{in.HistoryID, in.Reviewed})
	if err != nil {
		return rule, orphanPlan{}, err
	}
	t := s.registry()[name]
	if t == nil || t.repo.Directory != "" {
		return rule, orphanPlan{}, refuse.Denied
	}
	if in.OrphanDays < 1 {
		return rule, orphanPlan{}, refuse.Invalid
	}
	plan, err := s.reviewOrphan(ctx, t, in.HistoryID, rule.Revision, in.OrphanDays)
	return rule, plan, err
}

func (s *Service) previewOrphan(ctx context.Context, c *call, in orphanInput) (Result, error) {
	_, plan, err := s.planOrphan(ctx, c.account, in)
	return Result{Orphan: &plan.view}, err
}

func (s *Service) saveOrphan(ctx context.Context, c *call, in orphanInput) (Result, error) {
	rule, plan, err := s.planOrphan(ctx, c.account, in)
	if err != nil {
		return Result{}, err
	}
	if ctx.Err() != nil || c.ended() || in.Approval != plan.view.Approval || in.Confirmation != "EXPIRE "+c.account+" "+in.HistoryID[:12] {
		return Result{}, orphanChanged
	}
	if plan.view.Next.IsZero() {
		return Result{}, orphanUnsafe
	}
	rule = plan.schedule(rule)
	if err = s.orphans.commit(&rule); err != nil {
		return Result{}, err
	}
	s.orphans.signal()
	return Result{OrphanRules: []history.OrphanStatus{rule.OrphanStatus}}, nil
}

func (s *Service) expireOrphan(ctx context.Context, rule orphanRule) {
	t := s.registry()[rule.Account]
	if s.damaged[rule.Account] {
		return
	}
	if t == nil {
		rule.State, rule.Next = "Blocked", time.Time{}
		if err := s.orphans.commit(&rule); err != nil {
			log.Print("cannot suspend missing history policy")
		}
		return
	}
	// A disconnected primary needs exclusive access. An archived generation
	// only reserves its own ID so the replacement customer can still work.
	primary := t.repo.ID == rule.ID
	if primary {
		if !t.startRead() {
			return
		}
		defer func() { <-t.browsing }()
	}
	t.mu.Lock()
	if t.retired || t.switching || t.managing || t.orphanID != "" || !primary && len(t.browsing) != 0 || t.cancel != nil || historyBusy(t.state) {
		t.mu.Unlock()
		return
	}
	t.orphanID = rule.ID
	if primary {
		t.switching, t.managing = true, true
	}
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		t.orphanID = ""
		if primary {
			t.switching, t.managing = false, false
		}
		t.mu.Unlock()
		s.signal()
	}()
	rule.State, rule.Next, rule.Problem = "Running", time.Time{}, ""
	if err := s.orphans.commit(&rule); err != nil {
		return
	}
	run, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	changed := false
	plan, err := s.orphanInventory(run, t, rule.ID, rule.Revision, rule.Days)
	if err == nil && (plan.inventory != rule.Inventory || plan.source.binding != rule.Binding) {
		err = orphanChanged
	}
	if err == nil {
		err = s.removeOrphans(run, t, &rule, plan, &changed)
	}
	rule.Checked = time.Now().UTC()
	if err != nil {
		rule.State, rule.Next = "Blocked", time.Time{}
		if changed {
			rule.State = "Review"
		}
		rule.Problem = orphanProblem(err)
		log.Printf("orphan retention %s: %s, check the selected history in WHM: %v", rule.ID, rule.State, err)
	}
	if err = s.orphans.commit(&rule); err != nil {
		log.Print("orphan retention receipt could not be committed")
	}
}

func (s *Service) orphanLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		rules, err := s.orphans.snapshot()
		if err != nil {
			return
		}
		steady := s.clockSteady()
		for _, rule := range rules {
			if ctx.Err() != nil {
				return
			}
			if rule.State != "Scheduled" || time.Now().Before(rule.Next) || rule.Days != 0 && !steady {
				continue
			}
			s.queueMu.Lock()
			paused := s.limits.Paused
			s.queueMu.Unlock()
			if !paused {
				s.expireOrphan(ctx, rule)
				s.deleted.signal()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.orphans.wake:
		}
	}
}
