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

type filterInput struct {
	SavedFilter *groups.SavedFilter
	Approval    string
}

// prepared is the filter as it will be saved.
func (in filterInput) prepared() (groups.SavedFilter, error) {
	if in.SavedFilter == nil {
		return groups.SavedFilter{}, refuse.Invalid
	}
	item := *in.SavedFilter
	item.Name = strings.TrimSpace(item.Name)
	return item, item.Prepare()
}

func (s *Service) showFilters(context.Context, *call, noInput) (Result, error) {
	return Result{Filters: s.groups.book().Entries()}, nil
}

// filterImpact compares the accounts of every job before and after an edit.
func (s *Service) filterImpact(ctx context.Context, b, next groups.Book, item groups.SavedFilter) (groups.FilterImpact, error) {
	select {
	case s.reads <- struct{}{}:
		defer func() { <-s.reads }()
	default:
		return groups.FilterImpact{}, refuse.Busy
	}
	return impact(ctx, b, s.registry(), next, item)
}

func (s *Service) previewFilter(ctx context.Context, _ *call, in filterInput) (Result, error) {
	item, err := in.prepared()
	if err != nil {
		return Result{}, err
	}
	b := s.groups.book()
	next, err := b.EditFilter(item, false, time.Now())
	if err != nil {
		return Result{}, err
	}
	v, err := s.filterImpact(ctx, b, next, item)
	return Result{FilterImpact: &v}, err
}

func (s *Service) saveFilter(ctx context.Context, _ *call, in filterInput) (Result, error) {
	item, err := in.prepared()
	if err != nil {
		return Result{}, err
	}
	b := s.groups.book()
	next, err := b.EditFilter(item, false, time.Now())
	if err != nil {
		return Result{}, err
	}
	if slices.ContainsFunc(b.Jobs, func(job groups.GroupJob) bool { return job.Filter.Uses(item.ID) }) {
		v, err := s.filterImpact(ctx, b, next, item)
		if err != nil {
			return Result{}, err
		}
		if len(v.Jobs) > 0 && in.Approval != v.Approval {
			return Result{}, groups.FilterChanged
		}
	}
	return s.publishFilter(b, item, false)
}

func (s *Service) removeFilter(_ context.Context, _ *call, in filterInput) (Result, error) {
	if in.SavedFilter == nil {
		return Result{}, refuse.Invalid
	}
	b := s.groups.book()
	if _, err := b.EditFilter(*in.SavedFilter, true, time.Now()); err != nil {
		return Result{}, err
	}
	return s.publishFilter(b, *in.SavedFilter, true)
}

// publishFilter applies the edit to the latest state. Reports and schedules
// can advance during a preview, but nobody may have changed a definition.
func (s *Service) publishFilter(reviewed groups.Book, item groups.SavedFilter, remove bool) (Result, error) {
	gs := &s.groups
	gs.mu.Lock()
	defer gs.mu.Unlock()
	current := gs.book()
	if current.DefinitionVersion() != reviewed.DefinitionVersion() {
		return Result{}, groups.FilterChanged
	}
	next, err := current.EditFilter(item, remove, time.Now())
	if err != nil {
		return Result{}, err
	}
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return Result{}, err
	}
	defer lock.Close()
	if err = gs.save(next); err != nil {
		return Result{}, err
	}
	select {
	case gs.wake <- struct{}{}:
	default:
	}
	s.monitors.signal()
	return Result{Filters: next.Entries()}, nil
}
