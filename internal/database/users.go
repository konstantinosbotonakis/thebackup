package database

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
)

const UndoLifetime = 24 * time.Hour

type UserReview struct {
	Engine         plan.DatabaseEngine
	Name, Revision string
	Saved, Current dbGrants
	Destinations   map[string][]string
}
type GrantChange struct {
	Database      string
	Before, After []string
}
type GrantHistory struct {
	Engine  plan.DatabaseEngine
	Login   string
	Changes []GrantChange
}

func HasDBUsers(p storage.Point, e plan.DatabaseEngine) bool {
	return p.Supports(UsersPart(e)) && (e == plan.MySQLEngine && p.MySQLUserIndex || e == plan.PostgresEngine && p.PostgresUserIndex)
}

func mergePrivileges(a, b []string) []string {
	if allPrivileges(a) || allPrivileges(b) {
		return []string{"ALL PRIVILEGES"}
	}
	return plan.Normalized(slices.Concat(a, b))
}

func (v UserReview) Changes(choice *job.DBUserSelection) ([]GrantChange, error) {
	if choice == nil || !choice.Confirm || v.Revision == "" || choice.Revision != v.Revision {
		return nil, UsersChanged
	}
	var steps []GrantChange
	used := map[string]bool{}
	for _, source := range slices.Sorted(maps.Keys(choice.Targets)) {
		dest := choice.Targets[source]
		want := v.Saved[source]
		before := v.Current[dest]
		if !slices.Contains(v.Destinations[source], dest) || used[dest] || !validGrants(v.Engine, want) {
			return nil, refuse.Denied
		}
		used[dest] = true
		if v.Engine == plan.PostgresEngine && (!allPrivileges(want) || len(before) > 0 && !allPrivileges(before)) {
			return nil, refuse.Denied
		}
		if !choice.Replace {
			want = mergePrivileges(before, want)
		}
		if !slices.Equal(before, want) {
			steps = append(steps, GrantChange{dest, before, want})
		}
	}
	if v.Current != nil && len(steps) == 0 {
		return nil, refuse.Invalid
	}
	return steps, nil
}

// cPanel replaces the complete MySQL privilege list. The request names
// only reviewed mappings. Privilege strings are always derived server-side.
func ApplyDBPair(ctx context.Context, a account.Account, e plan.DatabaseEngine, user string, step GrantChange) error {
	args := map[string]string{"user": user, "database": step.Database}
	switch e {
	case plan.MySQLEngine:
		if len(step.After) == 0 {
			return MySQLAPI(ctx, a, "revoke_access_to_database", args, nil)
		}
		if !validGrants(e, step.After) {
			return refuse.Denied
		}
		args["privileges"] = strings.Join(step.After, ",")
		return MySQLAPI(ctx, a, "set_privileges_on_database", args, nil)
	case plan.PostgresEngine:
		if len(step.After) == 0 {
			return a.UAPI(ctx, "Postgresql", "revoke_all_privileges", args, nil)
		}
		if allPrivileges(step.After) {
			return a.UAPI(ctx, "Postgresql", "grant_all_privileges", args, nil)
		}
	}
	return refuse.Denied
}
