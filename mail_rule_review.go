package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const routeLifetime = 24 * time.Hour
const maxRouteChanges = 32

type routeSelection struct {
	Kind                             routeKind
	Revision                         string
	Selected                         []int
	Confirm, External, Loss, Replace bool
}
type routeRow struct {
	Saved                   mailRoute
	Current                 *mailRoute `json:",omitempty"`
	Issue                   string     `json:",omitempty"`
	Position                int        `json:",omitempty"`
	External, Loss, Replace bool
}
type routeReview struct {
	Kind     routeKind
	Revision string
	Rows     []routeRow
	Skipped  int
}
type routePlan struct {
	review routeReview
	live   routeLive
	undo   bool
}
type routeHistory struct {
	Kind    routeKind
	After   string
	Reverse []mailRoute
}

func (t *Tenant) routeAllowed(ctx context.Context, uid uint32, k routeKind) bool {
	if !t.routeAccess(uid, t.view(), k) || t.storageRepo().role(uid) == "" {
		return false
	}
	if uid == 0 {
		return true
	}
	var app struct{ Feature string }
	return t.repo.uapi(ctx, "Branding", "get_application_information", map[string]string{"app_key": k.app()}, &app) == nil && featureName.MatchString(app.Feature) && t.repo.uapi(ctx, "Features", "has_feature", map[string]string{"name": app.Feature}, nil) == nil
}

func (t *Tenant) routeUndo(s State, id string, uid uint32, now time.Time) (Job, error) {
	i := s.jobIndex(id)
	if i < 0 || !digest.MatchString(id) {
		return Job{}, missing
	}
	j := s.Jobs[i]
	if !t.ownsJob(uid, j) || !t.routeAccess(uid, s, j.RouteKind) {
		return Job{}, denied
	}
	if j.Action != "restoreMailRules" || j.Unconfirmed || j.Routes < 1 || j.State != "Completed" && j.State != "Partial" || !now.Before(j.Finished.Add(routeLifetime)) {
		return Job{}, missing
	}
	for _, child := range s.Jobs {
		if child.Parent == id && child.Action == "undoMailRules" && (child.Unconfirmed || child.State == "Completed") {
			return Job{}, missing
		}
	}
	if _, err := os.Stat(filepath.Join(t.repo.Work, "routingundo-"+id)); err != nil {
		return Job{}, missing
	}
	return j, nil
}

func routeScopes(entries []mailRoute) map[string]bool {
	scopes := map[string]bool{}
	for _, r := range entries {
		scopes[r.Scope] = true
	}
	return scopes
}
func (v routeLive) stamp(scopes map[string]bool) string {
	subset := map[string][]routeSlot{}
	for scope := range scopes {
		subset[scope] = v.Lists[scope]
	}
	return reviewDigest([]any{v.Domains, v.Boxes, v.Forwarded, subset})
}

func (v routeLive) effects(row *routeRow, savedDomains map[string]bool, k routeKind) {
	r := row.Saved
	if k == defaultAddresses && v.Forwarded[r.Scope] {
		row.Issue = "A domain forwarder takes priority"
		return
	}
	if k == mailboxFilters && !v.Boxes[r.Scope] {
		row.Issue = "Mailbox unavailable"
		return
	}
	check := func(address string) {
		address = strings.ToLower(address)
		domain := routingDomain(address)
		if !v.Domains[domain] {
			if savedDomains[domain] {
				row.Issue = "Recipient domain left this account"
			}
			row.External = true
			return
		}
		if !v.Boxes[address] || v.Forwarded[address] || v.Forwarded[domain] {
			row.Issue = "Local recipient is missing, suspended or forwarded"
		} else if k == globalFilters {
			row.Issue = "A global redirect back to this account could loop"
		} else if k == mailboxFilters && len(v.Lists[address]) != 0 {
			row.Issue = "The recipient has its own filters. Check for loops in cPanel"
		}
	}
	if r.Method == "fwd" {
		check(r.Destination)
	}
	row.Loss = r.Method == "fail" || r.Method == "blackhole"
	for _, a := range r.Actions {
		if a.Action == "deliver" {
			check(a.Dest)
		} else {
			row.Loss = true
		}
	}
}

func (v routeLive) compareRouting(idx routeIndex, undo bool) routeReview {
	out := routeReview{Kind: idx.Kind, Skipped: idx.Skipped}
	owned := map[string]bool{}
	for _, d := range idx.Domains {
		owned[d] = true
	}
	current := map[string]routeSlot{}
	for scope, slots := range v.Lists {
		for _, s := range slots {
			current[scope+"\x00"+s.NameID] = s
		}
	}
	positions := map[string]int{}
	for _, r := range idx.Entries {
		if idx.Kind != globalFilters && !v.Domains[routingDomain(r.Scope)] {
			continue
		}
		row := routeRow{Saved: r}
		if idx.Kind != defaultAddresses {
			positions[r.Scope]++
			row.Position = positions[r.Scope]
		}
		key := r.Scope + "\x00"
		if idx.Kind != defaultAddresses {
			key += reviewDigest(strings.ToLower(r.Name))
		}
		slot, exists := current[key]
		switch {
		case exists && slot.Protected != "":
			row.Issue = "Managed or unsupported live rule"
		case !exists && idx.Kind == defaultAddresses:
			row.Issue = "No verified default address"
		case idx.Kind == defaultAddresses:
			row.Current = &slot.Route
			row.Replace = true
			if reviewDigest(slot.Route) == reviewDigest(r) {
				row.Issue = "Already active"
			}
		case undo:
			if !exists || reviewDigest(slot.Route) != reviewDigest(r) {
				row.Issue = "Filter changed"
			}
		case exists:
			row.Current = &slot.Route
			row.Issue = "Another filter uses this name"
			if reviewDigest(slot.Route) == reviewDigest(r) {
				row.Issue = "Already active"
			}
		}
		if row.Issue == "" && (!undo || idx.Kind == defaultAddresses) {
			v.effects(&row, owned, idx.Kind)
		}
		out.Rows = append(out.Rows, row)
	}
	return out
}

func routeLookups(k routeKind, entries []mailRoute, undo bool) map[string]bool {
	scopes := routeScopes(entries)
	if k == mailboxFilters && !undo {
		for _, r := range entries {
			for _, a := range r.Actions {
				if a.Action == "deliver" {
					scopes[strings.ToLower(a.Dest)] = true
				}
			}
		}
	}
	return scopes
}

func (t *Tenant) planRouting(ctx context.Context, uid uint32, id string, k routeKind, undo bool) (routePlan, error) {
	p := routePlan{undo: undo}
	if !digest.MatchString(id) || !t.routeAllowed(ctx, uid, k) {
		return p, denied
	}
	var idx routeIndex
	var expected string
	s := t.view()
	if undo {
		job, err := t.routeUndo(s, id, uid, time.Now())
		if err != nil || job.RouteKind != k {
			return p, denied
		}
		var h routeHistory
		if t.repo.loadUndo("routing", id, &h) != nil || h.Kind != k || !digest.MatchString(h.After) || len(h.Reverse) < 1 || len(h.Reverse) > maxRouteChanges {
			return p, invalid
		}
		for _, r := range h.Reverse {
			if !r.valid(k, t.repo.Name) {
				return p, invalid
			}
		}
		idx.Kind, idx.Entries, expected = k, h.Reverse, h.After
	} else {
		point, ok := findPoint(s.Points, id)
		if !ok || !point.MailRules.has(k) || !point.supports(string(k)) {
			return p, missing
		}
		var err error
		idx, err = t.repo.savedMailRules(ctx, id, k)
		if err != nil {
			return p, err
		}
	}
	lookups := routeLookups(k, idx.Entries, undo)
	live, err := t.repo.routeInventory(ctx, k, lookups)
	if err != nil {
		return p, err
	}
	if !t.routeAllowed(ctx, uid, k) {
		return p, denied
	}
	p.live = live
	p.review = live.compareRouting(idx, undo)
	if undo && (live.stamp(routeScopes(idx.Entries)) != expected || len(p.review.Rows) != len(idx.Entries)) {
		return p, routeChanged
	}
	p.review.Revision = reviewDigest([]any{t.repo.ID, t.repo.Identity, uid, t.grantStamp(uid), s.RoutingEpoch[k], id, undo, live.stamp(lookups), p.review})
	return p, nil
}

func (p routePlan) selectRoutes(pick *routeSelection) ([]mailRoute, error) {
	if pick == nil || !pick.Confirm || pick.Kind != p.review.Kind || !digest.MatchString(pick.Revision) || len(pick.Selected) == 0 || len(pick.Selected) > maxRouteChanges || p.undo && len(pick.Selected) != len(p.review.Rows) {
		return nil, invalid
	}
	if p.review.Revision != pick.Revision {
		return nil, routeChanged
	}
	order := slices.Clone(pick.Selected)
	slices.Sort(order)
	var changes []mailRoute
	for n, i := range order {
		if i < 0 || i >= len(p.review.Rows) || n > 0 && order[n-1] == i {
			return nil, invalid
		}
		row := p.review.Rows[i]
		if row.Issue != "" {
			return nil, routeChanged
		}
		if row.Loss && !pick.Loss || row.External && !pick.External || row.Replace && !pick.Replace {
			return nil, denied
		}
		changes = append(changes, row.Saved)
	}
	// Do not create two previously absent filters that feed each other.
	if !p.undo && pick.Kind == mailboxFilters {
		changed := routeScopes(changes)
		for _, r := range changes {
			for _, a := range r.Actions {
				if a.Action == "deliver" && changed[strings.ToLower(a.Dest)] {
					return nil, forwardLoop
				}
			}
		}
	}
	return changes, nil
}
