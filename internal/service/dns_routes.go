package service

import (
	"context"
	"maps"
	"slices"
	"time"

	"thebackup/internal/dns"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

func (s *Service) listZones(ctx context.Context, c *call, in pointInput) (Result, error) {
	t := c.tenant
	state := t.view()
	if !t.dnsAccess(c.uid, state) {
		return Result{}, refuse.Denied
	}
	if _, err := restorable(&state, in.ID, "dns"); err != nil {
		return Result{}, err
	}
	files, err := dns.Files(ctx, t.repo, in.ID)
	return Result{Zones: slices.Sorted(maps.Keys(files))}, err
}

type zoneInput struct{ ID, Target string }

func (s *Service) reviewZone(ctx context.Context, c *call, in zoneInput) (Result, error) {
	review, _, err := c.tenant.dnsPreview(ctx, c.uid, in.ID, in.Target)
	return Result{DNS: &review}, err
}

type zoneRestore struct {
	ID, Target string
	Overwrite  bool
	DNS        *job.DNSSelection
}

func (s *Service) restoreZone(ctx context.Context, c *call, in zoneRestore) (Result, error) {
	review, live, err := c.tenant.dnsPreview(ctx, c.uid, in.ID, in.Target)
	if err != nil {
		return Result{}, err
	}
	changes, err := review.Selected(in.DNS, in.Overwrite)
	if err != nil {
		return Result{}, err
	}
	if _, _, err = dns.ZoneUpdate(in.Target, live, changes); err != nil {
		return Result{}, err
	}
	return s.done(c, c.queueZone(in))
}

func (c *call) queueZone(in zoneRestore) error {
	return c.queue(in, job.Job{Point: in.ID, Target: in.Target, Overwrite: in.Overwrite, DNS: in.DNS}, func(s *job.State, _ *job.Job, _ time.Time) error {
		if !c.tenant.dnsAccess(c.uid, *s) {
			return refuse.Denied
		}
		if _, err := restorable(s, in.ID, "dns"); err != nil {
			return err
		}
		if !plan.ZoneName(in.Target) || in.DNS == nil || !system.Digest.MatchString(in.DNS.Revision) || len(in.DNS.Groups) == 0 {
			return refuse.Invalid
		}
		return nil
	})
}

func (s *Service) undoZone(_ context.Context, c *call, in jobInput) (Result, error) {
	return s.done(c, c.queueUndo(in, c.tenant.dnsUndo))
}
