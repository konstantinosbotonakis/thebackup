package mail

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

const ForwardUndoLifetime = 24 * time.Hour
const MaxForwardChanges = 32

// Stopped says why a series of changes ended before the last one. Everything
// up to there is verified and keeps its undo.
type Stopped struct{ error }

var (
	StopRefused = Stopped{errors.New("Some of the changes were made. Then cPanel refused one. Check the remaining ones in cPanel.")}
	StopDenied  = Stopped{errors.New("Some of the changes were made. Then the permission or the conditions for this restore changed. Check them before you restore the rest.")}
	StopTime    = Stopped{errors.New("Some of the changes were made. Then the time for this job was over. Start the remaining ones again.")}
	StopChanged = Stopped{errors.New("Some of the changes were made. Then the mail settings changed or could not be read. Compare them again before you restore the rest.")}
)

type forwardComparison struct {
	ForwardRule
	Additional       int `json:",omitempty"`
	Current          []string
	Issue            string
	External, Domain bool
}
type ForwardReview struct {
	Revision string
	Rows     []forwardComparison
	Skipped  int
}
type ForwardPlan struct {
	Review ForwardReview
	Live   ForwardLive
	Grants job.ForwardGrants
	Undo   bool
}
type ForwardHistory struct {
	After string
	Rules []ForwardRule
}

func Allows(g job.ForwardGrants, r ForwardRule) bool {
	if r.Domain() {
		return g.Domain
	}
	return g.Address
}

func (v ForwardLive) Fingerprint() string {
	// Normalize empty lists across cPanel versions.
	return system.ReviewDigest([]any{v.Domains, append([]ForwardRule{}, v.Rules...), v.Protected, v.Skipped})
}

func (v ForwardLive) Compare(saved ForwardIndex, g job.ForwardGrants, undo bool) ForwardReview {
	var out ForwardReview
	current := map[string][]string{}
	active := make(map[ForwardRule]bool, len(v.Rules))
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
		if !Allows(g, r) || !v.Domains[RoutingDomain(r.From)] {
			continue
		}
		target := RoutingDomain(r.To)
		row := forwardComparison{ForwardRule: r, Domain: r.Domain(), External: !v.Domains[target], Current: current[r.From]}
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
		case r.Domain() && len(row.Current) > 0:
			row.Issue = "Another domain destination is active"
		case row.External && owned[target]:
			row.Issue = "Destination domain left this account"
		}
		out.Rows = append(out.Rows, row)
	}
	return out
}

func (p ForwardPlan) SelectRules(pick *job.ForwardSelection) ([]ForwardRule, error) {
	if pick == nil || !pick.Confirm || len(pick.Selected) == 0 || len(pick.Selected) > MaxForwardChanges {
		return nil, refuse.Invalid
	}
	if p.Review.Revision != pick.Revision {
		return nil, ForwardChanged
	}
	if p.Undo && len(pick.Selected) != len(p.Review.Rows) {
		return nil, refuse.Invalid
	}
	var changes []ForwardRule
	seen := map[int]bool{}
	for _, i := range pick.Selected {
		if i < 0 || i >= len(p.Review.Rows) || seen[i] {
			return nil, refuse.Invalid
		}
		seen[i] = true
		row := p.Review.Rows[i]
		if row.Issue != "" {
			return nil, ForwardChanged
		}
		if !p.Undo && (row.External && !pick.External || row.Domain && !pick.Domain) {
			return nil, refuse.Denied
		}
		changes = append(changes, row.ForwardRule)
	}
	// Restore narrow routes first, remove domain-wide routes first on undo.
	slices.SortStableFunc(changes, func(a, b ForwardRule) int {
		if a.Domain() == b.Domain() {
			return 0
		}
		if a.Domain() == p.Undo {
			return -1
		}
		return 1
	})
	if !p.Undo && closesLoop(slices.Concat(p.Live.Rules, changes), changes) {
		return nil, ForwardLoop
	}
	return changes, nil
}

// closesLoop tells whether mail could come back to an address through one of the
// added rules. It follows address redirects and the same-local-part fallback
// supplied by domain forwarders. No DNS requests, message delivery or shell
// expansion. A loop that was there before is none of our business.
func closesLoop(rules, added []ForwardRule) bool {
	edges := map[string][]string{}
	locals := map[string]bool{"*": true} // Any other address of a domain.
	for _, r := range rules {
		edges[r.From] = append(edges[r.From], strings.ToLower(r.To))
		for _, address := range []string{r.From, strings.ToLower(r.To)} {
			if local, _, ok := strings.Cut(address, "@"); ok {
				locals[local] = true
			}
		}
	}
	returns := func(from, to string) bool {
		seen := map[string]bool{}
		for next := []string{to}; len(next) > 0; {
			node := next[len(next)-1]
			next = next[:len(next)-1]
			if node == from {
				return true
			}
			if seen[node] {
				continue
			}
			seen[node] = true
			next = append(next, edges[node]...)
			if local, domain, _ := strings.Cut(node, "@"); len(edges[node]) == 0 {
				for _, target := range edges[domain] {
					next = append(next, local+"@"+target)
				}
			}
		}
		return false
	}
	for _, r := range added {
		if !r.Domain() {
			if returns(r.From, strings.ToLower(r.To)) {
				return true
			}
			continue
		}
		for local := range locals {
			if address := local + "@" + r.From; len(edges[address]) == 0 && returns(address, local+"@"+r.To) {
				return true
			}
		}
	}
	return false
}

func (v ForwardLive) Changed(rule ForwardRule, undo bool) ForwardLive {
	v.Rules = slices.Clone(v.Rules)
	if undo {
		v.Rules = slices.DeleteFunc(v.Rules, func(r ForwardRule) bool { return r == rule })
	} else {
		v.Rules = append(v.Rules, rule)
		slices.SortFunc(v.Rules, orderForward)
	}
	return v
}

func ApplyForward(ctx context.Context, a account.Account, r ForwardRule, undo bool) error {
	if !r.valid() {
		return refuse.Invalid
	}
	var fn string
	var args map[string]string
	switch {
	case r.Domain() && undo:
		fn = "delete_domain_forwarder"
		args = map[string]string{"domain": r.From}
	case r.Domain():
		fn = "add_domain_forwarder"
		args = map[string]string{"domain": r.From, "destdomain": r.To}
	case undo:
		fn = "delete_forwarder"
		args = map[string]string{"address": r.From, "forwarder": r.To}
	default:
		fn = "add_forwarder"
		args = map[string]string{"domain": RoutingDomain(r.From), "email": r.From, "fwdopt": "fwd", "fwdemail": r.To}
	}
	return a.UAPI(ctx, "Email", fn, args, nil)
}

func SaveForwardUndo(r storage.Repository, id string, h ForwardHistory) error {
	return r.SaveUndo("forward", id, h)
}
func LoadForwardUndo(r storage.Repository, id string) (ForwardHistory, error) {
	var h ForwardHistory
	if err := r.LoadUndo("forward", id, &h); err != nil {
		return h, err
	}
	if !system.Digest.MatchString(h.After) || len(h.Rules) == 0 || len(h.Rules) > MaxForwardChanges {
		return h, refuse.Invalid
	}
	for _, r := range h.Rules {
		if !r.valid() {
			return h, refuse.Invalid
		}
	}
	return h, nil
}
