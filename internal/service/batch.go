package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/plan"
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

func (s *Service) planTargets(q Request, uid uint32) (Result, error) {
	var res Result
	if uid != 0 {
		return res, refuse.Denied
	}
	tenants := s.registry()
	source := tenants[q.Account]
	if source == nil || q.PlanID == "" {
		return res, refuse.Invalid
	}
	if _, err := source.view().Plan(q.PlanID); err != nil {
		return res, err
	}
	for name, tenant := range tenants {
		if tenant.repo.Held != nil || name == q.Account || (tenant.repo.Directory == "") != (source.repo.Directory == "") {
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

// Validate every target before the first enqueue. One busy account does
// not block the rest. Persist each job separately and report every result.
func (s *Service) batch(ctx context.Context, q Request, uid uint32) (Result, error) {
	var res Result
	if uid != 0 {
		return res, refuse.Denied
	}
	if len(q.Targets) == 0 || len(q.Targets) > 200 {
		return res, refuse.Invalid
	}
	tenants := s.registry()
	var template *plan.BackupPlan
	if q.Action == "copyPlan" {
		source := tenants[q.Account]
		if source == nil || q.PlanID == "" {
			return res, refuse.Invalid
		}
		p, err := source.view().Plan(q.PlanID)
		if err != nil {
			return res, err
		}
		p.ID = ""
		p.Disabled = true
		template = &p
	}
	seen := make(map[string]bool, len(q.Targets))
	for _, name := range q.Targets {
		if seen[name] || tenants[name] == nil || tenants[name].repo.Held != nil {
			return res, refuse.Invalid
		}
		if template != nil {
			target := tenants[name].repo
			if name == q.Account || !template.Scope.Valid(target.Directory != "") {
				return res, refuse.Invalid
			}
			if target.Directory == "" {
				who, _, err := account.Identify(name)
				if err != nil || who != target.Identity {
					return res, refuse.Denied
				}
			}
		}
		seen[name] = true
	}
	request := Request{Action: "backup"}
	switch q.Action {
	case "batchCheck":
		request.Action = "check"
	case "copyPlan":
		request = Request{Action: "savePlan", Plan: template}
	}
	for _, name := range q.Targets {
		item := BatchResult{Account: name}
		if template != nil && template.Scope.FilteredDB() {
			copy := *template
			scope, err := tenants[q.Account].repo.CopyDatabaseRules(ctx, tenants[name].repo.Account, template.Scope)
			if err != nil {
				item.Reason = "Cannot match the database selection on this account"
				res.Batch = append(res.Batch, item)
				continue
			}
			copy.Scope = scope
			request.Plan = &copy
		}
		var err error
		if request.Action == "backup" {
			err = tenants[name].refuseSuspended()
		}
		if err == nil {
			err = tenants[name].request(request, uid, "Administrator", time.Now())
		}
		switch {
		case err == nil:
			item.Queued = template == nil
			item.Saved = template != nil
		case template != nil && errors.Is(err, refuse.Invalid):
			item.Reason = "Job name already in use"
		case errors.Is(err, refuse.Busy):
			item.Reason = "Already busy"
		case errors.Is(err, account.Suspended):
			item.Reason = "Suspended in WHM. Backups are paused."
		default:
			item.Reason = "Could not save job"
		}
		res.Batch = append(res.Batch, item)
	}
	s.signal()
	return res, nil
}
