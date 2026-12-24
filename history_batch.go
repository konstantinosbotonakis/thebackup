package main

import (
	"context"
	"slices"
	"strconv"
	"time"
)

// A review is bound to the named generation and the live cPanel identity.
// Holding a selection never authorizes activation. Existing creation or
// transfer journals need the individual review with the cPanel report.
const maxReassign = 64

type historyChoice struct {
	Account, ID, Approval        string
	Latest, Rebind, OwnerChecked bool `json:",omitempty"`
}

type historyRow struct {
	Account     string
	View        *historyView     `json:",omitempty"`
	Recent      string           `json:",omitempty"`
	Recovery    *recoverySummary `json:",omitempty"`
	Issue       string           `json:",omitempty"`
	VerifyOwner bool             `json:",omitempty"`
	Activated   bool             `json:",omitempty"`
}

func (s *Service) historyCandidate(name string) historyRow {
	row := historyRow{Account: name}
	t := s.registry()[name]
	if t == nil || t.repo.Directory != "" {
		row.Issue = "This hosting account is unavailable."
		return row
	}
	t.mu.Lock()
	state := t.state
	blocked := t.retired || t.managing || t.orphanID != "" || t.cancel != nil || len(t.browsing) != 0
	t.mu.Unlock()
	a := t.storageRepo().Account
	v, err := historySummary(a, state)
	switch {
	case err != nil:
		row.Issue = "Could not confirm the cPanel identity."
	case v.Missing:
		row.Issue = "Recreate this account in Recovery review first."
	case v.Suspended:
		row.Issue = "The cPanel account is suspended."
	case a.Held != nil && len(state.Jobs) > 0:
		row.Issue = "Review the account transfer individually."
	case blocked || v.Busy:
		row.Issue = "Work is in progress. Try again when it finishes."
	default:
		if a.Held != nil {
			v.Entries[0].Select = reviewDigest([]string{"keep-held", v.Revision, a.ID})
		}
		if !slices.ContainsFunc(v.Entries, func(e historyIdentity) bool { return e.Select != "" }) {
			row.Issue = "No other history is available."
		} else {
			row.View = &v
		}
	}
	return row
}

// Never infer ownership from a date. Only offer a recency choice when all
// primaries could be read and one selectable generation is strictly newest.
func newestHistory(entries []historyIdentity) string {
	var latest time.Time
	var id string
	for _, e := range entries {
		if e.Count < 0 || e.Count > 0 && e.Latest.IsZero() {
			return ""
		}
		if e.Count == 0 {
			continue
		}
		switch {
		case e.Latest.After(latest):
			latest, id = e.Latest, e.ID
			if e.Select == "" {
				id = ""
			}
		case e.Latest.Equal(latest):
			id = ""
		}
	}
	return id
}

func (s *Service) historyDates(ctx context.Context, row historyRow) (historyRow, error) {
	if row.View == nil {
		return row, accountChanged
	}
	v := *row.View
	v.Entries = slices.Clone(v.Entries)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	t := s.registry()[row.Account]
	for i, e := range v.Entries {
		res, _, _, err := s.historyRead(ctx, t, Request{Action: "historyPoints", Account: row.Account, HistoryID: e.ID, Approval: v.Revision}, 0)
		if err != nil {
			return row, err
		}
		v.Entries[i].Count = len(res.HistoryPoints)
		v.Entries[i].Latest = time.Time{}
		if len(res.HistoryPoints) > 0 {
			v.Entries[i].Latest = res.HistoryPoints[0].Time
		}
	}
	row.View = &v
	row.Recent = newestHistory(v.Entries)
	return row, nil
}

func (s *Service) heldReview(c historyChoice) (recoverySummary, error) {
	t := s.registry()[c.Account]
	if t == nil || t.repo.ID != c.ID || t.repo.Held == nil || t.repo.Directory != "" || len(t.view().Jobs) != 0 {
		return recoverySummary{}, accountChanged
	}
	info, _ := t.storageRepo().reviewRecovery()
	if !info.Ready {
		return recoverySummary{}, accountChanged
	}
	return info, nil
}
func (r recoverySummary) needsOwnerCheck() bool {
	return r.IdentityChanged || r.Origin != nil || r.PreviousDomain != "" && r.PreviousDomain != r.Domain
}

func (s *Service) checkChoice(c historyChoice, activate bool) error {
	if activate {
		info, err := s.heldReview(c)
		if err != nil || info.Approval != c.Approval || c.Latest || c.Rebind != info.IdentityChanged || info.needsOwnerCheck() && !c.OwnerChecked {
			return ownershipChanged
		}
		return nil
	}
	row := s.historyCandidate(c.Account)
	if row.View == nil || c.Rebind || c.OwnerChecked || !slices.ContainsFunc(row.View.Entries, func(e historyIdentity) bool { return e.ID == c.ID && e.Select == c.Approval && e.Select != "" }) {
		return accountChanged
	}
	return nil
}

func (s *Service) holdChoice(ctx context.Context, c historyChoice) (recoverySummary, error) {
	row := s.historyCandidate(c.Account)
	if row.View == nil {
		return recoverySummary{}, accountChanged
	}
	if c.Latest {
		verified, err := s.historyDates(ctx, row)
		if err != nil {
			return recoverySummary{}, err
		}
		if verified.Recent != c.ID {
			return recoverySummary{}, accountChanged
		}
	}
	current := row.View.Entries[0]
	if !current.Held || current.ID != c.ID {
		q := Request{Action: "selectHistory", Account: c.Account, ID: c.ID, Confirmation: c.Account, Approval: c.Approval}
		t := s.registry()[c.Account]
		if t == nil {
			return recoverySummary{}, accountChanged
		}
		if err := s.switchHistory(ctx, t, q); err != nil {
			return recoverySummary{}, err
		}
	} else if current.Select != c.Approval {
		return recoverySummary{}, accountChanged
	}
	return s.heldReview(c)
}

func (s *Service) applyChoice(ctx context.Context, c historyChoice, activate bool) historyRow {
	row := historyRow{Account: c.Account}
	if err := s.checkChoice(c, activate); err != nil {
		row.Issue = "The account or history changed. Review it again."
		return row
	}
	if !activate {
		info, err := s.holdChoice(ctx, c)
		if err != nil {
			row.Issue = "Could not confirm the hold. Check the current history before continuing."
		} else {
			row.Recovery = &info
			row.VerifyOwner = info.needsOwnerCheck()
		}
		return row
	}
	t := s.registry()[c.Account]
	q := Request{ID: c.Account, Approval: c.Approval, Rebind: c.Rebind}
	if t == nil || t.repo.ID != c.ID || t.repo.Held == nil || s.resumeHeld(ctx, t, q) != nil {
		row.Issue = "Could not confirm activation. Check Recovery review and the primary repository."
		return row
	}
	row.Activated = true
	return row
}

func (s *Service) historyBatch(ctx context.Context, q Request, uid uint32) (Result, error) {
	var res Result
	if uid != 0 {
		return res, denied
	}
	if q.lease != nil {
		if !q.lease.live(time.Now()) {
			return res, denied
		}
		session, cancel := context.WithDeadline(ctx, q.lease.expires)
		defer cancel()
		go func() {
			select {
			case <-q.lease.done:
				cancel()
			case <-session.Done():
			}
		}()
		ctx = session
	}
	if q.Action == "historyDates" {
		row := s.historyCandidate(q.Account)
		if row.View == nil || row.View.Revision != q.Approval {
			return res, accountChanged
		}
		verified, err := s.historyDates(ctx, row)
		if err != nil {
			return res, err
		}
		res.HistoryRows = []historyRow{verified}
		return res, nil
	}
	if q.Action == "historyCandidates" {
		if len(q.Targets) == 0 || len(q.Targets) > maxReassign {
			return res, invalid
		}
		for i, name := range q.Targets {
			if !username.MatchString(name) || slices.Contains(q.Targets[:i], name) {
				return Result{}, invalid
			}
			res.HistoryRows = append(res.HistoryRows, s.historyCandidate(name))
		}
		return res, nil
	}
	activate := q.Action == "activateHistories"
	verb := "HOLD "
	if activate {
		verb = "ACTIVATE "
	} else if q.Action != "holdHistories" {
		return res, invalid
	}
	if len(q.Choices) == 0 || len(q.Choices) > maxReassign || q.Confirmation != verb+strconv.Itoa(len(q.Choices)) {
		return res, invalid
	}
	seen := map[string]bool{}
	for _, c := range q.Choices {
		if !username.MatchString(c.Account) || !digest.MatchString(c.ID) || seen[c.Account] || c.Approval == "" {
			return res, invalid
		}
		seen[c.Account] = true
	}
	// Preflight the complete selection before any change, then repeat each
	// check at its turn. A later interruption leaves each binding independent.
	for _, c := range q.Choices {
		if err := s.checkChoice(c, activate); err != nil {
			return res, err
		}
	}
	for _, c := range q.Choices {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		if q.lease != nil && !q.lease.live(time.Now()) {
			return Result{}, denied
		}
		res.HistoryRows = append(res.HistoryRows, s.applyChoice(ctx, c, activate))
	}
	return res, nil
}
