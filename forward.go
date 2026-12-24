package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const forwardUndoLifetime = 24 * time.Hour
const maxForwardChanges = 32

var forwardPartial = errors.New("only part of the selected forwarding changes was applied")
var featureName = regexp.MustCompile("^[a-z][a-z0-9_]{0,63}$")

type forwardGrants struct{ Address, Domain bool }
type forwardSelection struct {
	Revision                  string
	Selected                  []int
	Confirm, External, Domain bool
}
type forwardComparison struct {
	forwardRule
	Additional       int `json:",omitempty"`
	Current          []string
	Issue            string
	External, Domain bool
}
type forwardReview struct {
	Revision string
	Rows     []forwardComparison
	Skipped  int
}
type forwardPlan struct {
	review forwardReview
	live   forwardLive
	grants forwardGrants
	undo   bool
}
type forwardHistory struct {
	After string
	Rules []forwardRule
}

func (t *Tenant) forwardAccess(uid uint32, s State) forwardGrants {
	if t.repo.Directory != "" || uid != 0 && uid != t.repo.UID {
		return forwardGrants{}
	}
	return forwardGrants{uid == 0 || s.ForwardRecovery, uid == 0 || s.DomainForwardRecovery}
}

func (g forwardGrants) allows(r forwardRule) bool {
	if r.domain() {
		return g.Domain
	}
	return g.Address
}

// Resolve the Forwarders application's feature key from cPanel. An app
// key and a feature name need not be identical on a given installation.
func (t *Tenant) liveForwarders(ctx context.Context, uid uint32) (forwardLive, forwardGrants, error) {
	var empty forwardLive
	g := t.forwardAccess(uid, t.view())
	if g == (forwardGrants{}) {
		return empty, g, denied
	}
	if uid != 0 {
		var app struct{ Feature string }
		if t.repo.uapi(ctx, "Branding", "get_application_information", map[string]string{"app_key": "forwarders"}, &app) != nil || !featureName.MatchString(app.Feature) ||
			t.repo.uapi(ctx, "Features", "has_feature", map[string]string{"name": app.Feature}, nil) != nil {
			return empty, g, denied
		}
		if g.Domain && t.repo.uapi(ctx, "Features", "has_feature", map[string]string{"name": "emaildomainfwd"}, nil) != nil {
			g.Domain = false
			if !g.Address {
				return empty, g, denied
			}
		}
	}
	v, err := t.repo.forwardInventory(ctx)
	return v, g, err
}

func (v forwardLive) fingerprint() string {
	// Normalize empty lists across cPanel versions.
	return reviewDigest([]any{v.Domains, append([]forwardRule{}, v.Rules...), v.Protected, v.Skipped})
}

func (v forwardLive) compare(saved forwardIndex, g forwardGrants, undo bool) forwardReview {
	var out forwardReview
	current := map[string][]string{}
	active := make(map[forwardRule]bool, len(v.Rules))
	for _, r := range v.Rules {
		current[r.From] = append(current[r.From], r.To)
		active[r] = true
	}
	owned := make(map[string]bool, len(saved.Domains))
	for _, d := range saved.Domains {
		owned[d] = true
	}
	if !undo {
		out.Skipped = saved.Skipped
	}
	for _, r := range saved.Rules {
		if !g.allows(r) || !v.Domains[routingDomain(r.From)] {
			continue
		}
		target := routingDomain(r.To)
		row := forwardComparison{forwardRule: r, Domain: r.domain(), External: !v.Domains[target], Current: current[r.From]}
		if len(row.Current) > 3 {
			row.Additional = len(row.Current) - 3
			row.Current = row.Current[:3]
		}
		switch {
		case v.Protected[r.From]:
			row.Issue = "Managed delivery rule"
		case undo:
			if !active[r] {
				row.Issue = "Forwarder changed"
			}
		case active[r]:
			row.Issue = "Already active"
		case r.domain() && len(row.Current) > 0:
			row.Issue = "Another domain destination is active"
		case row.External && owned[target]:
			row.Issue = "Destination domain left this account"
		}
		out.Rows = append(out.Rows, row)
	}
	return out
}

func (t *Tenant) planForwarders(ctx context.Context, uid uint32, id string, undo bool) (forwardPlan, error) {
	p := forwardPlan{undo: undo}
	s := t.view()
	if t.forwardAccess(uid, s) == (forwardGrants{}) {
		return p, denied
	}
	var saved forwardIndex
	var after string
	if undo {
		if _, err := t.forwardUndo(s, id, uid, time.Now()); err != nil {
			return p, err
		}
		h, err := t.repo.loadForwardUndo(id)
		if err != nil {
			return p, err
		}
		saved.Rules, after = h.Rules, h.After
	} else {
		point, ok := findPoint(s.Points, id)
		if !ok || !point.ForwardIndex || !point.supports("forwarders") {
			return p, missing
		}
		var err error
		saved, err = t.repo.savedForwarders(ctx, id)
		if err != nil {
			return p, err
		}
	}
	live, g, err := t.liveForwarders(ctx, uid)
	if err != nil {
		return p, err
	}
	p.live, p.grants = live, g
	p.review = live.compare(saved, g, undo)
	if undo && (len(p.review.Rows) != len(saved.Rules) || after != live.fingerprint()) {
		return p, forwardChanged
	}
	p.review.Revision = reviewDigest([]any{t.repo.ID, t.repo.Identity, uid, id, undo, g, live.fingerprint(), p.review})
	return p, nil
}

func (p forwardPlan) selectRules(pick *forwardSelection) ([]forwardRule, error) {
	if pick == nil || !pick.Confirm || len(pick.Selected) == 0 || len(pick.Selected) > maxForwardChanges {
		return nil, invalid
	}
	if p.review.Revision != pick.Revision {
		return nil, forwardChanged
	}
	if p.undo && len(pick.Selected) != len(p.review.Rows) {
		return nil, invalid
	}
	var changes []forwardRule
	seen := map[int]bool{}
	for _, i := range pick.Selected {
		if i < 0 || i >= len(p.review.Rows) || seen[i] {
			return nil, invalid
		}
		seen[i] = true
		row := p.review.Rows[i]
		if row.Issue != "" {
			return nil, forwardChanged
		}
		if !p.undo && (row.External && !pick.External || row.Domain && !pick.Domain) {
			return nil, denied
		}
		changes = append(changes, row.forwardRule)
	}
	// Restore narrow routes first, remove domain-wide routes first on undo.
	slices.SortStableFunc(changes, func(a, b forwardRule) int {
		if a.domain() == b.domain() {
			return 0
		}
		if a.domain() == p.undo {
			return -1
		}
		return 1
	})
	if !p.undo && forwardingCycle(slices.Concat(p.live.Rules, changes)) {
		return nil, forwardLoop
	}
	return changes, nil
}

// Follow address redirects and the same-local-part fallback supplied by
// domain forwarders. No DNS requests, message delivery or shell expansion.
func forwardingCycle(rules []forwardRule) bool {
	edges := map[string][]string{}
	for _, r := range rules {
		edges[r.From] = append(edges[r.From], strings.ToLower(r.To))
	}
	mark := map[string]uint8{}
	var visit func(string, int) bool
	visit = func(node string, depth int) bool {
		if depth > 256 || len(mark) > 100000 {
			return true
		}
		if mark[node] != 0 {
			return mark[node] == 1
		}
		mark[node] = 1
		next := edges[node]
		if local, d, ok := strings.Cut(node, "@"); ok && len(next) == 0 {
			for _, target := range edges[d] {
				if visit(local+"@"+target, depth+1) {
					return true
				}
			}
		}
		for _, target := range next {
			if visit(target, depth+1) {
				return true
			}
		}
		mark[node] = 2
		return false
	}
	for node := range edges {
		if visit(node, 0) {
			return true
		}
	}
	return false
}

func (v forwardLive) changed(rule forwardRule, undo bool) forwardLive {
	v.Rules = slices.Clone(v.Rules)
	if undo {
		v.Rules = slices.DeleteFunc(v.Rules, func(r forwardRule) bool { return r == rule })
	} else {
		v.Rules = append(v.Rules, rule)
		slices.SortFunc(v.Rules, orderForward)
	}
	return v
}

func (a Account) applyForward(ctx context.Context, r forwardRule, undo bool) error {
	if !r.valid() {
		return invalid
	}
	var fn string
	var args map[string]string
	switch {
	case r.domain() && undo:
		fn = "delete_domain_forwarder"
		args = map[string]string{"domain": r.From}
	case r.domain():
		fn = "add_domain_forwarder"
		args = map[string]string{"domain": r.From, "destdomain": r.To}
	case undo:
		fn = "delete_forwarder"
		args = map[string]string{"address": r.From, "forwarder": r.To}
	default:
		fn = "add_forwarder"
		args = map[string]string{"domain": routingDomain(r.From), "email": r.From, "fwdopt": "fwd", "fwdemail": r.To}
	}
	return a.uapi(ctx, "Email", fn, args, nil)
}

func (t *Tenant) forwardUndo(s State, id string, uid uint32, now time.Time) (Job, error) {
	i := s.jobIndex(id)
	if i < 0 || !digest.MatchString(id) {
		return Job{}, missing
	}
	j := s.Jobs[i]
	g := t.forwardAccess(uid, s)
	if j.UID != uid || j.ForwardKinds.Address && !g.Address || j.ForwardKinds.Domain && !g.Domain || g == (forwardGrants{}) {
		return Job{}, denied
	}
	if j.Action != "restoreForwarders" || j.Unconfirmed || j.State != "Completed" && j.State != "Partial" || !now.Before(j.Finished.Add(forwardUndoLifetime)) {
		return Job{}, missing
	}
	if _, err := os.Stat(filepath.Join(t.repo.Work, "forwardundo-"+id)); err != nil {
		return Job{}, missing
	}
	return j, nil
}

func (r Repository) saveForwardUndo(id string, h forwardHistory) error {
	gcm, err := r.undoCipher("forward")
	if err != nil {
		return err
	}
	raw, err := json.Marshal(h)
	if err != nil {
		return err
	}
	defer clear(raw)
	return writeJSON(filepath.Join(r.Work, "forwardundo-"+id), gcm.Seal(nil, nil, raw, []byte(id)))
}
func (r Repository) loadForwardUndo(id string) (forwardHistory, error) {
	var h forwardHistory
	gcm, err := r.undoCipher("forward")
	if err != nil {
		return h, err
	}
	f, err := os.Open(filepath.Join(r.Work, "forwardundo-"+id))
	if err != nil {
		return h, missing
	}
	defer f.Close()
	var sealed []byte
	if readJSON(f, &sealed) != nil {
		return h, invalid
	}
	raw, err := gcm.Open(nil, nil, sealed, []byte(id))
	if err != nil {
		return h, invalid
	}
	defer clear(raw)
	if readJSON(bytes.NewReader(raw), &h) != nil || !digest.MatchString(h.After) || len(h.Rules) == 0 || len(h.Rules) > maxForwardChanges {
		return h, invalid
	}
	for _, r := range h.Rules {
		if !r.valid() {
			return h, invalid
		}
	}
	return h, nil
}

func (t *Tenant) restoreForwarders(ctx context.Context, j *Job) error {
	undo := j.Action == "undoForwarders"
	id := j.Point
	if undo {
		id = j.Parent
	}
	p, err := t.planForwarders(ctx, j.UID, id, undo)
	if err != nil {
		return err
	}
	changes, err := p.selectRules(j.Forward)
	if err != nil {
		return err
	}
	j.Stage = "applyForwarders"
	if err = t.checkpoint(*j); err != nil {
		return err
	}
	live, g, err := t.liveForwarders(ctx, j.UID)
	if err != nil {
		return err
	}
	if g != p.grants || live.fingerprint() != p.live.fingerprint() {
		return forwardChanged
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	var applied []forwardRule
	for _, r := range changes {
		if !g.allows(r) || !live.Domains[routingDomain(r.From)] || live.Protected[r.From] {
			return forwardUnverified
		}
		want := live.changed(r, undo)
		writeErr := t.repo.applyForward(finish, r, undo)
		after, grants, readErr := t.liveForwarders(finish, j.UID)
		if readErr != nil || grants != g || !maps.Equal(live.Domains, after.Domains) {
			return forwardUnverified
		}
		if writeErr != nil && after.fingerprint() == live.fingerprint() {
			if len(applied) == 0 {
				return forwardRejected
			}
			break
		}
		if writeErr != nil || after.fingerprint() != want.fingerprint() {
			return forwardUnverified
		}
		applied = append(applied, r)
		j.Forwarded = len(applied)
		if r.domain() {
			j.ForwardKinds.Domain = true
		} else {
			j.ForwardKinds.Address = true
		}
		live = after
	}
	if undo {
		if len(applied) < len(changes) {
			if err = t.repo.saveForwardUndo(j.Parent, forwardHistory{live.fingerprint(), changes[len(applied):]}); err != nil {
				return forwardUnverified
			}
			return forwardPartial
		}
		if err = os.Remove(filepath.Join(t.repo.Work, "forwardundo-"+j.Parent)); err != nil {
			return forwardUnverified
		}
	} else {
		slices.Reverse(applied)
		if err = t.repo.saveForwardUndo(j.ID, forwardHistory{live.fingerprint(), applied}); err != nil {
			return forwardUnverified
		}
	}
	if len(applied) != len(changes) {
		return forwardPartial
	}
	return nil
}
