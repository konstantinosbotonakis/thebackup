package service

import (
	"context"
	"time"

	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

func (s *Service) reviewCron(ctx context.Context, c *call, in pointInput) (Result, error) {
	review, err := c.tenant.cronPreview(ctx, c.uid, in.ID)
	return Result{Cron: &review}, err
}

type cronRestore struct {
	ID        string
	Overwrite bool // Replace the whole table instead of adding the selected lines.
	Cron      *job.CronSelection
}

func (s *Service) restoreCron(ctx context.Context, c *call, in cronRestore) (Result, error) {
	review, err := c.tenant.cronPreview(ctx, c.uid, in.ID)
	if err != nil {
		return Result{}, err
	}
	if _, err = review.Selected(in.Cron, in.Overwrite); err != nil {
		return Result{}, err
	}
	return s.done(c, c.queueCron(in))
}

func (c *call) queueCron(in cronRestore) error {
	return c.queue(in, job.Job{Point: in.ID, Overwrite: in.Overwrite, Cron: in.Cron}, func(s *job.State, _ *job.Job, _ time.Time) error {
		if !c.tenant.cronAccess(c.uid, *s) {
			return refuse.Denied
		}
		if _, err := restorable(s, in.ID, "cron"); err != nil {
			return err
		}
		if in.Cron == nil || !system.Digest.MatchString(in.Cron.Revision) || !in.Cron.Confirm || in.Overwrite == (len(in.Cron.Selected) > 0) {
			return refuse.Invalid
		}
		return nil
	})
}

func (s *Service) undoCron(_ context.Context, c *call, in jobInput) (Result, error) {
	return s.done(c, c.queueUndo(in, c.tenant.cronUndo))
}
