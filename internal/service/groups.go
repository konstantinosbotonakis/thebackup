package service

import (
	"context"
	"errors"
	"log"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/clone"
	"thebackup/internal/groups"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

// Group definitions are immutable after publication. An account stores
// only its queue receipt and the version that authorised the request.
type groupStore struct {
	mu      sync.Mutex // One change at a time. Starting a job for many accounts holds it for long.
	shown   sync.Mutex // Protects the two lists below. Pages only need this one.
	filters []groups.SavedFilter
	jobs    []groups.GroupJob
	wake    chan struct{}
	settled atomic.Bool // No run time so far still waits for its run.
}

func (gs *groupStore) snapshot() []groups.GroupJob { return gs.book().Jobs }

func (gs *groupStore) book() groups.Book {
	gs.shown.Lock()
	defer gs.shown.Unlock()
	return groups.Book{Schema: 1, Filters: gs.filters, Jobs: gs.jobs}
}

// save writes the new lists first. Only the holder of mu calls it.
func (gs *groupStore) save(b groups.Book) error {
	if err := b.Save(system.ConfigDir); err != nil {
		return err
	}
	gs.shown.Lock()
	defer gs.shown.Unlock()
	gs.filters, gs.jobs = b.Filters, b.Jobs
	return nil
}

func (gs *groupStore) publish(jobs []groups.GroupJob) error {
	return gs.save(groups.Book{Schema: 1, Filters: gs.filters, Jobs: jobs})
}

func (gs *groupStore) update(g groups.GroupJob, remove bool) error {
	gs.mu.Lock()
	defer gs.mu.Unlock()
	if !remove {
		// Pausing an existing job is always possible even if its storage
		// profile is no longer available.
		old, err := groups.FindGroup(gs.jobs, g.Plan.ID)
		pausing := err == nil && g.Plan.Disabled && g.Enrol == old.Enrol && g.Profile == old.Profile && g.Filter.Status == old.Filter.Status
		if !pausing {
			if err = bindProfile(&g); err != nil {
				return err
			}
		}
	}
	jobs, err := groups.ChangeGroup(gs.jobs, g, remove, gs.filters...)
	if err != nil {
		return err
	}
	// The vault takes the same lock while linking its configuration files.
	lock, err := system.Acquire("enrol.lock")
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

func (s *Service) showGroupRuns(context.Context, *call, noInput) (Result, error) {
	return Result{GroupRuns: s.runHistory()}, nil
}

func (s *Service) showProfiles(context.Context, *call, noInput) (Result, error) {
	profiles, err := profileApprovals()
	return Result{GroupProfiles: profiles}, err
}

func (s *Service) showGroups(context.Context, *call, noInput) (Result, error) {
	book := s.groups.book()
	jobs := slices.Clone(book.Jobs)
	for i, g := range jobs {
		if g.Report != nil && g.Report.Time.IsZero() {
			jobs[i].Report = nil
		}
	}
	return Result{Groups: jobs, Filters: book.Entries()}, nil
}

func (s *Service) listPeers(context.Context, *call, noInput) (Result, error) {
	choices, err := clone.Choices()
	return Result{ClonePeers: choices}, err
}

type groupInput struct {
	Group                  *groups.GroupJob
	Approval, Confirmation string
}

func (s *Service) saveGroup(_ context.Context, _ *call, in groupInput) (Result, error) {
	if in.Group == nil {
		return Result{}, refuse.Invalid
	}
	if g := *in.Group; g.Clone != nil && !g.Plan.Disabled {
		if _, err := clone.Destination(g); err != nil {
			return Result{}, err
		}
		if in.Confirmation != g.Clone.Peer {
			return Result{}, groups.CloneInvalid
		}
	}
	return Result{}, s.groups.update(*in.Group, false)
}

func (s *Service) removeGroup(_ context.Context, _ *call, in groupInput) (Result, error) {
	if in.Group == nil {
		return Result{}, refuse.Invalid
	}
	return Result{}, s.groups.update(*in.Group, true)
}

func (s *Service) previewGroup(ctx context.Context, _ *call, in groupInput) (Result, error) {
	if in.Group == nil {
		return Result{}, refuse.Invalid
	}
	g := *in.Group
	if g.Clone != nil {
		saved, err := groups.FindGroup(s.groups.snapshot(), g.Plan.ID)
		if err != nil || saved.Version != g.Version || saved.Clone == nil || system.ReviewDigest(saved.Clone) != system.ReviewDigest(g.Clone) {
			return Result{}, refuse.GroupChanged
		}
		g = saved
	}
	if err := bindProfile(&g); err != nil {
		return Result{}, err
	}
	if err := g.Filter.Bind(s.groups.book().Filters); err != nil {
		return Result{}, err
	}
	preview, done, err := s.groupMembers(ctx, s.registry(), g)
	if err != nil {
		return Result{}, err
	}
	defer done()
	return Result{GroupPreview: &preview}, nil
}

func (s *Service) runGroup(ctx context.Context, _ *call, in groupInput) (Result, error) {
	if in.Group == nil {
		return Result{}, refuse.Invalid
	}
	g, err := groups.FindGroup(s.groups.snapshot(), in.Group.Plan.ID)
	if err != nil || g.Plan.Disabled || g.Version != in.Group.Version {
		return Result{}, refuse.GroupChanged
	}
	if g.Clone != nil && in.Confirmation != g.Clone.Peer {
		return Result{}, groups.CloneInvalid
	}
	if err = bindProfile(&g); err != nil {
		return Result{}, err
	}
	tenants := s.registry()
	preview, done, err := s.groupMembers(ctx, tenants, g)
	if err != nil {
		return Result{}, err
	}
	defer done()
	if preview.Approval != in.Approval || len(preview.Members) == 0 {
		return Result{}, refuse.GroupChanged
	}
	return s.dispatchGroup(ctx, tenants, g, preview, groupStart{}, time.Now())
}

// groupMembers takes a place for reading until done is called.
func (s *Service) groupMembers(ctx context.Context, tenants map[string]*Tenant, g groups.GroupJob) (preview groups.Preview, done func(), err error) {
	select {
	case s.reads <- struct{}{}:
		done = func() { <-s.reads }
	default:
		return preview, nil, refuse.Busy
	}
	if preview, err = matchAccounts(ctx, tenants, g); err != nil {
		done()
	}
	return preview, done, err
}

// Keep cPanel reads bounded and ordered. Reuse the same account metadata
// and lazy quota reading across every before/after pair in an edit.
func scanFilters(ctx context.Context, tenants map[string]*Tenant, filters []groups.GroupFilter, discover bool) ([]groups.AccountCheck, error) {
	names, err := groupNames(tenants, discover)
	if err != nil {
		return nil, err
	}
	rows := make([]groups.AccountCheck, len(names))
	var wg sync.WaitGroup
	workers := min(4, len(names))
	for start := range workers {
		wg.Go(func() {
			for i := start; i < len(names) && ctx.Err() == nil; i += workers {
				m, usage, e := sampleAccount(ctx, names[i], tenants[names[i]])
				row := groups.AccountCheck{Member: m, Results: make([]groups.MatchState, len(filters))}
				for n, f := range filters {
					if e != nil {
						row.Results[n] = groups.Unknown
						continue
					}
					if usage == nil {
						continue
					}
					match, err := f.Matches(m, usage)
					if err != nil {
						row.Results[n] = groups.Unknown
					} else if match {
						row.Results[n] = groups.Matched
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

func matchAccounts(ctx context.Context, tenants map[string]*Tenant, g groups.GroupJob) (groups.Preview, error) {
	var preview groups.Preview
	rows, err := scanFilters(ctx, tenants, []groups.GroupFilter{g.Filter}, g.Enrol != "")
	if err != nil {
		return preview, err
	}
	var identities []account.Identity
	for _, row := range rows {
		m := row.Member
		switch row.Results[0] {
		case groups.Unknown:
			preview.Unavailable = append(preview.Unavailable, m.Name)
		case groups.Matched:
			if m.New {
				if preview.NewAccounts == nil {
					preview.NewAccounts = make(map[string]account.Identity)
				}
				preview.NewAccounts[m.Name] = m.Identity
			}
			identities = append(identities, m.Identity)
			preview.Members = append(preview.Members, m)
		}
	}
	preview.Approval = system.ReviewDigest([]any{g.Plan.ID, g.Version, g.Filter, g.Enrol, g.Profile, g.Clone, identities, preview.Members, preview.Unavailable})
	return preview, nil
}

func (t *Tenant) queueGroup(g groups.GroupJob, member groups.Member, slot string, now time.Time, run groupRun) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.retired || t.switching || t.repo.Held != nil || t.repo.Directory != "" || g.Plan.Disabled {
		return refuse.Denied
	}
	s := t.state
	j := job.Job{ID: system.Token(), Action: "backup", Created: now, State: "Queued", PlanID: g.Plan.ID, PlanName: g.Plan.Name, GroupVersion: g.Version, GroupRun: run.ID, GroupGate: run.gate}
	if slot != "" {
		if s.GroupSlots[j.PlanID] == slot {
			if run.ID != "" {
				return refuse.Busy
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
		if member.Identity != t.repo.Identity {
			return groups.CloneChanged
		}
		j.CloneBinding = system.ReviewDigest([]any{member.Identity, member.Details})
	}
	configure(&j, s.QueuePolicy, g.Plan)
	if err := enqueue(&s, j, true); err != nil {
		return err
	}
	return t.save(s)
}

// Reserve a scheduled slot before writing any account receipts. A crash
// during admission aborts that invocation instead of repeating a hook.
// Nobody waits for the answer of a scheduled run, so it also starts without its
// pairing. Each account then names the reason, and Run history shows it.
func (s *Service) dispatchGroup(ctx context.Context, tenants map[string]*Tenant, g groups.GroupJob, preview groups.Preview, start groupStart, now time.Time) (Result, error) {
	slot := start.slot
	if g.Clone != nil && slot == "" {
		if _, err := clone.Destination(g); err != nil {
			return Result{}, err
		}
	}
	var enrolled []string
	if len(preview.NewAccounts) > 0 {
		tenants = maps.Clone(tenants)
		for _, m := range preview.Members {
			if !m.New {
				continue
			}
			if ctx.Err() != nil {
				return Result{}, ctx.Err()
			}
			t, err := s.enrolMember(ctx, g, preview.NewAccounts[m.Name], start.parent)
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
	idx := slices.IndexFunc(gs.jobs, func(item groups.GroupJob) bool { return item.Plan.ID == g.Plan.ID && item.Version == g.Version })
	if idx < 0 || gs.jobs[idx].Plan.Disabled || start.parent != nil && !start.parent.currentParent(gs.jobs) {
		return Result{}, refuse.GroupChanged
	}
	// The vault takes the same lock while linking its configuration files.
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return Result{}, err
	}
	defer lock.Close()
	before, calendar := gs.jobs, slot != "" && start.parent == nil
	if calendar {
		if system.ReviewDigest(gs.jobs[idx].Plan.Times) == slot {
			return Result{}, refuse.Busy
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
		if calendar {
			// Nothing started and nobody would see that. The run is still owed.
			err = errors.Join(err, gs.publish(before))
		}
		return Result{}, err
	}
	report := groups.GroupReport{RunID: run.ID, Members: monitorMembers(g, tenants, preview, now), Time: now, Enrolled: enrolled, Matched: len(preview.Members), Unavailable: preview.Unavailable}
	var batch []BatchResult
	defer s.signal()
	defer func() {
		if run.Phase == "Admitting" {
			s.abandonRun(run, report.Queued)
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
			if errors.Is(err, refuse.Busy) {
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

func (s *Service) groupLoop(ctx context.Context, seen time.Time) {
	timer := time.NewTimer(time.Minute)
	defer timer.Stop()
	owed := map[string]time.Time{} // Since when, for jobs that could not start.
	for {
		started, before := time.Now(), owed
		owed = map[string]time.Time{}
		s.groups.settled.Store(false)
		for _, g := range s.groups.snapshot() {
			if ctx.Err() != nil {
				return
			}
			since := seen
			if at, ok := before[g.Version]; ok {
				since = at
			}
			if err := s.runDueGroup(ctx, g, since, time.Now()); err != nil && ctx.Err() == nil {
				owed[g.Version] = since
				log.Printf("group schedule %s: %v", g.Plan.ID, err)
			}
		}
		seen = started
		s.groups.settled.Store(len(owed) == 0)
		timer.Reset(time.Until(s.followJobs(ctx, time.Now())))
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-s.groups.wake:
		}
	}
}

func (s *Service) runDueGroup(ctx context.Context, g groups.GroupJob, seen, now time.Time) error {
	state := job.State{Seen: seen, Plans: []plan.BackupPlan{g.Plan}}
	if _, due := state.Due(now); !due {
		return nil
	}
	g.Plan = state.Plans[0]
	tenants := s.registry()
	preview, err := matchAccounts(ctx, tenants, g)
	if err == nil {
		_, err = s.dispatchGroup(ctx, tenants, g, preview, groupStart{slot: system.ReviewDigest(g.Plan.Times)}, now)
	}
	return err
}

func (t *Tenant) liveGroup(ctx context.Context, j job.Job) (plan.BackupPlan, error) {
	if t.groups == nil {
		return plan.BackupPlan{}, refuse.GroupChanged
	}
	g, err := groups.FindGroup(t.groups.snapshot(), j.PlanID)
	if err != nil || g.Version != j.GroupVersion || g.Plan.Disabled {
		return plan.BackupPlan{}, refuse.GroupChanged
	}
	_, match, err := t.matchGroup(ctx, g.Filter)
	if err != nil {
		return plan.BackupPlan{}, err
	}
	// A quota query can overlap an edit or a pause.
	latest, err := groups.FindGroup(t.groups.snapshot(), j.PlanID)
	if !match || err != nil || latest.Plan.Disabled || latest.Version != g.Version {
		return plan.BackupPlan{}, refuse.GroupChanged
	}
	return g.Plan, nil
}
