package main

import (
	"context"
	"errors"
	"log"
	"maps"
	"slices"
	"sync"
	"time"
)

const groupsFile = "account-groups"

type GroupJob struct {
	After          *afterJob  `json:",omitempty"`
	Clone          *cloneSpec `json:",omitempty"`
	Enrol, Profile string     `json:",omitempty"`
	Version        string
	Plan           BackupPlan
	Filter         GroupFilter
	Report         *GroupReport `json:",omitempty"`
}

type GroupReport struct {
	RunID             string            `json:",omitempty"`
	Members           []monitoredMember `json:",omitempty"`
	Enrolled          []string          `json:",omitempty"`
	Time              time.Time
	Matched, Queued   int
	Unavailable, Busy []string
}

type groupPreview struct {
	newAccounts map[string]Identity
	Members     []groupMember
	Unavailable []string
	Approval    string
}

// Group definitions are immutable after publication. An account stores
// only its queue receipt and the version that authorised the request.
type groupStore struct {
	filters []savedFilter
	mu      sync.Mutex
	jobs    []GroupJob
	wake    chan struct{}
}

func (gs *groupStore) snapshot() []GroupJob {
	gs.mu.Lock()
	defer gs.mu.Unlock()
	return gs.jobs
}

func findGroup(jobs []GroupJob, id string) (GroupJob, error) {
	for _, g := range jobs {
		if g.Plan.ID == id {
			return g, nil
		}
	}
	return GroupJob{}, missing
}

func (gs *groupStore) publish(jobs []GroupJob) error {
	if err := (groupBook{1, gs.filters, jobs}).write(configDir); err != nil {
		return err
	}
	gs.jobs = jobs
	return nil
}

func changeGroup(jobs []GroupJob, g GroupJob, remove bool, library ...savedFilter) ([]GroupJob, error) {
	var state State
	for _, item := range jobs {
		state.Plans = append(state.Plans, item.Plan)
	}
	idx := slices.IndexFunc(jobs, func(item GroupJob) bool { return item.Plan.ID == g.Plan.ID })
	if g.Plan.ID != "" && (idx < 0 || jobs[idx].Version != g.Version) {
		return nil, groupChanged
	}
	if remove {
		if idx < 0 {
			return nil, invalid
		}
		for _, item := range jobs {
			if item.After != nil && item.After.PlanID == g.Plan.ID {
				return nil, scheduleInUse
			}
		}
		return slices.Delete(slices.Clone(jobs), idx, idx+1), nil
	}
	if !g.validClone() || idx >= 0 && (g.Clone == nil) != (jobs[idx].Clone == nil) {
		return nil, cloneInvalid
	}
	if err := g.Filter.bind(library); err != nil {
		return nil, err
	}
	next, err := state.changePlan(Request{Plan: &g.Plan, PlanID: g.Plan.ID}, false)
	if err != nil {
		return nil, err
	}
	g.Version, g.Report = token(), nil
	jobs = slices.Clone(jobs)
	if idx < 0 {
		g.Plan = next.Plans[len(next.Plans)-1]
		jobs = append(jobs, g)
	} else {
		g.Plan = next.Plans[idx]
		jobs[idx] = g
	}
	if !validLinks(jobs) {
		return nil, scheduleInvalid
	}
	return jobs, nil
}

func (gs *groupStore) update(g GroupJob, remove bool) error {
	gs.mu.Lock()
	defer gs.mu.Unlock()
	if !remove {
		// Pausing an existing job is always possible even if its storage
		// profile is no longer available.
		old, err := findGroup(gs.jobs, g.Plan.ID)
		pausing := err == nil && g.Plan.Disabled && g.Enrol == old.Enrol && g.Profile == old.Profile && g.Filter.Status == old.Filter.Status
		if !pausing {
			if err = g.bindProfile(); err != nil {
				return err
			}
		}
	}
	jobs, err := changeGroup(gs.jobs, g, remove, gs.filters...)
	if err != nil {
		return err
	}
	// The vault takes the same lock while linking its configuration files.
	lock, err := acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = gs.publish(jobs); err != nil {
		return err
	}
	select {
	case gs.wake <- struct{}{}:
	default:
	}
	return nil
}

func (s *Service) groupAction(ctx context.Context, q Request, uid uint32) (Result, error) {
	var res Result
	if uid != 0 {
		return res, denied
	}
	if q.Action == "groupRuns" {
		res.GroupRuns = s.runHistory()
		return res, nil
	}
	if q.Action == "groupProfiles" {
		dests, err := profiles()
		if err != nil {
			return res, err
		}
		res.GroupProfiles = make(map[string]string, len(dests))
		for name, path := range dests {
			res.GroupProfiles[name] = reviewDigest([]string{name, path})
		}
		return res, nil
	}
	if q.Action == "groupJobs" {
		book := s.groups.book()
		res.Groups = slices.Clone(book.Jobs)
		for i, g := range res.Groups {
			if g.Report != nil && g.Report.Time.IsZero() {
				res.Groups[i].Report = nil
			}
		}
		res.Filters = book.entries()
		return res, nil
	}
	if q.Group == nil {
		return res, invalid
	}
	g := *q.Group
	switch q.Action {
	case "saveGroup", "removeGroup":
		if q.Action == "saveGroup" && g.Clone != nil && !g.Plan.Disabled {
			if _, err := g.destination(); err != nil {
				return res, err
			}
			if q.Confirmation != g.Clone.Peer {
				return res, cloneInvalid
			}
		}
		return res, s.groups.update(g, q.Action == "removeGroup")
	case "runGroup":
		saved, err := findGroup(s.groups.snapshot(), g.Plan.ID)
		if err != nil || saved.Plan.Disabled || saved.Version != g.Version {
			return res, groupChanged
		}
		g = saved
		if g.Clone != nil && q.Confirmation != g.Clone.Peer {
			return res, cloneInvalid
		}
		if err := g.bindProfile(); err != nil {
			return res, err
		}
	case "previewGroup":
		if g.Clone != nil {
			saved, err := findGroup(s.groups.snapshot(), g.Plan.ID)
			if err != nil || saved.Version != g.Version || saved.Clone == nil || reviewDigest(saved.Clone) != reviewDigest(g.Clone) {
				return res, groupChanged
			}
			g = saved
		}
		if err := g.bindProfile(); err != nil {
			return res, err
		}
		if err := g.Filter.bind(s.groups.book().Filters); err != nil {
			return res, err
		}
	default:
		return res, invalid
	}
	select {
	case s.reads <- struct{}{}:
		defer func() { <-s.reads }()
	default:
		return res, busy
	}
	tenants := s.registry()
	preview, err := matchAccounts(ctx, tenants, g)
	if err != nil {
		return res, err
	}
	if q.Action == "previewGroup" {
		res.GroupPreview = &preview
		return res, nil
	}
	if preview.Approval != q.Approval || len(preview.Members) == 0 {
		return res, groupChanged
	}
	return s.dispatchGroup(ctx, tenants, g, preview, groupStart{}, time.Now())
}

type matchState uint8

const (
	noMatch matchState = iota
	matched
	unknown
)

type accountCheck struct {
	member  groupMember
	results []matchState
}

// Keep cPanel reads bounded and ordered. Reuse the same account metadata
// and lazy quota reading across every before/after pair in an edit.
func scanFilters(ctx context.Context, tenants map[string]*Tenant, filters []GroupFilter, discover bool) ([]accountCheck, error) {
	names, err := groupNames(tenants, discover)
	if err != nil {
		return nil, err
	}
	rows := make([]accountCheck, len(names))
	var wg sync.WaitGroup
	workers := min(4, len(names))
	for start := range workers {
		wg.Go(func() {
			for i := start; i < len(names) && ctx.Err() == nil; i += workers {
				m, usage, e := sampleAccount(ctx, names[i], tenants[names[i]])
				row := accountCheck{member: m, results: make([]matchState, len(filters))}
				for n, f := range filters {
					if e != nil {
						row.results[n] = unknown
						continue
					}
					if usage == nil {
						continue
					}
					match, err := f.matches(m, usage)
					if err != nil {
						row.results[n] = unknown
					} else if match {
						row.results[n] = matched
					}
				}
				rows[i] = row
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}

func matchAccounts(ctx context.Context, tenants map[string]*Tenant, g GroupJob) (groupPreview, error) {
	var preview groupPreview
	rows, err := scanFilters(ctx, tenants, []GroupFilter{g.Filter}, g.Enrol != "")
	if err != nil {
		return preview, err
	}
	var identities []Identity
	for _, row := range rows {
		m := row.member
		switch row.results[0] {
		case unknown:
			preview.Unavailable = append(preview.Unavailable, m.Name)
		case matched:
			if m.New {
				if preview.newAccounts == nil {
					preview.newAccounts = make(map[string]Identity)
				}
				preview.newAccounts[m.Name] = m.identity
			}
			identities = append(identities, m.identity)
			preview.Members = append(preview.Members, m)
		}
	}
	preview.Approval = reviewDigest([]any{g.Plan.ID, g.Version, g.Filter, g.Enrol, g.Profile, g.Clone, identities, preview.Members, preview.Unavailable})
	return preview, nil
}

func (t *Tenant) queueGroup(g GroupJob, member groupMember, slot string, now time.Time, run groupRun) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.retired || t.switching || t.repo.Held != nil || t.repo.Directory != "" || g.Plan.Disabled {
		return denied
	}
	s := t.state
	j := Job{ID: token(), Action: "backup", Created: now, State: "Queued", PlanID: g.Plan.ID, PlanName: g.Plan.Name, GroupVersion: g.Version, GroupRun: run.ID, groupGate: run.gate}
	if slot != "" {
		if s.GroupSlots[j.PlanID] == slot {
			if run.ID != "" {
				return busy
			}
			return nil
		}
		s.GroupSlots = maps.Clone(s.GroupSlots)
		if s.GroupSlots == nil {
			s.GroupSlots = map[string]string{}
		}
		s.GroupSlots[j.PlanID] = slot
		j.Action = "scheduled"
	}
	if g.Clone != nil {
		j.Action = "clone"
		j.Target = g.Clone.Peer
		if member.identity != t.repo.Identity {
			return cloneChanged
		}
		j.CloneBinding = reviewDigest([]any{member.identity, member.accountDetails})
	}
	j.configure(s.QueuePolicy, g.Plan)
	if err := s.enqueue(j, true); err != nil {
		return err
	}
	return t.save(s)
}

// Reserve a scheduled slot before writing any account receipts. A crash
// during admission aborts that invocation instead of repeating a hook.
func (s *Service) dispatchGroup(ctx context.Context, tenants map[string]*Tenant, g GroupJob, preview groupPreview, start groupStart, now time.Time) (Result, error) {
	slot := start.slot
	if g.Clone != nil {
		if _, err := g.destination(); err != nil {
			return Result{}, err
		}
	}
	var enrolled []string
	if len(preview.newAccounts) > 0 {
		tenants = maps.Clone(tenants)
		for _, m := range preview.Members {
			if !m.New {
				continue
			}
			if ctx.Err() != nil {
				return Result{}, ctx.Err()
			}
			t, err := s.enrolMember(ctx, g, preview.newAccounts[m.Name], start.parent)
			if err != nil {
				continue
			}
			tenants[m.Name] = t
			enrolled = append(enrolled, m.Name)
		}
	}
	gs := &s.groups
	gs.mu.Lock()
	defer gs.mu.Unlock()
	idx := slices.IndexFunc(gs.jobs, func(item GroupJob) bool { return item.Plan.ID == g.Plan.ID && item.Version == g.Version })
	if idx < 0 || gs.jobs[idx].Plan.Disabled || start.parent != nil && !start.parent.currentParent(gs.jobs) {
		return Result{}, groupChanged
	}
	// The vault takes the same lock while linking its configuration files.
	lock, err := acquire("enrol.lock")
	if err != nil {
		return Result{}, err
	}
	defer lock.Close()
	if slot != "" && start.parent == nil {
		if reviewDigest(gs.jobs[idx].Plan.Times) == slot {
			return Result{}, busy
		}
		jobs := slices.Clone(gs.jobs)
		jobs[idx].Plan.Times = g.Plan.Times
		if err := gs.publish(jobs); err != nil {
			return Result{}, err
		}
	}
	run := s.newRun(g, preview, tenants, slot != "", now)
	run.linkJobs(gs.jobs)
	if start.parent != nil {
		run.ParentRun = start.parent.ID
	}
	if err := s.runs.save(run); err != nil {
		return Result{}, err
	}
	report := GroupReport{RunID: run.ID, Members: monitorMembers(g, tenants, preview, now), Time: now, Enrolled: enrolled, Matched: len(preview.Members), Unavailable: preview.Unavailable}
	var batch []BatchResult
	defer s.signal()
	defer func() {
		if run.Phase == "Admitting" {
			run.Phase, run.Status, run.Blocked = "Blocked", "Interrupted", true
			run.Counts.Queued = report.Queued
			s.saveRun(run)
		}
	}()
	for _, m := range preview.Members {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		entry := BatchResult{Account: m.Name}
		if tenants[m.Name] == nil {
			entry.Reason = "Could not enrol account. Check the destination and current account details."
			report.Busy = append(report.Busy, m.Name)
		} else if err := tenants[m.Name].queueGroup(g, m, slot, now, run); err != nil {
			entry.Reason = "Could not queue job"
			if errors.Is(err, busy) {
				entry.Reason = "Already queued or running"
			}
			report.Busy = append(report.Busy, m.Name)
		} else {
			entry.Queued = true
			report.Queued++
		}
		batch = append(batch, entry)
	}
	jobs := slices.Clone(gs.jobs)
	jobs[idx].Report = &report
	if err := gs.publish(jobs); err != nil {
		return Result{}, err
	}
	ready := run
	ready.Counts.Queued, ready.Phase = report.Queued, "Waiting"
	if err := s.runs.save(ready); err != nil {
		return Result{}, err
	}
	run = ready
	return Result{RunID: run.ID, Batch: batch}, nil
}

func (s *Service) groupLoop(ctx context.Context) {
	ticker := time.NewTimer(time.Minute)
	defer ticker.Stop()
	for {
		for _, g := range s.groups.snapshot() {
			if ctx.Err() != nil {
				return
			}
			state := State{Plans: []BackupPlan{g.Plan}}
			now := time.Now()
			if _, due := state.due(now); !due {
				continue
			}
			g.Plan = state.Plans[0]
			slot := reviewDigest(g.Plan.Times)
			tenants := s.registry()
			preview, err := matchAccounts(ctx, tenants, g)
			if err == nil {
				_, err = s.dispatchGroup(ctx, tenants, g, preview, groupStart{slot: slot}, now)
			}
			if err != nil && ctx.Err() == nil {
				log.Printf("group schedule %s: %v", g.Plan.ID, err)
			}
		}
		ticker.Reset(time.Until(s.followJobs(ctx, time.Now())))
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.groups.wake:
		}
	}
}

func (t *Tenant) liveGroup(ctx context.Context, j Job) (BackupPlan, error) {
	if t.groups == nil {
		return BackupPlan{}, groupChanged
	}
	g, err := findGroup(t.groups.snapshot(), j.PlanID)
	if err != nil || g.Version != j.GroupVersion || g.Plan.Disabled {
		return BackupPlan{}, groupChanged
	}
	_, match, err := t.matchGroup(ctx, g.Filter)
	if err != nil {
		return BackupPlan{}, err
	}
	// A quota query can overlap an edit or a pause.
	latest, err := findGroup(t.groups.snapshot(), j.PlanID)
	if !match || err != nil || latest.Plan.Disabled || latest.Version != g.Version {
		return BackupPlan{}, groupChanged
	}
	return g.Plan, nil
}

// Database names on group jobs are suffixes. Resolve them against the
// current target's own prefix, then use the normal account ownership check.
func (a Account) bindGroupDatabases(ctx context.Context, p BackupPlan) (BackupPlan, error) {
	p.Scope.MySQL, p.Scope.Postgres = p.Scope.MySQL.normalized(), p.Scope.Postgres.normalized()
	for _, e := range databaseEngines {
		f := p.Scope.filter(e)
		if f == nil || len(f.Names) == 0 {
			continue
		}
		prefix, err := a.databasePrefix(ctx, e)
		if err != nil {
			return p, err
		}
		for i, v := range f.Names {
			f.Names[i] = prefix + v
		}
	}
	return p, nil
}
