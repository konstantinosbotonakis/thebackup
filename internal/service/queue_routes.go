package service

import (
	"context"
	"errors"
	"log"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// A system call comes from the schedules and from work for several accounts.
func (t *Tenant) systemCall(action string, at time.Time) *call {
	return &call{action: action, account: t.repo.Name, tenant: t, role: "Administrator", at: at}
}

func (c *call) now() time.Time {
	if c.at.IsZero() {
		return time.Now()
	}
	return c.at
}

// ready checks that the account can change now, and that the caller still has
// the rights from the beginning of the request.
func (c *call) ready() error {
	t := c.tenant
	switch {
	case t.retired || t.switching || t.managing && c.action != "scheduled":
		return refuse.Busy
	case c.role == "" || c.role == "Reseller" && (c.grant == "" || c.grant != t.grantStamp(c.uid) || t.storageRepo().Role(c.uid) != "Reseller"):
		return refuse.Denied
	case t.repo.Held != nil:
		return account.OnHold
	}
	return nil
}

// change edits the state of the account under its lock and saves it.
func (c *call) change(edit func(s *job.State, now time.Time) error) error {
	t := c.tenant
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := c.ready(); err != nil {
		return err
	}
	s := t.state
	if err := edit(&s, c.now()); err != nil {
		return err
	}
	return t.save(s)
}

// jobCheck decides with the current state whether a job may wait in the queue,
// and fills in what only the state knows.
type jobCheck func(s *job.State, j *job.Job, now time.Time) error

// queue is the only way of a request into the queue. The accepted conditions
// are bound to input, which is everything that the caller asked for.
func (c *call) queue(input any, j job.Job, check jobCheck) error {
	return c.queuePlan(input, j, func(s *job.State, j *job.Job, now time.Time) (plan.BackupPlan, error) {
		return plan.BackupPlan{}, check(s, j, now)
	})
}

func (c *call) queuePlan(input any, j job.Job, check func(*job.State, *job.Job, time.Time) (plan.BackupPlan, error)) error {
	return c.change(func(s *job.State, now time.Time) error {
		j.ID, j.Action, j.UID, j.Grant, j.Created, j.State = system.Token(), c.action, c.uid, c.grant, now, "Queued"
		item, err := check(s, &j, now)
		if err != nil {
			return err
		}
		j.PlanID, j.PlanName = item.ID, item.Name
		configure(&j, s.QueuePolicy, item)
		if err = enqueue(s, j, c.common.Enqueue); err != nil {
			return err
		}
		return c.tenant.acceptConditions(c, &s.Jobs[0], input, now)
	})
}

// follows makes a job continue an earlier one of the same account.
func follows(j *job.Job, source job.Job) {
	j.Parent, j.Path, j.Point, j.Totals, j.LiveName = source.ID, source.Path, source.Point, source.Totals, source.LiveName
}

// done answers a change of one account with its new status.
func (s *Service) done(c *call, err error) (Result, error) {
	if err != nil {
		return Result{}, err
	}
	s.signal()
	return s.accountStatus(c.tenant, c.uid, c.role, Result{}), nil
}

type backupInput struct{ PlanID string }

func (s *Service) backup(_ context.Context, c *call, in backupInput) (Result, error) {
	return s.done(c, c.queueBackup(in))
}

func (c *call) queueBackup(in backupInput) error {
	if err := c.tenant.refuseSuspended(); err != nil {
		return err
	}
	return c.queuePlan(in, job.Job{}, func(state *job.State, _ *job.Job, now time.Time) (plan.BackupPlan, error) {
		if state.Off {
			return plan.BackupPlan{}, accountOff
		}
		item := plan.BackupPlan{Monitor: state.Monitor}
		if in.PlanID != "" {
			if c.uid != 0 {
				return item, refuse.Denied
			}
			var err error
			if item, err = state.Plan(in.PlanID); err != nil {
				return item, err
			}
			if item.Disabled {
				return item, refuse.Invalid
			}
		}
		if c.uid == 0 {
			return item, nil
		}
		if allowed := state.OnDemand; c.role == "Reseller" && !c.tenant.permits(c.uid, "backup", allowed) || c.role != "Reseller" && !allowed {
			return item, refuse.Denied
		}
		if withinHour(state.LastRequest, now) {
			return item, rateLimit
		}
		state.LastRequest = now
		return item, nil
	})
}

// withinHour tells that at came less than an hour ago. A moment in the future is
// left from a clock that ran ahead and does not count.
func withinHour(at, now time.Time) bool {
	age := now.Sub(at)
	return age >= 0 && age < time.Hour
}

// scheduled queues the next backup of the schedule. It is no error when
// nothing is due.
func (c *call) scheduled() error {
	idle := false
	err := c.queuePlan(nil, job.Job{}, func(s *job.State, _ *job.Job, now time.Time) (plan.BackupPlan, error) {
		if active(*s) && !c.common.Enqueue {
			return plan.BackupPlan{}, refuse.Busy
		}
		id, due := s.Due(now)
		if !due || c.tenant.repo.MissingAccount() {
			idle = true
			return plan.BackupPlan{}, refuse.Missing
		}
		return s.Plan(id)
	})
	if idle {
		return nil
	}
	return err
}

// scheduleBackup queues a backup when one is due, also behind other work.
func (t *Tenant) scheduleBackup(now time.Time) error {
	c := t.systemCall("scheduled", now)
	c.common.Enqueue = true
	return c.scheduled()
}

// scheduleUpkeep queues the cleanup and the full check that are due. It follows a
// scheduled backup, so an account without a schedule is left alone.
func (t *Tenant) scheduleUpkeep(now time.Time) {
	for _, action := range t.view().Upkeep(t.storageRepo().Repo, now) {
		c := t.systemCall(action, now)
		c.common.Enqueue = true
		// The same work may already wait. The next backup asks again.
		if err := c.queueMaintenance(); err != nil && !errors.Is(err, refuse.Busy) {
			log.Printf("%s: cannot queue %s: %v", t.repo.Name, action, err)
		}
	}
}

func (s *Service) runSchedule(_ context.Context, c *call, _ noInput) (Result, error) {
	return s.done(c, c.scheduled())
}

// maintain checks a repository, reads its list again or removes unused data.
func (s *Service) maintain(_ context.Context, c *call, _ noInput) (Result, error) {
	return s.done(c, c.queueMaintenance())
}

func (c *call) queueMaintenance() error {
	return c.queue(nil, job.Job{}, func(*job.State, *job.Job, time.Time) error { return nil })
}

func (s *Service) syncCopies(_ context.Context, c *call, _ noInput) (Result, error) {
	return s.done(c, c.queue(nil, job.Job{}, func(*job.State, *job.Job, time.Time) error {
		if len(c.tenant.storageRepo().Copies) == 0 {
			return refuse.Invalid
		}
		return nil
	}))
}

// alterJob changes a job that has not finished. It also works for an account
// on hold, whose only jobs bring it back.
func (s *Service) alterJob(c *call, alter func(job.State, time.Time) error) (Result, error) {
	t := c.tenant
	t.mu.Lock()
	err := c.ready()
	if held := t.repo.Held != nil; held && !t.retired && !t.managing {
		err = nil
	}
	if err == nil {
		err = alter(t.state, c.now())
	}
	t.mu.Unlock()
	if err == nil && t.repo.Held != nil {
		s.signal()
		return Result{}, nil
	}
	return s.done(c, err)
}

func (s *Service) cancelJob(_ context.Context, c *call, in jobInput) (Result, error) {
	return s.alterJob(c, func(state job.State, now time.Time) error { return c.tenant.cancelJob(state, in.ID, c.uid, now) })
}

func (s *Service) pauseJob(_ context.Context, c *call, in jobInput) (Result, error) {
	return s.alterJob(c, func(state job.State, _ time.Time) error {
		return c.tenant.changeWaiting(state, in.ID, func(j *job.Job) error { j.Paused = true; return nil })
	})
}

func (s *Service) resumeJob(_ context.Context, c *call, in jobInput) (Result, error) {
	return s.alterJob(c, func(state job.State, _ time.Time) error {
		return c.tenant.changeWaiting(state, in.ID, func(j *job.Job) error { j.Paused = false; return nil })
	})
}

type jobPriority struct {
	ID       string
	Priority plan.Priority
}

func (s *Service) prioritizeJob(_ context.Context, c *call, in jobPriority) (Result, error) {
	return s.alterJob(c, func(state job.State, _ time.Time) error {
		return c.tenant.changeWaiting(state, in.ID, func(j *job.Job) error {
			if in.Priority == "" || !in.Priority.Valid() {
				return refuse.Invalid
			}
			j.Priority = in.Priority
			return nil
		})
	})
}

func (s *Service) retryJob(_ context.Context, c *call, in jobInput) (Result, error) {
	return s.alterJob(c, func(state job.State, now time.Time) error {
		return c.tenant.changeWaiting(state, in.ID, func(j *job.Job) error {
			if j.State != "Retrying" || j.Paused {
				return refuse.Invalid
			}
			j.RetryAt = now
			return nil
		})
	})
}

// restorable finds the backup of a restore or refuses the request.
func restorable(s *job.State, id, part string) (storage.Point, error) {
	p, ok := storage.FindPoint(s.Points, id)
	if !ok || !p.Supports(part) {
		return p, refuse.Invalid
	}
	return p, nil
}

// undoSource finds a finished restore that this caller can still undo.
type undoSource func(s job.State, id string, uid uint32, now time.Time) (job.Job, error)

// reverses turns a job into the undo of an earlier one. An undo works with
// what was saved before the restore, not with the backup.
func (c *call) reverses(j *job.Job, id string, find undoSource, s *job.State, now time.Time) error {
	source, err := find(*s, id, c.uid, now)
	if err != nil {
		return err
	}
	follows(j, source)
	j.Point = ""
	return nil
}

func (c *call) queueUndo(in jobInput, find undoSource) error {
	return c.queue(in, job.Job{}, func(s *job.State, j *job.Job, now time.Time) error {
		if err := c.reverses(j, in.ID, find, s, now); err != nil {
			return err
		}
		j.Target = s.Jobs[s.JobIndex(in.ID)].Target
		return nil
	})
}
