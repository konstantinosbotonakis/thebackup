package service

import (
	"context"
	"time"

	"thebackup/internal/ftp"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

type loginInput struct{ ID, Target string }

func (s *Service) reviewFTP(ctx context.Context, c *call, in loginInput) (Result, error) {
	review, change, err := c.tenant.planFTP(ctx, c.uid, in.ID, in.Target)
	clear(change.Hash)
	return Result{FTP: &review}, err
}

type loginRestore struct {
	ID, Target string
	FTP        *job.FTPSelection
}

func (s *Service) restoreFTP(ctx context.Context, c *call, in loginRestore) (Result, error) {
	_, change, err := c.tenant.planFTP(ctx, c.uid, in.ID, in.Target)
	defer clear(change.Hash)
	if err != nil {
		return Result{}, err
	}
	if err = change.Approve(in.FTP); err != nil {
		return Result{}, err
	}
	return s.done(c, c.queueFTP(in))
}

func (c *call) queueFTP(in loginRestore) error {
	return c.queue(in, job.Job{Point: in.ID, Target: in.Target, FTP: in.FTP}, func(s *job.State, _ *job.Job, _ time.Time) error {
		if !c.tenant.ftpAccess(c.uid, *s) {
			return refuse.Denied
		}
		p, err := restorable(s, in.ID, "ftp")
		if err != nil {
			return err
		}
		if !p.FTPIndex || !ftp.Login(in.Target, c.tenant.repo.Name) || in.FTP == nil || !in.FTP.Confirm || !system.Digest.MatchString(in.FTP.Revision) {
			return refuse.Invalid
		}
		return nil
	})
}

func (s *Service) undoFTP(_ context.Context, c *call, in jobInput) (Result, error) {
	return s.done(c, c.queueUndo(in, c.tenant.ftpUndo))
}
