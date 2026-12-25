package service

import (
	"context"
	"maps"
	"slices"
	"time"

	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/ssl"
	"thebackup/internal/system"
)

func (s *Service) listSites(ctx context.Context, c *call, in pointInput) (Result, error) {
	if err := c.tenant.sslPoint(ctx, c.uid, in.ID); err != nil {
		return Result{}, err
	}
	sites, err := ssl.Sites(ctx, c.tenant.repo.Account)
	return Result{SSLSites: slices.Sorted(maps.Keys(sites))}, err
}

type siteInput struct{ ID, Target string }

func (s *Service) reviewSite(ctx context.Context, c *call, in siteInput) (Result, error) {
	store := ssl.NewSSLArchive()
	defer store.Clear()
	p, err := c.tenant.planSSL(ctx, c.uid, in.ID, in.Target, store)
	return Result{SSL: &p.Review}, err
}

type siteRestore struct {
	ID, Target string
	SSL        *job.SSLSelection
}

func (s *Service) restoreSite(ctx context.Context, c *call, in siteRestore) (Result, error) {
	store := ssl.NewSSLArchive()
	defer store.Clear()
	p, err := c.tenant.planSSL(ctx, c.uid, in.ID, in.Target, store)
	if err != nil {
		return Result{}, err
	}
	if _, err = p.SelectSSL(in.SSL); err != nil {
		return Result{}, err
	}
	return s.done(c, c.queueSite(in))
}

func (c *call) queueSite(in siteRestore) error {
	return c.queue(in, job.Job{Point: in.ID, Target: in.Target, SSL: in.SSL}, func(s *job.State, _ *job.Job, _ time.Time) error {
		if !c.tenant.sslAccess(c.uid, *s) {
			return refuse.Denied
		}
		if _, err := restorable(s, in.ID, "ssl"); err != nil {
			return err
		}
		if !plan.ZoneName(in.Target) || in.SSL == nil || !in.SSL.Confirm || !system.Digest.MatchString(in.SSL.Fingerprint) || !system.Digest.MatchString(in.SSL.Revision) {
			return refuse.Invalid
		}
		return nil
	})
}

func (s *Service) undoSite(_ context.Context, c *call, in jobInput) (Result, error) {
	return s.done(c, c.queueUndo(in, c.tenant.sslUndo))
}
