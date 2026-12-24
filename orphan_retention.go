package main

import (
	"context"
	"errors"
	"log"
	"maps"
	"os"
	"slices"
	"sync"
	"time"
)

// Authorizations are local to the reviewed host. They must not be
// reactivated by importing a configuration vault on another server.
const orphanFile = dataDir + "/orphan-retention"

type orphanStatus struct {
	Account, ID, Revision, State string
	Days, Removed                int
	Next, Checked                time.Time `json:",omitzero"`
}
type orphanRule struct {
	orphanStatus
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
	err := readPrivateJSON(file, &b.rules)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || b.rules == nil {
		return orphanUnavailable
	}
	changed := false
	for id, r := range b.rules {
		if r.ID != id || !digest.MatchString(id) || !username.MatchString(r.Account) || !digest.MatchString(r.Revision) || !digest.MatchString(r.Binding) || !digest.MatchString(r.Inventory) || r.Days < 1 || r.Days > 36500 || r.Removed < 0 {
			return orphanUnavailable
		}
		switch r.State {
		case "Running":
			// The previous worker could have finished a forget before losing
			// power. Reconcile from a new preview, never replay the authorization.
			r.State, r.Next, r.Revision = "Interrupted", time.Time{}, token()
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
		return writeJSON(file, b.rules)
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
	err := readPrivateJSON(b.file, &disk)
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
	updated.Revision = token()
	next[r.ID] = updated
	if err := writeJSON(b.file, next); err != nil {
		b.unavailable = true
		return orphanUnavailable
	}
	b.rules = next
	*r = updated
	return nil
}

func (s *Service) orphanAction(ctx context.Context, q Request, uid uint32) (Result, error) {
	var res Result
	if uid != 0 {
		return res, denied
	}
	rules, err := s.orphans.snapshot()
	if err != nil {
		return res, err
	}
	if q.Action == "orphanRules" {
		for _, id := range slices.Sorted(maps.Keys(rules)) {
			res.OrphanRules = append(res.OrphanRules, rules[id].orphanStatus)
		}
		return res, nil
	}
	if !digest.MatchString(q.HistoryID) || !username.MatchString(q.Account) {
		return res, invalid
	}
	rule := rules[q.HistoryID]
	if rule.Revision != q.Reviewed || rule.Account != "" && rule.Account != q.Account {
		return res, orphanChanged
	}
	if rule.State == "Running" {
		return res, busy
	}
	if q.Action == "pauseOrphan" {
		if rule.State != "Scheduled" {
			return res, orphanChanged
		}
		rule.State, rule.Next = "Paused", time.Time{}
		if err = s.orphans.commit(&rule); err != nil {
			return res, err
		}
		return Result{OrphanRules: []orphanStatus{rule.orphanStatus}}, nil
	}
	if q.Action != "previewOrphan" && q.Action != "saveOrphan" {
		return res, invalid
	}
	t := s.registry()[q.Account]
	if t == nil || t.repo.Directory != "" {
		return res, denied
	}
	if !t.beginRead(ctx, q.Action) {
		return res, busy
	}
	scheduled := false
	defer func() {
		<-t.browsing
		if scheduled {
			s.orphans.signal()
		}
	}()
	select {
	case s.reads <- struct{}{}:
		defer func() { <-s.reads }()
	default:
		return res, busy
	}
	read, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	plan, err := s.orphanInventory(read, t, q.HistoryID, rule.Revision, q.OrphanDays)
	if err != nil {
		return res, err
	}
	if q.Action == "previewOrphan" {
		return Result{Orphan: &plan.view}, nil
	}
	if read.Err() != nil || q.lease != nil && !q.lease.live(time.Now()) || q.Approval != plan.view.Approval || q.Confirmation != "EXPIRE "+q.Account+" "+q.HistoryID[:12] {
		return res, orphanChanged
	}
	if plan.view.Next.IsZero() {
		return res, orphanUnsafe
	}
	rule = orphanRule{orphanStatus: orphanStatus{Account: q.Account, ID: q.HistoryID, Revision: rule.Revision, Days: q.OrphanDays, Next: plan.view.Next, State: "Scheduled", Removed: rule.Removed, Checked: rule.Checked}, Binding: plan.source.binding, Inventory: plan.inventory}
	if err = s.orphans.commit(&rule); err != nil {
		return res, err
	}
	scheduled = true
	return Result{OrphanRules: []orphanStatus{rule.orphanStatus}}, nil
}

func (s *Service) expireOrphan(ctx context.Context, rule orphanRule) {
	t := s.registry()[rule.Account]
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
		if !t.beginRead(ctx, "orphan") {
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
	rule.State, rule.Next = "Running", time.Time{}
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
		log.Printf("orphan retention %s: %s, check the selected history in WHM", rule.ID, rule.State)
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
		for _, rule := range rules {
			if ctx.Err() != nil {
				return
			}
			if rule.State != "Scheduled" || time.Now().Before(rule.Next) {
				continue
			}
			s.queueMu.Lock()
			paused := s.limits.Paused
			s.queueMu.Unlock()
			if !paused {
				s.expireOrphan(ctx, rule)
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
