package service

import (
	"context"
	"slices"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/groups"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

func (gs *groupStore) book() groups.Book {
	gs.mu.Lock()
	defer gs.mu.Unlock()
	return groups.Book{Schema: 1, Filters: gs.filters, Jobs: gs.jobs}
}

// Compare the saved selection and the proposed one against the same
// account data, with at most one quota lookup per account for all jobs.
func impact(ctx context.Context, b groups.Book, tenants map[string]*Tenant, next groups.Book, item groups.SavedFilter) (groups.FilterImpact, error) {
	var v groups.FilterImpact
	filters := []groups.GroupFilter{item.Filter}
	for i, g := range b.Jobs {
		if !g.Filter.Uses(item.ID) {
			continue
		}
		v.RulesChanged = next.Jobs[i].Version != g.Version
		v.Jobs = append(v.Jobs, groups.FilterChange{Job: g.Plan.ID, Name: g.Plan.Name, Version: g.Version, Enrol: g.Enrol, Paused: g.Plan.Disabled})
		filters = append(filters, g.Filter, next.Jobs[i].Filter)
	}
	rows, err := scanFilters(ctx, tenants, filters, true)
	if err != nil {
		return v, err
	}
	var identities []account.Identity
	for _, row := range rows {
		member := row.Member
		selected := false
		if row.Results[0] == groups.Matched {
			v.Selection.Members = append(v.Selection.Members, member)
			selected = true
		} else if row.Results[0] == groups.Unknown {
			v.Selection.Unavailable = append(v.Selection.Unavailable, member.Name)
		}
		for i := range v.Jobs {
			job := &v.Jobs[i]
			if member.New && job.Enrol == "" {
				continue
			}
			before, after := row.Results[2*i+1], row.Results[2*i+2]
			if before == groups.Matched {
				job.Before++
			}
			if after == groups.Matched {
				job.After++
				if member.New {
					job.New = append(job.New, member.Name)
				}
			}
			if before == groups.Unknown || after == groups.Unknown {
				job.Unavailable = append(job.Unavailable, member.Name)
			}
			if before != groups.Matched && after == groups.Matched {
				job.Added = append(job.Added, member.Name)
			}
			if before == groups.Matched && after != groups.Matched {
				job.Removed = append(job.Removed, member.Name)
			}
			selected = selected || before == groups.Matched || after == groups.Matched
		}
		if selected {
			identities = append(identities, member.Identity)
		}
	}
	v.Approval = system.ReviewDigest([]any{item, v.Selection, v.Jobs, identities})
	return v, nil
}

func (s *Service) filterAction(ctx context.Context, q Request, uid uint32) (Result, error) {
	if uid != 0 {
		return Result{}, refuse.Denied
	}
	gs := &s.groups
	b := gs.book()
	if q.Action == "accountFilters" {
		return Result{Filters: b.Entries()}, nil
	}
	if q.SavedFilter == nil {
		return Result{}, refuse.Invalid
	}
	item := *q.SavedFilter
	remove := q.Action == "removeAccountFilter"
	if !remove {
		item.Name = strings.TrimSpace(item.Name)
		if err := item.Prepare(); err != nil {
			return Result{}, err
		}
	}
	next, err := b.EditFilter(item, remove, time.Now())
	if err != nil {
		return Result{}, err
	}
	if !remove && (q.Action == "previewAccountFilter" || slices.ContainsFunc(b.Jobs, func(job groups.GroupJob) bool { return job.Filter.Uses(item.ID) })) {
		select {
		case s.reads <- struct{}{}:
			defer func() { <-s.reads }()
		default:
			return Result{}, refuse.Busy
		}
		v, err := impact(ctx, b, s.registry(), next, item)
		if err != nil {
			return Result{}, err
		}
		if q.Action == "previewAccountFilter" {
			return Result{FilterImpact: &v}, nil
		}
		if q.Action != "saveAccountFilter" {
			return Result{}, refuse.Invalid
		}
		if len(v.Jobs) > 0 && q.Approval != v.Approval {
			return Result{}, groups.FilterChanged
		}
	}
	gs.mu.Lock()
	defer gs.mu.Unlock()
	// Reports and schedules can advance during a preview. Reapply the edit
	// to their latest state, and reject concurrent definition changes.
	current := groups.Book{Schema: 1, Filters: gs.filters, Jobs: gs.jobs}
	if current.DefinitionVersion() != b.DefinitionVersion() {
		return Result{}, groups.FilterChanged
	}
	next, err = current.EditFilter(item, remove, time.Now())
	if err != nil {
		return Result{}, err
	}
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return Result{}, err
	}
	defer lock.Close()
	if err = next.Save(system.ConfigDir); err != nil {
		return Result{}, err
	}
	gs.filters, gs.jobs = next.Filters, next.Jobs
	select {
	case gs.wake <- struct{}{}:
	default:
	}
	s.monitors.signal()
	return Result{Filters: next.Entries()}, nil
}
