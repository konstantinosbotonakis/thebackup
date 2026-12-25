package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var filterChanged = refuse(http.StatusConflict, "The saved filter or its linked jobs changed. Refresh and review the current selection.")
var filterInUse = refuse(http.StatusConflict, "This filter is still linked to a shared job. Remove its links before deleting it.")
var filterNameTaken = refuse(http.StatusBadRequest, "Choose a different filter name. Another filter already uses this one.")
var filterInvalid = refuse(http.StatusBadRequest, "Enter a name and a valid account selection. Saved filters cannot contain other saved filters.")

type savedFilter struct {
	ID, Version, Name string
	Filter            GroupFilter
}

// A filter and every job that references it form a single on-disk generation.
type groupBook struct {
	Schema  int
	Filters []savedFilter
	Jobs    []GroupJob
}

func (gs *groupStore) book() groupBook {
	gs.mu.Lock()
	defer gs.mu.Unlock()
	return groupBook{1, gs.filters, gs.jobs}
}

func loadGroups(dir string) (groupBook, error) {
	path := filepath.Join(dir, groupsFile)
	if err := private(path, false); errors.Is(err, os.ErrNotExist) {
		return groupBook{Schema: 1}, nil
	} else if err != nil {
		return groupBook{}, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return groupBook{}, err
	}
	return parseGroupBook(raw)
}
func parseGroupBook(raw []byte) (groupBook, error) {
	var b groupBook
	raw = bytes.TrimSpace(raw)
	// The original file was a list of self-contained jobs. Keep its IDs,
	// schedules, health records and slot receipts intact.
	if len(raw) > 0 && raw[0] == '[' {
		b.Schema = 1
		if readJSON(bytes.NewReader(raw), &b.Jobs) != nil {
			return groupBook{}, invalid
		}
	} else if readJSON(bytes.NewReader(raw), &b) != nil || b.Schema != 1 || b.Filters == nil {
		return groupBook{}, invalid
	}
	if b.Jobs == nil {
		return groupBook{}, invalid
	}
	seen := map[string]bool{}
	for i := range b.Filters {
		f := &b.Filters[i]
		key := strings.ToLower(f.Name)
		if !digest.MatchString(f.ID) || !digest.MatchString(f.Version) || seen[f.ID] || seen["filter/"+key] || f.prepare() != nil {
			return groupBook{}, invalid
		}
		seen[f.ID], seen["filter/"+key] = true, true
	}
	for i := range b.Jobs {
		g := &b.Jobs[i]
		id := g.Plan.ID
		name := strings.ToLower(g.Plan.Name)
		if g.Enrol != "" && (!username.MatchString(g.Enrol) || !digest.MatchString(g.Profile) || g.Filter.Status == "suspended") || g.Enrol == "" && g.Profile != "" {
			return groupBook{}, invalid
		}
		if !g.validClone() || !digest.MatchString(id) || !digest.MatchString(g.Version) || seen[id] || seen["job/"+name] || g.Filter.bind(b.Filters) != nil {
			return groupBook{}, invalid
		}
		if _, err := (State{Plans: []BackupPlan{g.Plan}}).changePlan(Request{Plan: &g.Plan, PlanID: id}, false); err != nil {
			return groupBook{}, invalid
		}
		seen[id], seen["job/"+name] = true, true
	}
	if !validLinks(b.Jobs) {
		return groupBook{}, invalid
	}
	return b, nil
}
func (b groupBook) write(dir string) error {
	path := filepath.Join(dir, groupsFile)
	if b.Jobs == nil {
		b.Jobs = []GroupJob{}
	}
	if len(b.Filters) == 0 {
		return writeJSON(path, b.Jobs)
	}
	return writeJSON(path, b)
}
func (f *savedFilter) prepare() error {
	if f.Name == "" || strings.TrimSpace(f.Name) != f.Name || utf8.RuneCountInString(f.Name) > 80 ||
		strings.IndexFunc(f.Name, func(r rune) bool { return r == utf8.RuneError || unicode.IsControl(r) || unicode.In(r, unicode.Cf) }) >= 0 || f.Filter.prepare() != nil {
		return filterInvalid
	}
	return nil
}

func (f GroupFilter) uses(id string) bool {
	if id == "" {
		return false
	}
	for _, row := range f.Rows {
		for _, r := range row {
			if r.Field == "saved" && len(r.Values) == 1 && r.Values[0] == id {
				return true
			}
		}
	}
	return false
}

func (b groupBook) editFilter(item savedFilter, remove bool, now time.Time) (groupBook, error) {
	idx := slices.IndexFunc(b.Filters, func(v savedFilter) bool { return v.ID == item.ID })
	if item.ID != "" && (idx < 0 || b.Filters[idx].Version != item.Version) || item.ID == "" && item.Version != "" {
		return b, filterChanged
	}
	if remove {
		if idx < 0 {
			return b, missing
		}
		for _, job := range b.Jobs {
			if job.Filter.uses(item.ID) {
				return b, filterInUse
			}
		}
		b.Filters = slices.Delete(slices.Clone(b.Filters), idx, idx+1)
		return b, nil
	}
	item.Name = strings.TrimSpace(item.Name)
	if err := item.prepare(); err != nil {
		return b, err
	}
	for i, v := range b.Filters {
		if i != idx && strings.EqualFold(v.Name, item.Name) {
			return b, filterNameTaken
		}
	}
	item.Version = token()
	b.Filters = slices.Clone(b.Filters)
	if idx < 0 {
		item.ID = token()
		b.Filters = append(b.Filters, item)
		return b, nil
	}
	old := b.Filters[idx]
	changed := reviewDigest(old.Filter) != reviewDigest(item.Filter)
	if !changed && old.Name == item.Name {
		return b, nil
	}
	b.Filters[idx] = item
	b.Jobs = slices.Clone(b.Jobs)
	for i := range b.Jobs {
		g := &b.Jobs[i]
		if !g.Filter.uses(item.ID) {
			continue
		}
		g.Filter.Rows = slices.Clone(g.Filter.Rows)
		for n, row := range g.Filter.Rows {
			row = slices.Clone(row)
			for k, r := range row {
				if r.Field == "saved" && r.Values[0] == item.ID {
					row[k].Version = item.Version
					row[k].linked = &b.Filters[idx].Filter
				}
			}
			g.Filter.Rows[n] = row
		}
		if changed {
			// Invalidate queued and in-flight selections while preserving Last
			// on each trigger. An edit must not cause the same slot to run twice.
			g.Version = token()
			g.Report = nil
			if !g.Plan.Disabled {
				g.Plan.MonitorSince = monitorStart(backupMonitor{}, g.Plan.Monitor, time.Time{}, now)
			}
		}
	}
	return b, nil
}

type filterChange struct {
	Job, Name, Version, Enrol        string
	Paused                           bool
	Before, After                    int
	Added, Removed, New, Unavailable []string
}
type filterImpact struct {
	RulesChanged bool
	Approval     string
	Selection    groupPreview
	Jobs         []filterChange
}
type libraryEntry struct {
	savedFilter
	UsedBy []string
}

func (b groupBook) entries() []libraryEntry {
	links := make(map[string][]string)
	for _, job := range b.Jobs {
		for _, row := range job.Filter.Rows {
			for _, rule := range row {
				if rule.Field == "saved" {
					id := rule.Values[0]
					links[id] = append(links[id], job.Plan.Name)
				}
			}
		}
	}
	var entries []libraryEntry
	for _, f := range b.Filters {
		names := links[f.ID]
		slices.Sort(names)
		entries = append(entries, libraryEntry{f, slices.Compact(names)})
	}
	slices.SortFunc(entries, func(a, b libraryEntry) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return entries
}

// Compare the saved selection and the proposed one against the same
// account data, with at most one quota lookup per account for all jobs.
func (b groupBook) impact(ctx context.Context, tenants map[string]*Tenant, next groupBook, item savedFilter) (filterImpact, error) {
	var v filterImpact
	filters := []GroupFilter{item.Filter}
	for i, g := range b.Jobs {
		if !g.Filter.uses(item.ID) {
			continue
		}
		v.RulesChanged = next.Jobs[i].Version != g.Version
		v.Jobs = append(v.Jobs, filterChange{Job: g.Plan.ID, Name: g.Plan.Name, Version: g.Version, Enrol: g.Enrol, Paused: g.Plan.Disabled})
		filters = append(filters, g.Filter, next.Jobs[i].Filter)
	}
	rows, err := scanFilters(ctx, tenants, filters, true)
	if err != nil {
		return v, err
	}
	var identities []Identity
	for _, row := range rows {
		member := row.member
		selected := false
		if row.results[0] == matched {
			v.Selection.Members = append(v.Selection.Members, member)
			selected = true
		} else if row.results[0] == unknown {
			v.Selection.Unavailable = append(v.Selection.Unavailable, member.Name)
		}
		for i := range v.Jobs {
			job := &v.Jobs[i]
			if member.New && job.Enrol == "" {
				continue
			}
			before, after := row.results[2*i+1], row.results[2*i+2]
			if before == matched {
				job.Before++
			}
			if after == matched {
				job.After++
				if member.New {
					job.New = append(job.New, member.Name)
				}
			}
			if before == unknown || after == unknown {
				job.Unavailable = append(job.Unavailable, member.Name)
			}
			if before != matched && after == matched {
				job.Added = append(job.Added, member.Name)
			}
			if before == matched && after != matched {
				job.Removed = append(job.Removed, member.Name)
			}
			selected = selected || before == matched || after == matched
		}
		if selected {
			identities = append(identities, member.identity)
		}
	}
	v.Approval = reviewDigest([]any{item, v.Selection, v.Jobs, identities})
	return v, nil
}

func (s *Service) filterAction(ctx context.Context, q Request, uid uint32) (Result, error) {
	if uid != 0 {
		return Result{}, denied
	}
	gs := &s.groups
	b := gs.book()
	if q.Action == "accountFilters" {
		return Result{Filters: b.entries()}, nil
	}
	if q.SavedFilter == nil {
		return Result{}, invalid
	}
	item := *q.SavedFilter
	remove := q.Action == "removeAccountFilter"
	if !remove {
		item.Name = strings.TrimSpace(item.Name)
		if err := item.prepare(); err != nil {
			return Result{}, err
		}
	}
	next, err := b.editFilter(item, remove, time.Now())
	if err != nil {
		return Result{}, err
	}
	if !remove && (q.Action == "previewAccountFilter" || slices.ContainsFunc(b.Jobs, func(job GroupJob) bool { return job.Filter.uses(item.ID) })) {
		select {
		case s.reads <- struct{}{}:
			defer func() { <-s.reads }()
		default:
			return Result{}, busy
		}
		v, err := b.impact(ctx, s.registry(), next, item)
		if err != nil {
			return Result{}, err
		}
		if q.Action == "previewAccountFilter" {
			return Result{FilterImpact: &v}, nil
		}
		if q.Action != "saveAccountFilter" {
			return Result{}, invalid
		}
		if len(v.Jobs) > 0 && q.Approval != v.Approval {
			return Result{}, filterChanged
		}
	}
	gs.mu.Lock()
	defer gs.mu.Unlock()
	// Reports and schedules can advance during a preview. Reapply the edit
	// to their latest state, and reject concurrent definition changes.
	current := groupBook{1, gs.filters, gs.jobs}
	if current.definitionVersion() != b.definitionVersion() {
		return Result{}, filterChanged
	}
	next, err = current.editFilter(item, remove, time.Now())
	if err != nil {
		return Result{}, err
	}
	lock, err := acquire("enrol.lock")
	if err != nil {
		return Result{}, err
	}
	defer lock.Close()
	if err = next.write(configDir); err != nil {
		return Result{}, err
	}
	gs.filters, gs.jobs = next.Filters, next.Jobs
	select {
	case gs.wake <- struct{}{}:
	default:
	}
	s.monitors.signal()
	return Result{Filters: next.entries()}, nil
}
func (b groupBook) definitionVersion() string {
	var versions []string
	for _, f := range b.Filters {
		versions = append(versions, f.Version)
	}
	for _, g := range b.Jobs {
		versions = append(versions, g.Version)
	}
	return reviewDigest(versions)
}
