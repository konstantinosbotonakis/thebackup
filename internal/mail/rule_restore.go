package mail

import (
	"context"
	"maps"
	"slices"
	"strings"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/system"
)

// delete_filter requires an account. Before deleting a global rule, also
// verify that the username selector resolves to the same ordered list as
// the account-wide read with no selector. Never guess a system mailbox.
func VerifyFilterRemoval(ctx context.Context, a account.Account, k plan.RouteKind, r Route, live RouteLive) error {
	if k == plan.GlobalFilters {
		var rows []FilterRow
		if a.UAPI(ctx, "Email", "list_filters", map[string]string{"account": a.Name}, &rows) != nil {
			return RouteUnavailable
		}
		slots, err := FilterSlots(k, a.Name, a.Name, rows)
		if err != nil || system.ReviewDigest(slots) != system.ReviewDigest(live.Lists[r.Scope]) {
			return RouteChanged
		}
	}
	var row FilterRow
	if a.UAPI(ctx, "Email", "get_filter", map[string]string{"account": r.Scope, "filtername": r.Name}, &row) != nil {
		return RouteUnavailable
	}
	if row.Enabled == "" {
		row.Enabled = "1"
	}
	current, ok := row.route(k, a.Name, r.Scope)
	if !ok || system.ReviewDigest(current) != system.ReviewDigest(r) {
		return RouteChanged
	}
	return nil
}

func VerifyDefault(ctx context.Context, a account.Account, scope string, live RouteLive) error {
	var rows []defaultRow
	if a.UAPI(ctx, "Email", "list_default_address", map[string]string{"user": a.Name, "domain": scope}, &rows) != nil || len(rows) != 1 || rows[0].Domain != scope {
		return RouteUnavailable
	}
	r, ok := rows[0].route(a.Name)
	if !ok || len(live.Lists[scope]) != 1 || system.ReviewDigest(r) != system.ReviewDigest(live.Lists[scope][0].Route) {
		return RouteChanged
	}
	return nil
}

// Predict the exact postcondition. A filter restore appends to the live
// sequence. Reordering or overwriting another operator's rules is refused.
func (v RouteLive) Changed(k plan.RouteKind, r Route, undo bool) (RouteLive, Route, error) {
	list := v.Lists[r.Scope]
	reverse := r
	if k == plan.DefaultAddresses {
		if len(list) != 1 || list[0].Protected != "" {
			return v, reverse, RouteChanged
		}
		reverse = list[0].Route
		list = []RouteSlot{{Route: r}}
	} else {
		id := system.ReviewDigest(strings.ToLower(r.Name))
		i := slices.IndexFunc(list, func(s RouteSlot) bool { return s.NameID == id })
		if undo {
			if i < 0 || list[i].Protected != "" || system.ReviewDigest(list[i].Route) != system.ReviewDigest(r) {
				return v, reverse, RouteChanged
			}
			list = slices.Delete(slices.Clone(list), i, i+1)
		} else {
			if i >= 0 {
				return v, reverse, RouteChanged
			}
			list = append(slices.Clone(list), RouteSlot{Route: r, NameID: id})
		}
	}
	v.Lists = maps.Clone(v.Lists)
	v.Lists[r.Scope] = list
	return v, reverse, nil
}
