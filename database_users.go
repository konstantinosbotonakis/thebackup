package main

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const dbUndoLifetime = 24 * time.Hour

type dbUserReview struct {
	Engine         databaseEngine
	Name, Revision string
	Saved, Current dbGrants
	Destinations   map[string][]string
}
type dbUserSelection struct {
	Revision         string
	Confirm, Replace bool
	Targets          map[string]string
}
type dbGrantChange struct {
	Database      string
	Before, After []string
}
type dbGrantHistory struct {
	Engine  databaseEngine
	Login   string
	Changes []dbGrantChange
}

func (t *Tenant) dbUserAccess(uid uint32, s State, e databaseEngine) bool {
	return e.module() != "" && t.permits(uid, e.usersPart(), e == mysqlEngine && s.MySQLUsers || e == postgresEngine && s.PostgresUsers)
}
func (t *Tenant) dbUserAllowed(ctx context.Context, uid uint32, e databaseEngine) bool {
	if !t.dbUserAccess(uid, t.view(), e) || t.storageRepo().role(uid) == "" {
		return false
	}
	return uid == 0 || t.repo.uapi(ctx, "Features", "has_feature", map[string]string{"name": string(e)}, nil) == nil
}
func (p Point) hasDBUsers(e databaseEngine) bool {
	return p.supports(e.usersPart()) && (e == mysqlEngine && p.MySQLUserIndex || e == postgresEngine && p.PostgresUserIndex)
}
func (t *Tenant) dbUsers(ctx context.Context, uid uint32, e databaseEngine, id string) (dbLogins, error) {
	pt, ok := findPoint(t.view().Points, id)
	if !ok || !pt.hasDBUsers(e) || !t.dbUserAllowed(ctx, uid, e) {
		return nil, denied
	}
	users, err := t.repo.savedDBUsers(ctx, e, id)
	if err == nil && !t.dbUserAllowed(ctx, uid, e) {
		return nil, denied
	}
	return users, err
}

func (t *Tenant) planDBUser(ctx context.Context, uid uint32, e databaseEngine, id, name string) (dbUserReview, error) {
	var empty dbUserReview
	users, err := t.dbUsers(ctx, uid, e, id)
	if err != nil {
		return empty, err
	}
	saved, ok := users[name]
	if !ok {
		return empty, missing
	}
	live, err := t.repo.dbDirectory(ctx, e, name)
	if err != nil {
		return empty, err
	}
	v := dbUserReview{Engine: e, Name: name, Saved: saved, Current: live.Logins[name], Destinations: map[string][]string{}}
	if v.Current == nil {
		var limits mysqlLimits
		if t.repo.uapi(ctx, e.module(), "get_restrictions", nil, &limits) != nil || limits.User < len(name) || limits.Prefix != "" && (!dbPrefix.MatchString(limits.Prefix) || !strings.HasPrefix(t.repo.Name, strings.TrimSuffix(limits.Prefix, "_")) || !strings.HasPrefix(name, limits.Prefix)) {
			return empty, dbUsersUnavailable
		}
	}
	for db := range saved {
		if live.Databases[db] {
			v.Destinations[db] = []string{db}
		}
	}
	// A different destination is offered only for a verified copy of this
	// point's database, created by this operator or reviewed by root.
	for _, j := range t.view().Jobs {
		if j.PrepareSwap || j.Action != "restoreDatabase" || j.Point != id || j.State != "Completed" || j.Tables < 1 || !live.Databases[j.Result] || uid != 0 && !t.ownsJob(uid, j) {
			continue
		}
		db := e.dumpName(j.Path)
		if saved[db] != nil && !slices.Contains(v.Destinations[db], j.Result) {
			v.Destinations[db] = append(v.Destinations[db], j.Result)
		}
	}
	// Do not return current grants for databases excluded by the backup.
	allowed := map[string]bool{}
	for _, names := range v.Destinations {
		for _, db := range names {
			allowed[db] = true
		}
	}
	maps.DeleteFunc(v.Current, func(db string, _ []string) bool { return !allowed[db] })
	v.Revision = reviewDigest([]any{t.repo.ID, t.repo.Identity, id, uid, t.grantStamp(uid), v})
	return v, nil
}

func mergePrivileges(a, b []string) []string {
	if allPrivileges(a) || allPrivileges(b) {
		return []string{"ALL PRIVILEGES"}
	}
	return normalized(slices.Concat(a, b))
}

func (v dbUserReview) changes(choice *dbUserSelection) ([]dbGrantChange, error) {
	if choice == nil || !choice.Confirm || v.Revision == "" || choice.Revision != v.Revision {
		return nil, dbUsersChanged
	}
	var steps []dbGrantChange
	used := map[string]bool{}
	for _, source := range slices.Sorted(maps.Keys(choice.Targets)) {
		dest := choice.Targets[source]
		want := v.Saved[source]
		before := v.Current[dest]
		if !slices.Contains(v.Destinations[source], dest) || used[dest] || !v.Engine.validGrants(want) {
			return nil, denied
		}
		used[dest] = true
		if v.Engine == postgresEngine && (!allPrivileges(want) || len(before) > 0 && !allPrivileges(before)) {
			return nil, denied
		}
		if !choice.Replace {
			want = mergePrivileges(before, want)
		}
		if !slices.Equal(before, want) {
			steps = append(steps, dbGrantChange{dest, before, want})
		}
	}
	if v.Current != nil && len(steps) == 0 {
		return nil, invalid
	}
	return steps, nil
}

func (t *Tenant) dbUserUndo(s State, id string, uid uint32, now time.Time) (Job, error) {
	i := s.jobIndex(id)
	if i < 0 || !digest.MatchString(id) {
		return Job{}, missing
	}
	j := s.Jobs[i]
	if j.Action != "restoreDBUser" || !t.ownsJob(uid, j) || !t.dbUserAccess(uid, s, j.DBEngine) || j.State != "Completed" && j.State != "Partial" || j.Unconfirmed || j.DBGrants == 0 || !now.Before(j.Finished.Add(dbUndoLifetime)) {
		return Job{}, denied
	}
	if _, err := os.Stat(filepath.Join(t.repo.Work, "dbundo-"+id)); err != nil {
		return Job{}, missing
	}
	return j, nil
}

func (t *Tenant) reverseGrants(ctx context.Context, j Job) ([]dbGrantChange, error) {
	parent, err := t.dbUserUndo(t.view(), j.Parent, j.UID, time.Now())
	if err != nil {
		return nil, err
	}
	path := filepath.Join(t.repo.Work, "dbundo-"+j.Parent)
	if err = private(path, false); err != nil {
		return nil, err
	}
	var h dbGrantHistory
	if t.repo.loadUndo("db", j.Parent, &h) != nil || h.Login != j.Target || h.Engine != j.DBEngine || len(h.Changes) != parent.DBGrants {
		return nil, invalid
	}
	live, err := t.repo.dbDirectory(ctx, h.Engine, h.Login)
	if err != nil {
		return nil, err
	}
	for i, s := range h.Changes {
		if !live.Databases[s.Database] || !slices.Equal(live.Logins[h.Login][s.Database], s.After) {
			return nil, dbUsersChanged
		}
		h.Changes[i] = dbGrantChange{s.Database, s.After, s.Before}
	}
	return h.Changes, nil
}

func (t *Tenant) checkDBPair(ctx context.Context, j Job, db string, want []string) error {
	if !t.liveGrant(j) || !t.dbUserAllowed(ctx, j.UID, j.DBEngine) {
		return denied
	}
	d, err := t.repo.dbDirectory(ctx, j.DBEngine, j.Target, db)
	if err != nil {
		return err
	}
	if d.Logins[j.Target] == nil || !d.Databases[db] || !slices.Equal(d.Logins[j.Target][db], want) {
		return dbUsersChanged
	}
	return nil
}

// cPanel replaces the complete MySQL privilege list. The request names
// only reviewed mappings. Privilege strings are always derived server-side.
func (a Account) applyDBPair(ctx context.Context, e databaseEngine, user string, step dbGrantChange) error {
	args := map[string]string{"user": user, "database": step.Database}
	switch e {
	case mysqlEngine:
		if len(step.After) == 0 {
			return a.mysqlAPI(ctx, "revoke_access_to_database", args, nil)
		}
		if !e.validGrants(step.After) {
			return denied
		}
		args["privileges"] = strings.Join(step.After, ",")
		return a.mysqlAPI(ctx, "set_privileges_on_database", args, nil)
	case postgresEngine:
		if len(step.After) == 0 {
			return a.uapi(ctx, "Postgresql", "revoke_all_privileges", args, nil)
		}
		if allPrivileges(step.After) {
			return a.uapi(ctx, "Postgresql", "grant_all_privileges", args, nil)
		}
	}
	return denied
}

func (t *Tenant) restoreDBUser(ctx context.Context, j *Job) error {
	if !t.dbUserAllowed(ctx, j.UID, j.DBEngine) {
		return denied
	}
	var steps []dbGrantChange
	create := false
	undo := j.Action == "undoDBUser"
	if undo {
		var err error
		if steps, err = t.reverseGrants(ctx, *j); err != nil {
			return err
		}
	} else {
		review, err := t.planDBUser(ctx, j.UID, j.DBEngine, j.Point, j.Target)
		if err != nil {
			return err
		}
		if steps, err = review.changes(j.DBUser); err != nil {
			return err
		}
		create = review.Current == nil
	}
	if err := t.checkConditions(*j); err != nil {
		return err
	}
	j.DBUser = nil
	j.Stage = "applyDBUser"
	if err := t.checkpoint(*j); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	if create {
		live, err := t.repo.dbDirectory(finish, j.DBEngine, j.Target)
		if err != nil || live.Logins[j.Target] != nil {
			return dbUsersChanged
		}
		if !t.liveGrant(*j) || !t.dbUserAllowed(finish, j.UID, j.DBEngine) {
			return denied
		}
		// Never recover hashes or log a password. New users must set their
		// password in cPanel. Do not retry an ambiguous create or grant it access.
		args := map[string]string{"name": j.Target, "password": "Tb8!" + token()[:32]}
		err = t.repo.uapi(finish, j.DBEngine.module(), "create_user", args, nil)
		clear(args)
		after, check := t.repo.dbDirectory(finish, j.DBEngine, j.Target)
		if err != nil || check != nil || after.Logins[j.Target] == nil || len(after.Logins[j.Target]) != 0 {
			return dbUsersUnconfirmed
		}
		j.DBCreated = true
		if err = t.checkpoint(*j); err != nil {
			return dbUsersUnconfirmed
		}
	}
	history := dbGrantHistory{Engine: j.DBEngine, Login: j.Target}
	var outcome error
	for _, step := range steps {
		if err := t.checkDBPair(finish, *j, step.Database, step.Before); err != nil {
			outcome = err
			break
		}
		writeErr := t.repo.applyDBPair(finish, j.DBEngine, j.Target, step)
		if err := t.checkDBPair(finish, *j, step.Database, step.After); err != nil {
			if writeErr == nil || t.checkDBPair(finish, *j, step.Database, step.Before) != nil {
				return dbUsersUnconfirmed
			}
			outcome = errors.New("cPanel rejected the database grant")
			break
		}
		j.DBGrants++
		history.Changes = append(history.Changes, step)
		if err := t.checkpoint(*j); err != nil {
			return dbUsersUnconfirmed
		}
	}
	if undo {
		if j.DBGrants > 0 && os.Remove(filepath.Join(t.repo.Work, "dbundo-"+j.Parent)) != nil {
			return dbUsersUnconfirmed
		}
	} else if j.DBGrants > 0 {
		if err := t.repo.saveUndo("db", j.ID, history); err != nil {
			return dbUsersUnconfirmed
		}
	}
	if outcome != nil && (j.DBCreated || j.DBGrants > 0) {
		return dbUsersPartial
	}
	return outcome
}
