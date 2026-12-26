package mail

import (
	"slices"
	"strings"
	"time"

	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

const RouteLifetime = 24 * time.Hour
const MaxRouteChanges = 32

type routeRow struct {
	Saved                   Route
	Current                 *Route `json:",omitempty"`
	Issue                   string `json:",omitempty"`
	Position                int    `json:",omitempty"`
	External, Loss, Replace bool
}
type RouteReview struct {
	Kind     plan.RouteKind
	Revision string
	Rows     []routeRow
	Skipped  int
}
type RoutePlan struct {
	Review RouteReview
	Live   RouteLive
	Undo   bool
}
type RouteHistory struct {
	Kind    plan.RouteKind
	After   string
	Reverse []Route
}

func RouteScopes(entries []Route) map[string]bool {
	scopes := map[string]bool{}
	for _, r := range entries {
		scopes[r.Scope] = true
	}
	return scopes
}
func (v RouteLive) Stamp(scopes map[string]bool) string {
	subset := map[string][]RouteSlot{}
	for scope := range scopes {
		subset[scope] = v.Lists[scope]
	}
	return system.ReviewDigest([]any{v.Domains, v.Boxes, v.Forwarded, subset})
}

func (v RouteLive) effects(row *routeRow, savedDomains map[string]bool, k plan.RouteKind) {
	r := row.Saved
	if k == plan.DefaultAddresses && v.Forwarded[r.Scope] {
		row.Issue = "A domain forwarder takes priority"
		return
	}
	if k == plan.MailboxFilters && !v.Boxes[r.Scope] {
		row.Issue = "Mailbox unavailable"
		return
	}
	check := func(address string) {
		address = strings.ToLower(address)
		domain := RoutingDomain(address)
		if !v.Domains[domain] {
			if savedDomains[domain] {
				row.Issue = "Recipient domain left this account"
			}
			row.External = true
			return
		}
		if !v.Boxes[address] || v.Forwarded[address] || v.Forwarded[domain] {
			row.Issue = "Local recipient is missing, suspended or forwarded"
		} else if k == plan.GlobalFilters {
			row.Issue = "A global redirect back to this account could loop"
		} else if k == plan.MailboxFilters && len(v.Lists[address]) != 0 {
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

func (v RouteLive) CompareRouting(idx RouteIndex, undo bool) RouteReview {
	out := RouteReview{Kind: idx.Kind, Skipped: idx.Skipped}
	owned := map[string]bool{}
	for _, d := range idx.Domains {
		owned[d] = true
	}
	current := map[string]RouteSlot{}
	for scope, slots := range v.Lists {
		for _, s := range slots {
			current[scope+"\x00"+s.NameID] = s
		}
	}
	positions := map[string]int{}
	for _, r := range idx.Entries {
		if idx.Kind != plan.GlobalFilters && !v.Domains[RoutingDomain(r.Scope)] {
			continue
		}
		row := routeRow{Saved: r}
		if idx.Kind != plan.DefaultAddresses {
			positions[r.Scope]++
			row.Position = positions[r.Scope]
		}
		key := r.Scope + "\x00"
		if idx.Kind != plan.DefaultAddresses {
			key += system.ReviewDigest(strings.ToLower(r.Name))
		}
		slot, exists := current[key]
		switch {
		case exists && slot.Protected != "":
			row.Issue = "Managed or unsupported live rule"
		case !exists && idx.Kind == plan.DefaultAddresses:
			row.Issue = "No verified default address"
		case idx.Kind == plan.DefaultAddresses:
			row.Current = &slot.Route
			row.Replace = true
			if system.ReviewDigest(slot.Route) == system.ReviewDigest(r) {
				row.Issue = "Already active"
			}
		case undo:
			if !exists || system.ReviewDigest(slot.Route) != system.ReviewDigest(r) {
				row.Issue = "Filter changed"
			}
		case exists:
			row.Current = &slot.Route
			row.Issue = "Another filter uses this name"
			if system.ReviewDigest(slot.Route) == system.ReviewDigest(r) {
				row.Issue = "Already active"
			}
		}
		if row.Issue == "" && (!undo || idx.Kind == plan.DefaultAddresses) {
			v.effects(&row, owned, idx.Kind)
			if undo {
				// The account had this default until the restore, also if it leads
				// to a missing mailbox. One refusal would stop the whole undo.
				row.Issue = ""
			}
		}
		out.Rows = append(out.Rows, row)
	}
	return out
}

func RouteLookups(k plan.RouteKind, entries []Route, undo bool) map[string]bool {
	scopes := RouteScopes(entries)
	if k == plan.MailboxFilters && !undo {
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

func (p RoutePlan) SelectRoutes(pick *job.RouteSelection) ([]Route, error) {
	if pick == nil || !pick.Confirm || pick.Kind != p.Review.Kind || !system.Digest.MatchString(pick.Revision) || len(pick.Selected) == 0 || len(pick.Selected) > MaxRouteChanges || p.Undo && len(pick.Selected) != len(p.Review.Rows) {
		return nil, refuse.Invalid
	}
	if p.Review.Revision != pick.Revision {
		return nil, RouteChanged
	}
	order := slices.Clone(pick.Selected)
	slices.Sort(order)
	var changes []Route
	for n, i := range order {
		if i < 0 || i >= len(p.Review.Rows) || n > 0 && order[n-1] == i {
			return nil, refuse.Invalid
		}
		row := p.Review.Rows[i]
		if row.Issue != "" {
			return nil, RouteChanged
		}
		if row.Loss && !pick.Loss || row.External && !pick.External || row.Replace && !pick.Replace {
			return nil, refuse.Denied
		}
		changes = append(changes, row.Saved)
	}
	// Do not create two previously absent filters that feed each other.
	if !p.Undo && pick.Kind == plan.MailboxFilters {
		changed := RouteScopes(changes)
		for _, r := range changes {
			for _, a := range r.Actions {
				if a.Action == "deliver" && changed[strings.ToLower(a.Dest)] {
					return nil, ForwardLoop
				}
			}
		}
	}
	return changes, nil
}
