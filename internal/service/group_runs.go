package service

import (
	"context"
	"errors"
	"log"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"thebackup/internal/groups"
	"thebackup/internal/hooks"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

const (
	runHistory = 100
	runPath    = system.DataDir + "/shared-runs"
)

func finished(c groups.RunCounts) int {
	return c.Completed + c.Review + c.Partial + c.Failed + c.Cancelled + c.Interrupted
}
func runCountsOutcome(c groups.RunCounts) string {
	good := c.Completed + c.Review
	switch {
	case c.Partial > 0 || good > 0 && (good != c.Matched || c.Unavailable > 0):
		return "Partial"
	case c.Interrupted > 0:
		return "Interrupted"
	case c.Failed > 0 || c.Unavailable > 0 || c.Matched > c.Queued:
		return "Failed"
	case c.Cancelled > 0:
		return "Cancelled"
	case c.Review > 0:
		return "Review"
	case good > 0:
		return "Completed"
	default:
		return "Skipped"
	}
}

type groupRun struct {
	ParentRun                  string         `json:",omitempty"`
	Next                       []scheduledJob `json:",omitempty"`
	ID, PlanID, Version, Event string
	Definition                 groups.RunDefinition
	Scheduled                  bool
	Phase, Status              string
	Created                    time.Time
	Started, Finished          time.Time `json:",omitzero"`
	Counts                     groups.RunCounts
	Bytes, Files               int64
	Hooks                      []job.HookReport `json:",omitempty"`
	Blocked                    bool             `json:",omitempty"`
	gate                       *atomic.Uint32
}

// A durable Running marker without its worker means the program may have
// finished before its result could be recorded. Never repeat the invocation.
func (r *groupRun) interruptHooks() bool {
	if !slices.ContainsFunc(r.Hooks, func(h job.HookReport) bool { return h.Status == "Running" }) {
		return false
	}
	r.Hooks = slices.Clone(r.Hooks)
	for i, h := range r.Hooks {
		if h.Status == "Running" {
			r.Hooks[i].Status = "Interrupted"
		}
	}
	if r.Phase == "Before" {
		r.Phase, r.Status, r.Blocked = "Blocked", "Interrupted", true
	}
	return true
}
func (r groupRun) pending(phase string) bool {
	return slices.ContainsFunc(r.Hooks, func(h job.HookReport) bool { return h.When == phase && h.Status == "Waiting" })
}
func (r groupRun) failed(phase string) bool {
	return slices.ContainsFunc(r.Hooks, func(h job.HookReport) bool {
		return h.When == phase && h.Status != "Waiting" && h.Status != "Completed"
	})
}
func (r *groupRun) skip(phase string) {
	r.Hooks = slices.Clone(r.Hooks)
	for i, h := range r.Hooks {
		if h.When == phase && h.Status == "Waiting" {
			r.Hooks[i].Status = "Skipped"
		}
	}
}
func (r groupRun) matches(g groups.GroupJob) bool {
	return !g.Plan.Disabled && r.PlanID == g.Plan.ID && r.Version == g.Version && r.Event == hookEvent(g)
}
func hookEvent(g groups.GroupJob) string {
	if g.Clone != nil {
		return "cloneJob"
	}
	return "backupJob"
}
func definition(g groups.GroupJob) groups.RunDefinition {
	d := groups.RunDefinition{Name: g.Plan.Name, Parts: g.Plan.Scope.Parts, Format: string(g.Plan.Scope.Format)}
	if d.Format == "" {
		d.Format = "incremental"
	}
	if g.Clone != nil {
		d.Format = "clone"
		d.Parts = []string{"settings"}
		for _, part := range []string{"home", "mysql", "postgres", "mailconfig", "mail", "ftp", "dns", "ssl", "cron"} {
			if !g.Clone.SkipArgs(part) {
				d.Parts = append(d.Parts, part)
			}
		}
		d.Destinations = []string{g.Clone.Peer}
	}
	return d
}

func (s *Service) newRun(g groups.GroupJob, preview groups.Preview, tenants map[string]*Tenant, scheduled bool, now time.Time) groupRun {
	r := groupRun{ID: system.Token(), PlanID: g.Plan.ID, Version: g.Version, Event: hookEvent(g), Definition: definition(g), Created: now.UTC(), Scheduled: scheduled, Phase: "Admitting", Status: "Queued", gate: &atomic.Uint32{}}
	r.Counts = groups.RunCounts{Matched: len(preview.Members), Unavailable: len(preview.Unavailable)}
	if g.Clone == nil {
		// Report only backend types. Paths and credentials never enter a hook.
		seen := map[string]bool{}
		for _, m := range preview.Members {
			if t := tenants[m.Name]; t != nil {
				repo := t.storageRepo()
				seen[storage.Backend(repo.Repo)] = true
				for _, copy := range repo.Copies {
					seen[storage.Backend(copy.Repo)] = true
				}
			}
		}
		for name := range seen {
			r.Definition.Destinations = append(r.Definition.Destinations, name)
		}
		slices.Sort(r.Definition.Destinations)
	}
	j := job.Job{Action: r.Event, PlanID: r.PlanID, Attempt: 1}
	s.hooks.snapshot().SelectHooks(storage.Repository{}, &j)
	r.Hooks = j.Hooks
	return r
}

// No customer identities, credentials, command text or output belong in
// this host-local ledger. It is intentionally outside the recovery vault.
type runStore struct {
	mu    sync.Mutex
	items []groupRun
	file  string
}

func (b *runStore) snapshot() []groupRun {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.items
}
func (b *runStore) save(r groupRun) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	items := slices.Clone(b.items)
	i := slices.IndexFunc(items, func(item groupRun) bool { return item.ID == r.ID })
	if i < 0 {
		if r.Phase != "Admitting" {
			return refuse.Missing
		}
		if r.ParentRun != "" {
			if err := markLinkedRun(items, r.ParentRun, r.PlanID, r.Version, "Started", r.ID); err != nil {
				return err
			}
		}
		items = slices.Insert(items, 0, r)
	} else {
		items[i] = r
	}
	if err := b.publish(items); err != nil {
		return err
	}
	switch r.Phase {
	case "Accounts":
		r.gate.Store(job.GateOpen)
	case "After", "Done":
		r.gate.Store(job.GateSettled)
	}
	return nil
}

// keep holds a run in memory only. After a restart the saved record leads to
// the same end.
func (b *runStore) keep(r groupRun) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if i := slices.IndexFunc(b.items, func(item groupRun) bool { return item.ID == r.ID }); i >= 0 {
		b.items = slices.Clone(b.items)
		b.items[i] = r
	}
}

func (b *runStore) publish(items []groupRun) error {
	if len(items) > runHistory {
		n := 0
		items = slices.DeleteFunc(items, func(item groupRun) bool {
			if item.Phase != "Done" || item.hasSchedule() {
				return false
			}
			n++
			return n > runHistory
		})
	}
	if err := system.WriteJSON(b.file, items); err != nil {
		return err
	}
	b.items = items
	return nil
}

func (r groupRun) valid() bool {
	if !system.Digest.MatchString(r.ID) || !system.Digest.MatchString(r.PlanID) || !system.Digest.MatchString(r.Version) || !hooks.WholeEvent(r.Event) || r.Created.IsZero() || r.Definition.Name == "" || len(r.Hooks) > hooks.MaxHooks {
		return false
	}
	c := r.Counts
	for _, n := range []int{c.Matched, c.Queued, c.Unavailable, c.Completed, c.Partial, c.Failed, c.Cancelled, c.Interrupted, c.Review, c.Attempts} {
		if n < 0 {
			return false
		}
	}
	if c.Queued > c.Matched || finished(c) > c.Queued {
		return false
	}
	if r.Bytes < 0 || r.Files < 0 {
		return false
	}
	switch r.Phase {
	case "Admitting", "Waiting":
		if r.Status != "Queued" || r.Blocked || !r.Started.IsZero() {
			return false
		}
	case "Before", "Accounts":
		if r.Status != "Running" || r.Blocked || r.Started.IsZero() {
			return false
		}
	case "Blocked":
		if !r.Blocked || !slices.Contains([]string{"Interrupted", "Failed", "Cancelled", "Changed"}, r.Status) {
			return false
		}
	case "After", "Done":
		if finished(c) != c.Queued || r.Finished.IsZero() || !slices.Contains([]string{"Completed", "Review", "Partial", "Interrupted", "Failed", "Cancelled", "Changed", "Skipped"}, r.Status) {
			return false
		}
	default:
		return false
	}
	for _, h := range r.Hooks {
		if h.Status == "Running" && (h.When == "before" && r.Phase != "Before" || h.When == "after" && r.Phase != "After") || r.Phase == "Done" && h.Status == "Waiting" {
			return false
		}
		if h.Attempt != 1 || !system.Digest.MatchString(h.Version) || h.When != "before" && h.When != "after" || !slices.Contains([]string{"Waiting", "Running", "Completed", "Interrupted", "Failed", "Skipped", "Changed", "Unavailable", "Cancelled", "Timed out", "Account changed"}, h.Status) {
			return false
		}
	}
	return r.validSchedule() && (r.Phase != "Accounts" || !r.failed("before") && !r.pending("before"))
}

// Run before opening the panel socket. A script that was running when the
// daemon disappeared has an unknown outcome and must never be replayed.
func (s *Service) loadRuns(file string) error {
	b := &s.runs
	b.file = file
	var rows []groupRun
	err := system.ReadPrivateJSON(file, &rows)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return s.attachRuns(rows)
}

func (s *Service) attachRuns(rows []groupRun) error {
	byID := map[string]*groupRun{}
	changed := false
	for i := range rows {
		r := &rows[i]
		if !r.valid() || byID[r.ID] != nil {
			return refuse.Invalid
		}
		byID[r.ID] = r
		r.gate = &atomic.Uint32{}
		if r.interruptHooks() {
			changed = true
		}
		switch r.Phase {
		case "Admitting":
			r.Phase = "Blocked"
			r.Status = "Interrupted"
			r.Blocked = true
			changed = true
		case "Before":
			if r.failed("before") {
				r.Phase = "Blocked"
				r.Blocked = true
				r.Status = "Interrupted"
				changed = true
			}
		case "Accounts":
			r.gate.Store(job.GateOpen)
		case "After", "Done":
			r.gate.Store(job.GateSettled)
		}
	}
	for _, t := range s.registry() {
		stale := false
		for i := range t.state.Jobs {
			j := &t.state.Jobs[i]
			if j.GroupRun == "" {
				continue
			}
			r := byID[j.GroupRun]
			if r != nil && j.PlanID == r.PlanID && j.GroupVersion == r.Version && j.UID == 0 && j.UsesBackupWorker() && (j.Action == "clone") == (r.Event == "cloneJob") {
				j.GroupGate = r.gate
				if r.gate.Load() != job.GateSettled {
					continue
				}
			}
			// The run is over or unknown. That happens to an account whose files
			// could not be read for a while. Never start it late.
			if j.Active() {
				j.GroupGate = nil
				j.State, j.Finished, j.Paused, j.RetryAt = "Cancelled", time.Now(), false, time.Time{}
				stale = true
			}
		}
		if stale {
			if err := t.save(t.state); err != nil {
				log.Printf("cannot record the end of a shared job for %s: %v", t.repo.Name, err)
			}
		}
	}
	if changed {
		if err := system.WriteJSON(s.runs.file, rows); err != nil {
			return err
		}
	}
	s.runs.items = rows
	return nil
}
func released(j job.Job) bool {
	return j.GroupRun == "" || j.GroupGate != nil && j.GroupGate.Load() == job.GateOpen
}

type runProgress struct {
	seen         int
	eligible     bool
	totals       groups.RunCounts
	bytes, files int64
}

func collectRuns(tenants map[string]*Tenant, rows []groupRun) map[string]*runProgress {
	active := map[string]*runProgress{}
	for _, r := range rows {
		if r.Phase != "Admitting" && r.Phase != "Done" && r.Phase != "After" {
			active[r.ID] = &runProgress{totals: groups.RunCounts{Matched: r.Counts.Matched, Queued: r.Counts.Queued, Unavailable: r.Counts.Unavailable}}
		}
	}
	if len(active) == 0 {
		return active
	}
	for _, t := range tenants {
		jobs := t.view().Jobs
		for i := range jobs {
			j := &jobs[i]
			if j.GroupRun == "" {
				continue
			}
			p := active[j.GroupRun]
			if p == nil {
				continue
			}
			p.seen++
			p.totals.Attempts += j.Attempt
			if j.Active() || hooks.AfterPending(*j) {
				if !j.Paused {
					p.eligible = true
				}
				continue
			}
			switch j.State {
			case "Completed":
				p.totals.Completed++
			case "Review":
				p.totals.Review++
			case "Partial":
				p.totals.Partial++
			case "Cancelled":
				p.totals.Cancelled++
			case "Failed", "Conflict":
				p.totals.Failed++
			default:
				p.totals.Interrupted++
			}
			p.bytes += j.GroupBytes
			p.files += j.GroupFiles
		}
	}
	return active
}

func (s *Service) runHistory() []groupRun {
	rows := slices.Clone(s.runs.snapshot())
	totals := collectRuns(s.registry(), rows)
	for i := range rows {
		if p := totals[rows[i].ID]; p != nil {
			rows[i].Counts = p.totals
			rows[i].Bytes = p.bytes
			rows[i].Files = p.files
		}
	}
	return rows
}

// stopMembers cancels some of the waiting accounts of a run and tells how many.
// The queue and its page wait meanwhile, so the rest follows in the next pass.
func (s *Service) stopMembers(id string) int {
	const most = 50
	stopped := 0
	for name, t := range s.registry() {
		for _, j := range t.view().Jobs {
			if j.GroupRun != id || !j.Pending() {
				continue
			}
			t.mu.Lock()
			err := t.changeJob(t.state, Request{ID: j.ID, Action: "cancel"}, 0, time.Now())
			t.mu.Unlock()
			if err != nil {
				if err != refuse.Missing {
					log.Printf("shared run %s: cannot cancel the job of %s: %v", id, name, err)
				}
				continue
			}
			if stopped++; stopped == most {
				return stopped
			}
		}
	}
	return stopped
}

func (s *Service) currentRun(r groupRun) bool {
	return r.currentParent(s.groups.snapshot())
}

func (s *Service) saveRun(r groupRun) bool {
	if r.Phase == "Done" {
		r.finishLinks(time.Now())
	}
	if err := s.runs.save(r); err != nil {
		log.Printf("shared run %s: could not record phase %s: %v", r.ID, r.Phase, err)
		return false
	}
	if r.Phase == "Done" && r.hasSchedule() {
		select {
		case s.groups.wake <- struct{}{}:
		default:
		}
	}
	s.signal()
	return true
}

// Called by the queue coordinator, never by an account worker. A single
// slot runs whole-job programs. Unrelated accounts can use other slots.
func (s *Service) advanceRuns(ctx context.Context, now time.Time, busyID string, free, paused bool) (string, func()) {
	rows := s.runs.snapshot()
	progress := collectRuns(s.registry(), rows)
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		if r.ID == busyID || r.Phase == "Admitting" || r.Phase == "Done" {
			continue
		}
		if r.interruptHooks() {
			s.saveRun(r)
			continue
		}
		if r.Phase != "After" {
			p := progress[r.ID]
			if r.Phase == "Blocked" && r.Status == "Interrupted" && r.Counts.Queued == 0 {
				p.totals.Queued = p.seen
			}
			if lost := p.totals.Queued - p.seen; lost > 0 && lost <= len(s.damaged) {
				// Nobody can read what became of it. The others must not wait.
				p.totals.Interrupted += lost
				p.seen = p.totals.Queued
			}
			if p.seen != p.totals.Queued {
				// Do not infer completion from an absent receipt.
				log.Printf("shared run %s: missing account receipt", r.ID)
				continue
			}
			r.Counts, r.Bytes, r.Files = p.totals, p.bytes, p.files
			ended := finished(r.Counts) == r.Counts.Queued
			if r.Phase == "Blocked" && !ended {
				if s.stopMembers(r.ID) > 0 {
					s.signal()
				}
				continue
			}
			if r.Phase == "Waiting" || r.Phase == "Before" {
				if r.failed("before") || !ended && !s.currentRun(r) {
					r.Phase, r.Status, r.Blocked = "Blocked", "Cancelled", true
					if r.failed("before") {
						r.Status = "Failed"
					}
					s.saveRun(r)
					continue
				} else if ended {
					r.skip("before")
				} else if !paused && p.eligible {
					if r.pending("before") {
						if busyID != "" || !free {
							continue
						}
						r.Phase, r.Status = "Before", "Running"
						if r.Started.IsZero() {
							r.Started = now.UTC()
						}
						if s.saveRun(r) {
							return r.ID, func() { s.runWholeHooks(ctx, r, "before") }
						}
						continue
					}
					if !s.sameBeforeHooks(r) {
						r.Phase, r.Status, r.Blocked = "Blocked", "Changed", true
						s.saveRun(r)
						continue
					}
					r.Phase, r.Status = "Accounts", "Running"
					if r.Started.IsZero() {
						r.Started = now.UTC()
					}
					s.saveRun(r)
					continue
				} else {
					continue
				}
			}
			if !ended {
				continue
			}
			if !r.Blocked {
				r.Status = runCountsOutcome(r.Counts)
			}
			if r.Started.IsZero() {
				r.skip("after")
			}
			r.skip("before")
			r.Finished = now.UTC()
			r.Phase = "After"
			if !r.pending("after") {
				r.Phase = "Done"
			}
			s.saveRun(r)
			continue
		}
		if !r.pending("after") {
			r.Phase = "Done"
			s.saveRun(r)
			continue
		}
		if busyID != "" || !free {
			continue
		}
		return r.ID, func() { s.runWholeHooks(ctx, r, "after") }
	}
	return "", nil
}

// A precondition registered while the run waited cannot be silently bypassed.
// Neither substitute a new program nor launch the accounts under stale rules.
func (s *Service) sameBeforeHooks(r groupRun) bool {
	j := job.Job{Action: r.Event, PlanID: r.PlanID, Attempt: 1}
	s.hooks.snapshot().SelectHooks(storage.Repository{}, &j)
	before := func(rows []job.HookReport) []string {
		var versions []string
		for _, h := range rows {
			if h.When == "before" {
				versions = append(versions, h.Version)
			}
		}
		return versions
	}
	return slices.Equal(before(j.Hooks), before(r.Hooks))
}

func (s *Service) runWholeHooks(ctx context.Context, r groupRun, phase string) {
	j := job.Job{ID: r.ID, PlanID: r.PlanID, Action: r.Event, Attempt: 1, State: r.Status, Started: r.Started, Finished: r.Finished, Hooks: r.Hooks}
	load := func() (hooks.Book, error) { return s.hooks.snapshot(), nil }
	record := func(j job.Job) error { r.Hooks = j.Hooks; return s.runs.save(r) }
	run := func(h hooks.Definition, job job.Job) string {
		if !hooks.WholeEvent(h.Event) || h.When != phase || !h.Matches(storage.Repository{}, job) || phase == "before" && (!s.currentRun(r) || !s.sameBeforeHooks(r)) {
			return "Changed"
		}
		p := h.Payload("", job, nil)
		p.Blocked, p.Counts, p.Scheduled = r.Blocked, &r.Counts, &r.Scheduled
		if slices.Contains(h.Fields, "definition") {
			p.Definition = &r.Definition
		}
		if phase == "after" && slices.Contains(h.Fields, "size") {
			p.Bytes = &r.Bytes
			if r.Event == "backupJob" {
				p.Files = &r.Files
			}
		}
		return h.Program(ctx, p, func(uid uint32) bool {
			for _, t := range s.registry() {
				if t.repo.UID == uid {
					return false
				}
			}
			return true
		})
	}
	if err := hooks.ExecuteHooks(ctx, &j, phase, load, record, run); err != nil {
		log.Printf("shared run %s: %s hook failed, check Run history in WHM: %v", r.ID, phase, err)
		if !errors.Is(err, hooks.Blocked) {
			// The disk is probably full. The queue asks again as soon as this returns.
			system.PauseFor(ctx, 10*time.Second)
		}
	}
}

// abandonRun ends a run whose accounts could not all be queued. A full disk
// may refuse the note. The accounts that already wait must stop all the same.
func (s *Service) abandonRun(r groupRun, queued int) {
	r.Phase, r.Status, r.Blocked = "Blocked", "Interrupted", true
	r.Counts.Queued = queued
	if !s.saveRun(r) {
		s.runs.keep(r)
		s.signal()
	}
}
