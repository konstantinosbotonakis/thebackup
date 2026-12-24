package main

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// delete_filter requires an account. Before deleting a global rule, also
// verify that the username selector resolves to the same ordered list as
// the account-wide read with no selector. Never guess a system mailbox.
func (a Account) verifyFilterRemoval(ctx context.Context, k routeKind, r mailRoute, live routeLive) error {
	if k == globalFilters {
		var rows []filterRow
		if a.uapi(ctx, "Email", "list_filters", map[string]string{"account": a.Name}, &rows) != nil {
			return routeUnavailable
		}
		slots, err := filterSlots(k, a.Name, a.Name, rows)
		if err != nil || reviewDigest(slots) != reviewDigest(live.Lists[r.Scope]) {
			return routeChanged
		}
	}
	var row filterRow
	if a.uapi(ctx, "Email", "get_filter", map[string]string{"account": r.Scope, "filtername": r.Name}, &row) != nil {
		return routeUnavailable
	}
	if row.Enabled == "" {
		row.Enabled = "1"
	}
	current, ok := row.route(k, a.Name, r.Scope)
	if !ok || reviewDigest(current) != reviewDigest(r) {
		return routeChanged
	}
	return nil
}

func (a Account) verifyDefault(ctx context.Context, scope string, live routeLive) error {
	var rows []defaultRow
	if a.uapi(ctx, "Email", "list_default_address", map[string]string{"user": a.Name, "domain": scope}, &rows) != nil || len(rows) != 1 || rows[0].Domain != scope {
		return routeUnavailable
	}
	r, ok := rows[0].route(a.Name)
	if !ok || len(live.Lists[scope]) != 1 || reviewDigest(r) != reviewDigest(live.Lists[scope][0].Route) {
		return routeChanged
	}
	return nil
}

// Predict the exact postcondition. A filter restore appends to the live
// sequence. Reordering or overwriting another operator's rules is refused.
func (v routeLive) changed(k routeKind, r mailRoute, undo bool) (routeLive, mailRoute, error) {
	list := v.Lists[r.Scope]
	reverse := r
	if k == defaultAddresses {
		if len(list) != 1 || list[0].Protected != "" {
			return v, reverse, routeChanged
		}
		reverse = list[0].Route
		list = []routeSlot{{Route: r}}
	} else {
		id := reviewDigest(strings.ToLower(r.Name))
		i := slices.IndexFunc(list, func(s routeSlot) bool { return s.NameID == id })
		if undo {
			if i < 0 || list[i].Protected != "" || reviewDigest(list[i].Route) != reviewDigest(r) {
				return v, reverse, routeChanged
			}
			list = slices.Delete(slices.Clone(list), i, i+1)
		} else {
			if i >= 0 {
				return v, reverse, routeChanged
			}
			list = append(slices.Clone(list), routeSlot{Route: r, NameID: id})
		}
	}
	v.Lists = maps.Clone(v.Lists)
	v.Lists[r.Scope] = list
	return v, reverse, nil
}

func (t *Tenant) restoreRouting(ctx context.Context, j *Job) error {
	undo := j.Action == "undoMailRules"
	id := j.Point
	if undo {
		id = j.Parent
	}
	k := j.RouteKind
	p, err := t.planRouting(ctx, j.UID, id, k, undo)
	if err != nil {
		return err
	}
	changes, err := p.selectRoutes(j.Routing)
	if err != nil {
		return err
	}
	scopes := routeLookups(k, changes, undo)
	live, err := t.repo.routeInventory(ctx, k, scopes)
	if err != nil {
		return err
	}
	if live.stamp(scopes) != p.live.stamp(scopes) {
		return routeChanged
	}
	if !t.routeAllowed(ctx, j.UID, k) || !t.liveGrant(*j) {
		return denied
	}
	if err = t.checkConditions(*j); err != nil {
		return err
	}
	j.Stage = "applyRouting"
	if err = t.checkpoint(*j); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	var applied []mailRoute
	for _, change := range changes {
		if !t.liveGrant(*j) || !t.routeAllowed(finish, j.UID, k) || t.checkConditions(*j) != nil {
			if len(applied) == 0 {
				return denied
			}
			break
		}
		if k == defaultAddresses {
			err = t.repo.verifyDefault(finish, change.Scope, live)
		} else if undo {
			err = t.repo.verifyFilterRemoval(finish, k, change, live)
		}
		if err != nil {
			if len(applied) == 0 {
				return err
			}
			break
		}
		fn, params, err := change.params(k, t.repo.Name, undo)
		if err != nil {
			return err
		}
		before := live.stamp(scopes)
		want, reverse, err := live.changed(k, change, undo)
		if err != nil {
			return err
		}
		writeErr := t.repo.uapi(finish, "Email", fn, params, nil)
		after, readErr := t.repo.routeInventory(finish, k, scopes)
		if readErr != nil || !t.liveGrant(*j) || !t.routeAllowed(finish, j.UID, k) {
			return routeUnverified
		}
		now := after.stamp(scopes)
		if writeErr != nil && now == before {
			if len(applied) == 0 {
				return routeRejected
			}
			live = after
			break
		}
		if writeErr != nil || now != want.stamp(scopes) {
			return routeUnverified
		}
		applied = append(applied, reverse)
		j.Routes = len(applied)
		live = after
	}
	if undo && len(applied) == len(changes) {
		if os.Remove(filepath.Join(t.repo.Work, "routingundo-"+id)) != nil {
			return routeUnverified
		}
		return nil
	}
	historyID := j.ID
	reverse := applied
	if undo {
		historyID = id
		reverse = changes[len(applied):]
	} else {
		slices.Reverse(reverse)
	}
	h := routeHistory{k, live.stamp(routeScopes(reverse)), reverse}
	if t.repo.saveUndo("routing", historyID, h) != nil {
		return routeUnverified
	}
	if len(applied) != len(changes) {
		return routePartial
	}
	return nil
}
