package service

import (
	"cmp"
	"context"
	"time"

	"thebackup/internal/database"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

type dumpSearch struct {
	ID     string
	Engine plan.DatabaseEngine
}

func (s *Service) listDatabases(ctx context.Context, c *call, in dumpSearch) (Result, error) {
	t, engine := c.tenant, cmp.Or(in.Engine, plan.MySQLEngine)
	state := t.view()
	if !t.databaseAccess(c.uid, state, engine) {
		return Result{}, refuse.Denied
	}
	if p, ok := storage.FindPoint(t.visiblePoints(c.uid, state), in.ID); !ok || !p.Supports(string(engine)) {
		return Result{}, refuse.Invalid
	}
	entries, err := database.DumpList(ctx, t.repo, in.ID, engine)
	return Result{Entries: entries}, err
}

// exportDatabase downloads a dump or imports it into a new database, which
// can take the place of the present one later.
func (s *Service) exportDatabase(_ context.Context, c *call, in exportInput) (Result, error) {
	j := job.Job{Point: in.ID, Path: in.Path, PrepareSwap: in.PrepareSwap}
	return s.done(c, c.queue(in, j, func(state *job.State, _ *job.Job, now time.Time) error {
		engine := database.DumpEngine(in.Path)
		if in.PrepareSwap && (c.action != "restoreDatabase" || !c.tenant.swapAccess(c.uid, *state, engine)) {
			return refuse.Denied
		}
		if err := c.allowed(state, in.Path, now); err != nil {
			return err
		}
		_, err := restorable(state, in.ID, string(engine))
		return err
	}))
}

func (s *Service) reviewSwap(undo bool) func(context.Context, *call, jobInput) (Result, error) {
	return func(ctx context.Context, c *call, in jobInput) (Result, error) {
		review, _, err := c.tenant.reviewSwitch(ctx, c.uid, in.ID, undo, true)
		return Result{Swap: &review}, err
	}
}

type swapChange struct {
	ID, Confirmation, Approval string
	Overwrite                  bool
}

// swapDatabase puts a prepared copy in the place of the present database, or
// the previous data back.
func (s *Service) swapDatabase(undo bool) func(context.Context, *call, swapChange) (Result, error) {
	return func(_ context.Context, c *call, in swapChange) (Result, error) {
		return s.done(c, c.queue(in, job.Job{DBStamp: in.Approval}, func(state *job.State, j *job.Job, now time.Time) error {
			source, err := c.tenant.swapSource(*state, in.ID, c.uid, undo, now)
			if err != nil {
				return err
			}
			p := database.SwapPair(source)
			if in.Confirmation != p.Live || !system.Digest.MatchString(in.Approval) || !in.Overwrite {
				return refuse.Denied
			}
			follows(j, source)
			j.Target, j.Result, j.DBEngine = p.Live, p.Copy, p.Engine
			return nil
		}))
	}
}

type dbUserInput struct {
	ID, Target string
	Engine     plan.DatabaseEngine
}

func (s *Service) listDBUsers(ctx context.Context, c *call, in dbUserInput) (Result, error) {
	users, err := c.tenant.dbUsers(ctx, c.uid, in.Engine, in.ID)
	if err != nil || in.Target == "" {
		return Result{DBUsers: users}, err
	}
	grants, ok := users[in.Target]
	if !ok {
		return Result{}, refuse.Missing
	}
	return Result{DBUsers: database.Logins{in.Target: grants}}, nil
}

func (s *Service) reviewDBUser(ctx context.Context, c *call, in dbUserInput) (Result, error) {
	review, err := c.tenant.planDBUser(ctx, c.uid, in.Engine, in.ID, in.Target)
	return Result{DBReview: &review}, err
}

type dbUserRestore struct {
	ID, Target string
	Engine     plan.DatabaseEngine
	DBUser     *job.DBUserSelection
}

func (s *Service) restoreDBUser(ctx context.Context, c *call, in dbUserRestore) (Result, error) {
	review, err := c.tenant.planDBUser(ctx, c.uid, in.Engine, in.ID, in.Target)
	if err != nil {
		return Result{}, err
	}
	if _, err = review.Changes(in.DBUser); err != nil {
		return Result{}, err
	}
	return s.done(c, c.queueDBUser(in))
}

func (c *call) queueDBUser(in dbUserRestore) error {
	j := job.Job{Point: in.ID, Target: in.Target, DBEngine: in.Engine, DBUser: in.DBUser}
	return c.queue(in, j, func(s *job.State, _ *job.Job, _ time.Time) error {
		if !c.tenant.dbUserAccess(c.uid, *s, in.Engine) {
			return refuse.Denied
		}
		p, ok := storage.FindPoint(s.Points, in.ID)
		if !ok || !database.HasDBUsers(p, in.Engine) || !database.Login(in.Engine, c.tenant.repo.Name, in.Target) || in.DBUser == nil || !in.DBUser.Confirm || !system.Digest.MatchString(in.DBUser.Revision) {
			return refuse.Invalid
		}
		return nil
	})
}

func (s *Service) reviewDBUserUndo(ctx context.Context, c *call, in jobInput) (Result, error) {
	t := c.tenant
	parent, err := t.dbUserUndo(t.view(), in.ID, c.uid, c.now())
	if err != nil || !t.dbUserAllowed(ctx, c.uid, parent.DBEngine) {
		return Result{}, refuse.Denied
	}
	parent.Parent = parent.ID
	changes, err := t.reverseGrants(ctx, parent)
	return Result{DBUndo: changes}, err
}

func (s *Service) undoDBUser(_ context.Context, c *call, in jobInput) (Result, error) {
	return s.done(c, c.queue(in, job.Job{}, func(state *job.State, j *job.Job, now time.Time) error {
		source, err := c.tenant.dbUserUndo(*state, in.ID, c.uid, now)
		if err != nil {
			return err
		}
		follows(j, source)
		j.Target, j.DBEngine = source.Target, source.DBEngine
		return nil
	}))
}
