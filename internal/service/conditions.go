package service

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"thebackup/internal/access"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

type conditionStore struct {
	mu     sync.RWMutex
	policy access.ConditionPolicy
}

func change(p access.ConditionPolicy, q Request) (access.ConditionPolicy, error) {
	if q.Approval != p.Revision {
		return p, access.StaleConditions
	}
	if (q.Action != "saveCondition" && q.Action != "removeCondition") || q.Condition == nil {
		return p, refuse.Invalid
	}
	item := *q.Condition
	item.Text = strings.TrimSpace(strings.ReplaceAll(item.Text, "\r\n", "\n"))
	next := access.ConditionPolicy{Revision: system.Token(), Items: slices.Clone(p.Items)}
	pos := slices.IndexFunc(p.Items, func(v access.RestoreCondition) bool { return v.ID == item.ID })
	switch {
	case q.Action == "removeCondition":
		if pos < 0 {
			return p, refuse.Missing
		}
		next.Items = slices.Delete(next.Items, pos, pos+1)
	case item.ID == "":
		item.ID = system.Token()
		next.Items = append(next.Items, item)
	case pos >= 0:
		next.Items[pos] = item
	default:
		return p, refuse.Missing
	}
	if !next.Valid() {
		return p, access.InvalidCondition
	}
	return next, nil
}

func (s *conditionStore) snapshot() access.ConditionPolicy {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.policy
}

func view(p access.ConditionPolicy) Result {
	v := access.ConditionView{ConditionPolicy: p}
	if items := p.Active(); len(items) > 0 {
		v.ActiveVersion = system.ReviewDigest(items)
	}
	return Result{Conditions: &v}
}

func (s *conditionStore) manage(q Request, uid uint32) (Result, error) {
	if uid != 0 {
		return Result{}, refuse.Denied
	}
	if q.Action == "restoreConditions" {
		return view(s.snapshot()), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := change(s.policy, q)
	if err != nil {
		return Result{}, err
	}
	// Serialize config publication with the vault's hard-linked view.
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return Result{}, err
	}
	defer lock.Close()
	if err = system.WriteJSON(filepath.Join(system.ConfigDir, access.ConditionsFile), next); err != nil {
		return Result{}, err
	}
	s.policy = next
	return view(next), nil
}

func (t *Tenant) activeConditions() []access.RestoreCondition {
	if t.conditions == nil {
		return nil
	}
	return t.conditions.snapshot().Active()
}

// Called with the tenant lock after authorization and all action-specific
// checks. Bind a short-lived, single-use review to everything that the caller
// asked for.
func (t *Tenant) acceptConditions(c *call, j *job.Job, input any, now time.Time) error {
	if !access.Restore(*j) {
		return nil
	}
	items := t.activeConditions()
	if len(items) == 0 {
		if c.common.Acceptance != nil {
			return access.ConditionsChanged
		}
		return nil
	}
	approval := c.common.Acceptance
	version := system.ReviewDigest(items)
	binding := system.ReviewDigest([]any{t.repo.ID, t.repo.Identity, j.UID, j.Grant, c.role, version, c.action, c.account, c.common.Enqueue, input})
	if approval != nil {
		ticket, ok := t.tickets[approval.Ticket]
		if !ok || ticket.Binding != binding || !now.Before(ticket.Expires) || len(approval.Accepted) != len(items) {
			return access.ConditionsChanged
		}
		for i, item := range items {
			if approval.Accepted[i] != item.ID {
				return access.ConditionsChanged
			}
		}
		delete(t.tickets, approval.Ticket)
		j.Conditions = &job.ConditionReceipt{Version: version, Role: c.role, Count: len(items)}
		return nil
	}
	if t.tickets == nil {
		t.tickets = make(map[string]access.ConditionTicket)
	}
	var oldest string
	count := 0
	for id, v := range t.tickets {
		if !now.Before(v.Expires) {
			delete(t.tickets, id)
			continue
		}
		if v.UID == j.UID {
			count++
			if oldest == "" || v.Expires.Before(t.tickets[oldest].Expires) {
				oldest = id
			}
		}
	}
	if count >= 16 {
		delete(t.tickets, oldest)
	}
	review := &access.ConditionReview{Ticket: system.Token(), Expires: now.Add(access.ConditionLifetime), Items: items}
	t.tickets[review.Ticket] = access.ConditionTicket{UID: j.UID, Binding: binding, Expires: review.Expires}
	return review
}

// Policy changes invalidate queued approvals, including restores queued
// before the first condition existed. Never interrupt a running mutation.
func (t *Tenant) checkConditions(j job.Job) error {
	if !access.Restore(j) {
		return nil
	}
	items := t.activeConditions()
	if len(items) == 0 && j.Conditions == nil {
		return nil
	}
	if j.Conditions == nil || j.Conditions.Count != len(items) || j.Conditions.Version != system.ReviewDigest(items) {
		return access.ConditionsChanged
	}
	return nil
}
