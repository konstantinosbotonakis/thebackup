package service

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/database"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func (t *Tenant) dbUserAccess(uid uint32, s job.State, e plan.DatabaseEngine) bool {
	return e.Module() != "" && t.permits(uid, database.UsersPart(e), e == plan.MySQLEngine && s.MySQLUsers || e == plan.PostgresEngine && s.PostgresUsers)
}
func (t *Tenant) dbUserAllowed(ctx context.Context, uid uint32, e plan.DatabaseEngine) bool {
	if !t.dbUserAccess(uid, t.view(), e) || t.storageRepo().Role(uid) == "" {
		return false
	}
	return uid == 0 || t.repo.HasFeature(ctx, string(e))
}
func (t *Tenant) dbUsers(ctx context.Context, uid uint32, e plan.DatabaseEngine, id string) (database.Logins, error) {
	pt, ok := storage.FindPoint(t.view().Points, id)
	if !ok || !database.HasDBUsers(pt, e) || !t.dbUserAllowed(ctx, uid, e) {
		return nil, refuse.Denied
	}
	users, err := database.SavedDBUsers(ctx, t.repo, e, id)
	if err == nil && t.repo.NameAt(pt.Time) != t.repo.Name {
		users, err = t.renamedLogins(ctx, e, users)
	}
	if err == nil && !t.dbUserAllowed(ctx, uid, e) {
		return nil, refuse.Denied
	}
	return users, err
}

// renamedLogins gives the logins of a backup from before a rename the names that
// cPanel uses now. A deleted one gets the name that cPanel would accept.
func (t *Tenant) renamedLogins(ctx context.Context, e plan.DatabaseEngine, users database.Logins) (database.Logins, error) {
	now, err := database.Directory(ctx, t.repo.Account, e, "")
	if err != nil {
		return nil, err
	}
	live := func(name string) bool { return now.Databases[name] || now.Logins[name] != nil }
	return users.Renamed(func(name string) string {
		if present := t.repo.Present(name, live); live(present) {
			return present
		}
		return t.repo.Present(name, func(other string) bool { return other != name })
	}), nil
}

func (t *Tenant) planDBUser(ctx context.Context, uid uint32, e plan.DatabaseEngine, id, name string) (database.UserReview, error) {
	var empty database.UserReview
	users, err := t.dbUsers(ctx, uid, e, id)
	if err != nil {
		return empty, err
	}
	saved, ok := users[name]
	if !ok {
		return empty, refuse.Missing
	}
	live, err := database.Directory(ctx, t.repo.Account, e, name)
	if err != nil {
		return empty, err
	}
	v := database.UserReview{Engine: e, Name: name, Saved: saved, Current: live.Logins[name], Destinations: map[string][]string{}}
	if v.Current == nil {
		var limits database.MySQLLimits
		if t.repo.UAPI(ctx, e.Module(), "get_restrictions", nil, &limits) != nil || limits.User < len(name) || limits.Prefix != "" && (!account.DBPrefix.MatchString(limits.Prefix) || !strings.HasPrefix(t.repo.Name, strings.TrimSuffix(limits.Prefix, "_")) || !strings.HasPrefix(name, limits.Prefix)) {
			return empty, database.UsersUnavailable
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
		db := t.repo.Present(e.DumpName(j.Path), func(name string) bool { return live.Databases[name] })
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
	v.Revision = system.ReviewDigest([]any{t.repo.ID, t.repo.Identity, id, uid, t.grantStamp(uid), v})
	return v, nil
}

func (t *Tenant) dbUserUndo(s job.State, id string, uid uint32, now time.Time) (job.Job, error) {
	i := s.JobIndex(id)
	if i < 0 || !system.Digest.MatchString(id) {
		return job.Job{}, refuse.Missing
	}
	j := s.Jobs[i]
	if j.Action != "restoreDBUser" || !t.ownsJob(uid, j) || !t.dbUserAccess(uid, s, j.DBEngine) || j.State != "Completed" && j.State != "Partial" || j.Unconfirmed || j.DBGrants == 0 || !now.Before(j.Finished.Add(database.UndoLifetime)) {
		return job.Job{}, refuse.Denied
	}
	if _, err := os.Stat(filepath.Join(t.repo.Work, "dbundo-"+id)); err != nil {
		return job.Job{}, refuse.Missing
	}
	return j, nil
}

func (t *Tenant) reverseGrants(ctx context.Context, j job.Job) ([]database.GrantChange, error) {
	parent, err := t.dbUserUndo(t.view(), j.Parent, j.UID, time.Now())
	if err != nil {
		return nil, err
	}
	path := filepath.Join(t.repo.Work, "dbundo-"+j.Parent)
	if err = system.Private(path, false); err != nil {
		return nil, err
	}
	var h database.GrantHistory
	if t.repo.LoadUndo("db", j.Parent, &h) != nil || h.Login != j.Target || h.Engine != j.DBEngine || len(h.Changes) != parent.DBGrants {
		return nil, refuse.Invalid
	}
	live, err := database.Directory(ctx, t.repo.Account, h.Engine, h.Login)
	if err != nil {
		return nil, err
	}
	for i, s := range h.Changes {
		if !live.Databases[s.Database] || !slices.Equal(live.Logins[h.Login][s.Database], s.After) {
			return nil, database.UsersChanged
		}
		h.Changes[i] = database.GrantChange{Database: s.Database, Before: s.After, After: s.Before}
	}
	return h.Changes, nil
}

func (t *Tenant) checkDBPair(ctx context.Context, j job.Job, db string, want []string) error {
	if !t.liveGrant(j) || !t.dbUserAllowed(ctx, j.UID, j.DBEngine) {
		return refuse.Denied
	}
	d, err := database.Directory(ctx, t.repo.Account, j.DBEngine, j.Target, db)
	if err != nil {
		return err
	}
	if d.Logins[j.Target] == nil || !d.Databases[db] || !slices.Equal(d.Logins[j.Target][db], want) {
		return database.UsersChanged
	}
	return nil
}

func (t *Tenant) restoreDBUser(ctx context.Context, j *job.Job) error {
	if !t.dbUserAllowed(ctx, j.UID, j.DBEngine) {
		return refuse.Denied
	}
	var steps []database.GrantChange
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
		if steps, err = review.Changes(j.DBUser); err != nil {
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
		live, err := database.Directory(finish, t.repo.Account, j.DBEngine, j.Target)
		if err != nil || live.Logins[j.Target] != nil {
			return database.UsersChanged
		}
		if !t.liveGrant(*j) || !t.dbUserAllowed(finish, j.UID, j.DBEngine) {
			return refuse.Denied
		}
		// Never recover hashes or log a password. New users must set their
		// password in cPanel. Do not retry an ambiguous create or grant it access.
		args := map[string]string{"name": j.Target, "password": "Tb8!" + system.Token()[:32]}
		err = t.repo.UAPI(finish, j.DBEngine.Module(), "create_user", args, nil)
		clear(args)
		after, check := database.Directory(finish, t.repo.Account, j.DBEngine, j.Target)
		if err != nil || check != nil || after.Logins[j.Target] == nil || len(after.Logins[j.Target]) != 0 {
			return database.UsersUnconfirmed
		}
		j.DBCreated = true
		if err = t.checkpoint(*j); err != nil {
			return database.UsersUnconfirmed
		}
	}
	history := database.GrantHistory{Engine: j.DBEngine, Login: j.Target}
	var outcome error
	for _, step := range steps {
		if err := t.checkDBPair(finish, *j, step.Database, step.Before); err != nil {
			outcome = err
			break
		}
		writeErr := database.ApplyDBPair(finish, t.repo.Account, j.DBEngine, j.Target, step)
		if err := t.checkDBPair(finish, *j, step.Database, step.After); err != nil {
			if writeErr == nil || t.checkDBPair(finish, *j, step.Database, step.Before) != nil {
				return database.UsersUnconfirmed
			}
			outcome = errors.New("cPanel rejected the database grant")
			break
		}
		j.DBGrants++
		history.Changes = append(history.Changes, step)
		if err := t.checkpoint(*j); err != nil {
			return database.UsersUnconfirmed
		}
	}
	if undo {
		if j.DBGrants > 0 && os.Remove(filepath.Join(t.repo.Work, "dbundo-"+j.Parent)) != nil {
			return database.UsersUnconfirmed
		}
	} else if j.DBGrants > 0 {
		if err := t.repo.SaveUndo("db", j.ID, history); err != nil {
			return database.UsersUnconfirmed
		}
	}
	if outcome != nil && (j.DBCreated || j.DBGrants > 0) {
		return database.UsersPartial
	}
	return outcome
}
