package service

import (
	"context"
	"errors"
	"log"
	"os"
	"slices"
	"strings"
	"time"

	"thebackup/internal/database"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

func (t *Tenant) databaseAccess(uid uint32, s job.State, engine plan.DatabaseEngine) bool {
	return t.databasePermission(uid, s, engine, false) || t.databasePermission(uid, s, engine, true)
}
func (t *Tenant) databasePermission(uid uint32, s job.State, engine plan.DatabaseEngine, download bool) bool {
	if engine.Module() == "" {
		return false
	}
	action := "Restore"
	if download {
		action = "Download"
	}
	return t.permits(uid, string(engine)+action, engine == plan.MySQLEngine && s.DatabaseRecovery || engine == plan.PostgresEngine && s.PostgresRecovery)
}

func (t *Tenant) recoverDatabase(ctx context.Context, j *job.Job, f *os.File) (err error) {
	a := t.repo.Account
	var limits database.MySQLLimits
	if err = database.MySQLAPI(ctx, a, "get_restrictions", nil, &limits); err != nil {
		return err
	}
	db, login, err := limits.Names(a.Name)
	if err != nil {
		return err
	}
	if exists, e := database.Exists(ctx, a, db); e != nil || exists {
		return errors.New("database name unavailable")
	}
	if j.Grant != "" && !t.liveGrant(*j) {
		return refuse.Denied
	}
	if err = database.MySQLAPI(ctx, a, "create_database", map[string]string{"name": db}, nil); err != nil {
		return database.CheckDatabaseLimit(ctx, a, "mysqldatabases", err)
	}
	j.Result = db
	if err = t.checkpoint(*j); err != nil {
		return err
	}
	if exists, e := database.Exists(ctx, a, db); e != nil || !exists {
		return errors.New("database ownership not confirmed")
	}
	password := "Tb8!" + system.Token()[:32]
	// Record the login first. A lost answer must not leave it behind.
	j.CleanupUser = login
	defer func() {
		e := database.Revoke(ctx, a, j, password)
		// The database server can be on its way back. The next chance to remove the
		// login is only at the next start of the service.
		for start := time.Now(); e != nil && !errors.Is(e, refuse.Denied) && time.Since(start) < time.Minute && system.Pause(ctx); {
			e = database.Revoke(ctx, a, j, password)
		}
		if e != nil {
			err = errors.Join(err, errors.New("database login cleanup requires administrator attention"))
		}
	}()
	if err = t.checkpoint(*j); err != nil {
		return err
	}
	if err = database.MySQLAPI(ctx, a, "create_user", map[string]string{"name": login, "password": password}, nil); err != nil {
		return err
	}
	const privileges = "ALTER,CREATE,CREATE TEMPORARY TABLES,DELETE,DROP,INDEX,INSERT,LOCK TABLES,REFERENCES,SELECT,UPDATE"
	if err = database.MySQLAPI(ctx, a, "set_privileges_on_database", map[string]string{"database": db, "user": login, "privileges": privileges}, nil); err != nil {
		return err
	}
	j.Tables, err = (database.Importer{User: login, Password: password, DB: db, UID: a.UID, Gid: a.GID}).Restore(ctx, f, strings.HasSuffix(j.Path, ".gz"))
	return err
}

// loginLoop removes temporary database logins that a restore had to leave. After
// a start of the whole server the database server can come later than this
// service.
func (s *Service) loginLoop(ctx context.Context) {
	for system.PauseFor(ctx, time.Minute) {
		for _, t := range s.registry() {
			t.removeLogins(ctx)
		}
	}
}

func (t *Tenant) removeLogins(ctx context.Context) {
	for _, j := range t.view().Jobs {
		if j.Action != "restoreDatabase" || j.CleanupUser == "" || j.Active() || ctx.Err() != nil {
			continue
		}
		if database.Revoke(ctx, t.repo.Account, &j, "") != nil {
			continue // The log has the reason since the job or the last start.
		}
		t.mu.Lock()
		s := t.state
		if i := s.JobIndex(j.ID); i >= 0 {
			s.Jobs = slices.Clone(s.Jobs)
			s.Jobs[i].CleanupUser = ""
			if err := t.save(s); err != nil {
				log.Printf("cannot record the removed database login of job %s: %v", j.ID, err)
			}
		}
		t.mu.Unlock()
	}
}
