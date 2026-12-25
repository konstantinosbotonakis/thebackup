package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const conditionsFile = "restore-conditions"
const maxConditions = 24
const conditionLifetime = 10 * time.Minute

var conditionsChanged = refuse(http.StatusConflict, "Restore conditions changed or the review expired. Review the restore again.")
var staleConditions = refuse(http.StatusConflict, "Another administrator changed the restore conditions. Reload them before saving.")
var invalidCondition = refuse(http.StatusBadRequest, "Enter distinct plain text of 1 to 1,000 characters for each condition. The server allows up to 24 conditions.")

type restoreCondition struct {
	ID, Text string
	Disabled bool
}
type conditionPolicy struct {
	Revision string
	Items    []restoreCondition
}
type conditionStore struct {
	mu     sync.RWMutex
	policy conditionPolicy
}

func (p conditionPolicy) valid() bool {
	if !digest.MatchString(p.Revision) || p.Items == nil || len(p.Items) > maxConditions {
		return false
	}
	for i, item := range p.Items {
		s := item.Text
		if !digest.MatchString(item.ID) || s == "" || strings.TrimSpace(s) != s || utf8.RuneCountInString(s) > 1000 || strings.IndexFunc(s, func(r rune) bool {
			return r == utf8.RuneError || r != '\n' && unicode.IsControl(r) || unicode.In(r, unicode.Cf)
		}) >= 0 {
			return false
		}
		for _, prev := range p.Items[:i] {
			if item.ID == prev.ID || strings.EqualFold(s, prev.Text) {
				return false
			}
		}
	}
	return true
}

func loadConditions(dir string) (conditionPolicy, error) {
	var p conditionPolicy
	path := filepath.Join(dir, conditionsFile)
	if err := private(path, false); errors.Is(err, os.ErrNotExist) {
		return p, nil
	} else if err != nil {
		return p, err
	}
	f, err := os.Open(path)
	if err != nil {
		return p, err
	}
	defer f.Close()
	if readJSON(f, &p) != nil || !p.valid() {
		return conditionPolicy{}, invalid
	}
	return p, nil
}

func (p conditionPolicy) change(q Request) (conditionPolicy, error) {
	if q.Approval != p.Revision {
		return p, staleConditions
	}
	if (q.Action != "saveCondition" && q.Action != "removeCondition") || q.Condition == nil {
		return p, invalid
	}
	item := *q.Condition
	item.Text = strings.TrimSpace(strings.ReplaceAll(item.Text, "\r\n", "\n"))
	next := conditionPolicy{Revision: token(), Items: slices.Clone(p.Items)}
	pos := slices.IndexFunc(p.Items, func(v restoreCondition) bool { return v.ID == item.ID })
	switch {
	case q.Action == "removeCondition":
		if pos < 0 {
			return p, missing
		}
		next.Items = slices.Delete(next.Items, pos, pos+1)
	case item.ID == "":
		item.ID = token()
		next.Items = append(next.Items, item)
	case pos >= 0:
		next.Items[pos] = item
	default:
		return p, missing
	}
	if !next.valid() {
		return p, invalidCondition
	}
	return next, nil
}

func (s *conditionStore) snapshot() conditionPolicy {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.policy
}

type conditionView struct {
	conditionPolicy
	ActiveVersion string
}

func (p conditionPolicy) view() Result {
	v := conditionView{conditionPolicy: p}
	if items := p.active(); len(items) > 0 {
		v.ActiveVersion = reviewDigest(items)
	}
	return Result{Conditions: &v}
}

func (s *conditionStore) manage(q Request, uid uint32) (Result, error) {
	if uid != 0 {
		return Result{}, denied
	}
	if q.Action == "restoreConditions" {
		return s.snapshot().view(), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := s.policy.change(q)
	if err != nil {
		return Result{}, err
	}
	// Serialize config publication with the vault's hard-linked view.
	lock, err := acquire("enrol.lock")
	if err != nil {
		return Result{}, err
	}
	defer lock.Close()
	if err = writeJSON(filepath.Join(configDir, conditionsFile), next); err != nil {
		return Result{}, err
	}
	s.policy = next
	return next.view(), nil
}

func (p conditionPolicy) active() []restoreCondition {
	return slices.DeleteFunc(slices.Clone(p.Items), func(c restoreCondition) bool { return c.Disabled })
}

// Disabled drafts and editor revisions never enter the user-facing review.
type conditionReview struct {
	Ticket  string
	Expires time.Time
	Items   []restoreCondition
}

func (c *conditionReview) Error() string { return "Review and accept every restore condition." }

type conditionAcceptance struct {
	Ticket   string
	Accepted []string
}
type conditionTicket struct {
	uid     uint32
	binding string
	expires time.Time
}
type conditionReceipt struct {
	Version, Role string
	Count         int
}

func (j Job) restore() bool {
	return j.Action == "copy" || j.Action == "applyFiles" || strings.HasPrefix(j.Action, "restore") || strings.HasPrefix(j.Action, "undo")
}

func (t *Tenant) activeConditions() []restoreCondition {
	if t.conditions == nil {
		return nil
	}
	return t.conditions.snapshot().active()
}

// Called with the tenant lock after authorization and all action-specific
// checks. Bind a short-lived, single-use review to the entire request.
func (t *Tenant) acceptConditions(j *Job, q Request, role string, now time.Time) error {
	if !j.restore() {
		return nil
	}
	items := t.activeConditions()
	if len(items) == 0 {
		if q.Acceptance != nil {
			return conditionsChanged
		}
		return nil
	}
	approval := q.Acceptance
	q.Acceptance = nil
	version := reviewDigest(items)
	binding := reviewDigest([]any{t.repo.ID, t.repo.Identity, j.UID, j.Grant, role, version, q})
	if approval != nil {
		ticket, ok := t.tickets[approval.Ticket]
		if !ok || ticket.binding != binding || !now.Before(ticket.expires) || len(approval.Accepted) != len(items) {
			return conditionsChanged
		}
		for i, item := range items {
			if approval.Accepted[i] != item.ID {
				return conditionsChanged
			}
		}
		delete(t.tickets, approval.Ticket)
		j.Conditions = &conditionReceipt{version, role, len(items)}
		return nil
	}
	if t.tickets == nil {
		t.tickets = make(map[string]conditionTicket)
	}
	var oldest string
	count := 0
	for id, v := range t.tickets {
		if !now.Before(v.expires) {
			delete(t.tickets, id)
			continue
		}
		if v.uid == j.UID {
			count++
			if oldest == "" || v.expires.Before(t.tickets[oldest].expires) {
				oldest = id
			}
		}
	}
	if count >= 16 {
		delete(t.tickets, oldest)
	}
	review := &conditionReview{token(), now.Add(conditionLifetime), items}
	t.tickets[review.Ticket] = conditionTicket{j.UID, binding, review.Expires}
	return review
}

// Policy changes invalidate queued approvals, including restores queued
// before the first condition existed. Never interrupt a running mutation.
func (t *Tenant) checkConditions(j Job) error {
	if !j.restore() {
		return nil
	}
	items := t.activeConditions()
	if len(items) == 0 && j.Conditions == nil {
		return nil
	}
	if j.Conditions == nil || j.Conditions.Count != len(items) || j.Conditions.Version != reviewDigest(items) {
		return conditionsChanged
	}
	return nil
}

// The separate, root-only disaster recovery command has no panel
// session. Show the exact text with an account and source-specific digest.
func (r Repository) checkOfflineConditions(id, accepted string, show bool) error {
	p, err := loadConditions(configDir)
	if err != nil {
		return err
	}
	items := p.active()
	if len(items) == 0 {
		if accepted != "" {
			return conditionsChanged
		}
		return nil
	}
	version := reviewDigest([]any{"restore-missing", r.ID, r.Identity, r.Repo, id, items})
	if accepted == version {
		return nil
	}
	if show {
		if err = json.NewEncoder(os.Stdout).Encode(struct {
			Account, Point string
			Items          []restoreCondition
			Approval       string
		}{r.Name, id, items, version}); err != nil {
			return err
		}
		return errors.New("Review each condition. To accept all, append --accept-conditions followed by the Approval value.")
	}
	return conditionsChanged
}
