package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/refuse"
)

type BatchResult struct {
	Account string
	Saved   bool `json:",omitempty"`
	Queued  bool
	Reason  string
}

type PlanTarget struct {
	Name string
	account.Details
}

func (s *Service) planTargets(_ context.Context, c *call, in planName) (Result, error) {
	var res Result
	tenants := s.registry()
	source := tenants[c.account]
	if source == nil || in.PlanID == "" {
		return res, refuse.Invalid
	}
	if _, err := source.view().Plan(in.PlanID); err != nil {
		return res, err
	}
	for name, tenant := range tenants {
		if tenant.repo.Held != nil || name == c.account || (tenant.repo.Directory == "") != (source.repo.Directory == "") {
			continue
		}
		target := PlanTarget{Name: name}
		if tenant.repo.Directory == "" {
			who, details, err := account.InspectAccount(name)
			if err != nil || who != tenant.repo.Identity {
				continue
			}
			target.Details = details
		}
		res.PlanTargets = append(res.PlanTargets, target)
	}
	slices.SortFunc(res.PlanTargets, func(a, b PlanTarget) int { return strings.Compare(a.Name, b.Name) })
	return res, nil
}

type accountList struct{ Targets []string }

// chosen checks a whole selection before anything changes.
func (s *Service) chosen(names []string, check func(string, *Tenant) error) (map[string]*Tenant, error) {
	if len(names) == 0 || len(names) > 200 {
		return nil, refuse.Invalid
	}
	tenants := s.registry()
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		t := tenants[name]
		if seen[name] || t == nil || t.repo.Held != nil {
			return nil, refuse.Invalid
		}
		if err := check(name, t); err != nil {
			return nil, err
		}
		seen[name] = true
	}
	return tenants, nil
}

// forEach queues the same work for several accounts. One busy account does
// not block the rest. Every job is saved on its own and reported.
func (s *Service) forEach(action string, queue func(*call) error) func(context.Context, *call, accountList) (Result, error) {
	return func(_ context.Context, _ *call, in accountList) (Result, error) {
		var res Result
		tenants, err := s.chosen(in.Targets, func(string, *Tenant) error { return nil })
		if err != nil {
			return res, err
		}
		for _, name := range in.Targets {
			err := queue(tenants[name].systemCall(action, time.Time{}))
			res.Batch = append(res.Batch, batchResult(name, err, BatchResult{Queued: true}))
		}
		s.signal()
		return res, nil
	}
}

func (c *call) queueActive() error {
	if err := c.tenant.refuseSuspended(); err != nil {
		return err
	}
	return c.queueBackup(backupInput{})
}

func batchResult(name string, err error, success BatchResult) BatchResult {
	item := BatchResult{Account: name}
	switch {
	case err == nil:
		item.Queued, item.Saved = success.Queued, success.Saved
	case errors.Is(err, refuse.Busy):
		item.Reason = "Already busy"
	case errors.Is(err, account.Suspended):
		item.Reason = "Suspended in WHM. Backups are paused."
	default:
		item.Reason = "Could not save job"
	}
	return item
}

type planCopy struct {
	PlanID  string
	Targets []string
}

// copyPlan saves a paused copy of a job in other accounts.
func (s *Service) copyPlan(ctx context.Context, c *call, in planCopy) (Result, error) {
	var res Result
	if len(in.Targets) == 0 || len(in.Targets) > 200 {
		return res, refuse.Invalid
	}
	source := s.registry()[c.account]
	if source == nil || in.PlanID == "" {
		return res, refuse.Invalid
	}
	template, err := source.view().Plan(in.PlanID)
	if err != nil {
		return res, err
	}
	template.ID, template.Disabled = "", true
	tenants, err := s.chosen(in.Targets, func(name string, t *Tenant) error {
		if name == c.account || !template.Scope.Valid(t.repo.Directory != "") {
			return refuse.Invalid
		}
		if t.repo.Directory == "" {
			if who, _, err := account.Identify(name); err != nil || who != t.repo.Identity {
				return refuse.Denied
			}
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	for _, name := range in.Targets {
		next, item := template, BatchResult{Account: name}
		if next.Scope.FilteredDB() {
			if next.Scope, err = source.repo.CopyDatabaseRules(ctx, tenants[name].repo.Account, template.Scope); err != nil {
				item.Reason = "Cannot match the database selection on this account"
				res.Batch = append(res.Batch, item)
				continue
			}
		}
		err := tenants[name].systemCall("savePlan", time.Time{}).savePlan(planChange{Plan: &next})
		if errors.Is(err, refuse.Invalid) {
			item.Reason = "Job name already in use"
		} else {
			item = batchResult(name, err, BatchResult{Saved: true})
		}
		res.Batch = append(res.Batch, item)
	}
	s.signal()
	return res, nil
}
