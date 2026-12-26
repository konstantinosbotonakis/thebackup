package service

import (
	"context"
	"errors"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/history"
	"thebackup/internal/hooks"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/recovery"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

type accountPoint struct {
	ID, Approval string
	Time         time.Time
	Bytes        int64
	Format       plan.ArchiveFormat
}
type accountCatalog struct {
	Points  []accountPoint
	Skipped int
}

func recoveryJournal(r storage.Repository) string {
	return filepath.Join(r.Work, "account-recovery-"+r.Held.Snapshot)
}

func openHeld(r storage.Repository) (*Tenant, error) {
	t := &Tenant{repo: r, browsing: make(chan struct{}, 1)}
	path := recoveryJournal(r)
	if err := system.Private(path, false); errors.Is(err, os.ErrNotExist) {
		return t, nil
	} else if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if system.ReadJSON(f, &t.state.Jobs) != nil || len(t.state.Jobs) > 100 {
		return nil, refuse.Invalid
	}
	changed := false
	for i, j := range t.state.Jobs {
		if j.UID != 0 || j.Action != "restoreMissing" || !system.Digest.MatchString(j.ID) || !system.Digest.MatchString(j.Point) || j.RetryLimit != 0 {
			return nil, refuse.Invalid
		}
		if !j.Active() && !hooks.AfterPending(j) {
			continue
		}
		// A stopped daemon must never replay creation or an after-hook.
		if j.Active() {
			j.State = "Interrupted"
			j.Finished = time.Now()
			j.Problem = "Service stopped before account creation. Review the source again."
			if j.Stage == "applyAccount" {
				j.Unconfirmed = true
				j.Problem = refuse.AccountUnconfirmed.Error()
			} else if err = r.ReleaseStaging(j.ID); err != nil {
				return nil, err
			}
		}
		for k := range j.Hooks {
			if j.Hooks[k].Status == "Running" || j.Hooks[k].Status == "Waiting" {
				j.Hooks[k].Status = "Interrupted"
			}
		}
		t.state.Jobs[i] = j
		changed = true
	}
	if changed {
		if err := t.save(t.state); err != nil {
			log.Printf("cannot record the interrupted jobs in %s: %v", r.Work, err)
		}
	}
	return t, nil
}

func (s *Service) holdMissing(t *Tenant, q holdRequest) error {
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.retired || t.managing || t.orphanID != "" || t.cancel != nil || active(t.state) || slices.ContainsFunc(t.state.Jobs, func(j job.Job) bool { return hooks.AfterPending(j) || j.PinnedRun() || j.CleanupUser != "" }) {
		return refuse.Busy
	}
	r := t.storageRepo()
	if q.Confirmation != r.Name || q.Approval != system.ReviewDigest(r.Account) || r.Held != nil || s.registry()[r.Name] != t {
		return refuse.AccountChanged
	}
	a, err := account.LoadAccount(r.Name)
	if err != nil || system.ReviewDigest(a) != q.Approval {
		return refuse.AccountChanged
	}
	if err = a.Vacant(); err != nil {
		return err
	}
	h, err := history.HoldFor(r, t.state)
	if err != nil {
		return err
	}
	// A reseller grant belongs to the previous account generation.
	a.Reseller = nil
	a.ResellerRules = nil
	a.ResellerVersion = ""
	a.Held = &h
	r.Account = a
	held, err := s.managedTenant(r)
	if err != nil {
		return err
	}
	if err = a.Vacant(); err != nil {
		return err
	}
	if err = system.WriteJSON(filepath.Join(system.ConfigDir, a.Name+".json"), a); err != nil {
		return err
	}
	t.retired = true
	s.registryMu.Lock()
	next := maps.Clone(s.tenants)
	next[a.Name] = held
	s.tenants = next
	s.registryMu.Unlock()
	s.signal()
	return nil
}

// fullPackage tells whether cPanel can create the account from a backup. It would
// use the name inside, so a backup from before a rename does not count.
func fullPackage(r storage.Repository, p storage.Point) bool {
	return r.NameAt(p.Time) == r.Name && p.Account && !p.Partial && system.Digest.MatchString(p.ID) && system.Digest.MatchString(p.Tree) && p.Bytes > 0 && (p.Archive == nil || system.Digest.MatchString(p.Archive.Snapshot))
}

func accountSource(r storage.Repository, label string) (storage.Repository, error) {
	var err error
	if label != "" {
		r, err = r.NamedCopy(label)
		if err != nil {
			return storage.Repository{}, err
		}
	}
	if r.Held == nil || r.Directory != "" || r.ExpectedID() == "" || system.Private(r.Key, false) != nil {
		return storage.Repository{}, refuse.StorageUnknown
	}
	return r, nil
}

func sourceApproval(r storage.Repository, pt storage.Point, previous string) string {
	return system.ReviewDigest([]any{"restoreMissing", r.Identity, r.ID, r.Held.Snapshot, r.Repo, r.ExpectedID(), pt, previous})
}

// recoveryRead is what a creation needs to know about an account on hold.
type recoveryRead struct {
	source   storage.Repository
	jobs     []job.Job
	previous string // The last attempt, if there was one.
	points   []storage.Point
}

func (s *Service) readRecovery(ctx context.Context, t *Tenant, label string) (recoveryRead, error) {
	var read recoveryRead
	r, err := accountSource(t.repo, label)
	if err != nil {
		return read, err
	}
	if err = r.Vacant(); err != nil {
		return read, err
	}
	state := t.view()
	if active(state) || slices.ContainsFunc(state.Jobs, hooks.AfterPending) {
		return read, refuse.Busy
	}
	read.source, read.jobs = r, state.Jobs
	if len(state.Jobs) > 0 {
		read.previous = state.Jobs[0].ID
	}
	select {
	case s.reads <- struct{}{}:
		defer func() { <-s.reads }()
	default:
		return read, refuse.Busy
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	read.points, err = r.Snapshots(ctx)
	return read, err
}

func (s *Service) recoveryPoints(ctx context.Context, t *Tenant, label string) (*accountCatalog, error) {
	read, err := s.readRecovery(ctx, t, label)
	if err != nil {
		return nil, err
	}
	catalog := &accountCatalog{}
	for _, pt := range read.points {
		if !fullPackage(read.source, pt) {
			catalog.Skipped++
			continue
		}
		var format plan.ArchiveFormat
		if pt.Archive != nil {
			format = pt.Archive.Format
		}
		catalog.Points = append(catalog.Points, accountPoint{pt.ID, sourceApproval(read.source, pt, read.previous), pt.Time, pt.Bytes, format})
	}
	return catalog, nil
}

// createMissing queues the creation of a missing account from its backup.
// With comingBack the account becomes active without another review.
func (s *Service) createMissing(ctx context.Context, c *call, q accountCreation, comingBack bool) error {
	t := c.tenant
	read, err := s.readRecovery(ctx, t, q.Target)
	if err != nil {
		return err
	}
	r, previous := read.source, read.previous
	pt, ok := storage.FindPoint(read.points, q.ID)
	if !ok || !fullPackage(r, pt) || q.Overwrite || q.Confirmation != r.Name || q.Approval != sourceApproval(r, pt, previous) {
		return refuse.AccountChanged
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.managing || t.retired || t.cancel != nil || s.registry()[r.Name] != t || len(read.jobs) != len(t.state.Jobs) || previous != "" && t.state.Jobs[0].ID != previous {
		return refuse.AccountChanged
	}
	unconfirmed := len(read.jobs) > 0 && read.jobs[0].Unconfirmed
	if unconfirmed && q.Reviewed != previous {
		return refuse.AccountChanged
	}
	if err = r.Vacant(); err != nil {
		return err
	}
	now := time.Now()
	j := job.Job{ID: system.Token(), Action: "restoreMissing", Point: q.ID, Target: q.Target, State: "Queued", Created: now, Return: comingBack}
	configure(&j, r.Held.Policy.QueuePolicy, plan.BackupPlan{})
	if err = t.acceptConditions(c, &j, q, now); err != nil {
		return err
	}
	if unconfirmed {
		if err = r.ReleaseStaging(previous); err != nil {
			return err
		}
	}
	state := job.State{Jobs: read.jobs}
	if err = enqueue(&state, j, false); err != nil {
		return err
	}
	if err = t.save(state); err == nil {
		s.signal()
	}
	return err
}

func (s *Service) resumeHeld(ctx context.Context, t *Tenant, q activation) error {
	t.mu.Lock()
	if t.managing || t.retired || active(t.state) || slices.ContainsFunc(t.state.Jobs, hooks.AfterPending) {
		t.mu.Unlock()
		return refuse.Busy
	}
	if len(t.state.Jobs) > 0 && q.Reviewed != t.state.Jobs[0].ID {
		t.mu.Unlock()
		return refuse.AccountChanged
	}
	t.managing = true
	t.mu.Unlock()
	defer func() { t.mu.Lock(); t.managing = false; t.mu.Unlock() }()
	flag := "--confirm-resume"
	if q.Rebind {
		flag = "--confirm-rebind"
	}
	if err := recovery.ActivateAccount(ctx, t.repo.Name, flag, q.Approval); err != nil {
		return err
	}
	t.mu.Lock()
	t.retired = true
	t.mu.Unlock()
	if q.Reviewed != "" {
		if err := t.repo.ReleaseStaging(q.Reviewed); err != nil {
			log.Print("inspect the private account recovery staging directory after activation")
		}
	}
	if err := s.reloadTenant(t.repo.Name); err != nil {
		return err
	}
	s.signal()
	return nil
}
