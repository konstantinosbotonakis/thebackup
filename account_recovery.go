package main

import (
	"context"
	"errors"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// A hold is the only state in which WHM can create a missing account.
// Its queue is independent of the old account's activity and undo records.
var accountChanged = errors.New("The account or recovery point changed. Refresh the recovery review.")
var accountPresent = errors.New("An account, home directory or suspension record still exists, or its absence could not be verified.")
var accountPackageInvalid = errors.New("The package needs a home directory and matching cPanel account configuration.")
var accountUnconfirmed = errors.New("Check the cPanel transfer report and account status before taking further action. The creation request may still be running.")

type accountPoint struct {
	ID, Approval string
	Time         time.Time
	Bytes        int64
	Format       archiveFormat
}
type accountCatalog struct {
	Points  []accountPoint
	Skipped int
}

func (a Account) missingAccount() bool {
	if a.Directory != "" || a.UID == 0 {
		return false
	}
	// Check the cheap path first when generating the server-wide list.
	if _, err := os.Lstat("/var/cpanel/users/" + a.Name); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	if dir, err := os.Stat("/var/cpanel/users"); err != nil || !dir.IsDir() {
		return false
	}
	return requireAbsent(a.Name) == nil
}
func (a Account) vacant() error {
	if !a.missingAccount() {
		return accountPresent
	}
	for _, p := range []string{a.Home, "/home/" + a.Name, "/var/cpanel/suspended/" + a.Name} {
		if !filepath.IsAbs(p) {
			return accountPresent
		}
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			return accountPresent
		}
	}
	return nil
}

func (r Repository) recoveryJournal() string {
	return filepath.Join(r.Work, "account-recovery-"+r.Held.Snapshot)
}

func openHeld(r Repository) (*Tenant, error) {
	t := &Tenant{repo: r}
	path := r.recoveryJournal()
	if err := private(path, false); errors.Is(err, os.ErrNotExist) {
		return t, nil
	} else if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if readJSON(f, &t.state.Jobs) != nil || len(t.state.Jobs) > 100 {
		return nil, invalid
	}
	changed := false
	for i, j := range t.state.Jobs {
		if j.UID != 0 || j.Action != "restoreMissing" || !digest.MatchString(j.ID) || !digest.MatchString(j.Point) || j.RetryLimit != 0 {
			return nil, invalid
		}
		if !j.active() && !j.afterPending() {
			continue
		}
		// A stopped daemon must never replay creation or an after-hook.
		if j.active() {
			j.State = "Interrupted"
			j.Finished = time.Now()
			j.Problem = "Service stopped before account creation. Review the source again."
			if j.Stage == "applyAccount" {
				j.Unconfirmed = true
				j.Problem = accountUnconfirmed.Error()
			} else if err = r.releaseStaging(j.ID); err != nil {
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
		err = t.save(t.state)
	}
	return t, err
}

func (s *Service) holdMissing(t *Tenant, q Request) error {
	lock, err := acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.retired || t.managing || t.cancel != nil || t.state.active() || slices.ContainsFunc(t.state.Jobs, func(j Job) bool { return j.afterPending() || j.CleanupUser != "" }) {
		return busy
	}
	r := t.storageRepo()
	if q.Confirmation != r.Name || q.Approval != reviewDigest(r.Account) || r.Held != nil || s.registry()[q.Account] != t {
		return accountChanged
	}
	a, err := loadAccount(r.Name)
	if err != nil || reviewDigest(a) != q.Approval {
		return accountChanged
	}
	if err = a.vacant(); err != nil {
		return err
	}
	h := &recoveryHold{Snapshot: token(), Policy: portable(t.state)}
	if err = h.Policy.validate(a); err != nil {
		return err
	}
	path := filepath.Join(r.Work, "state.json")
	if err = private(path, false); err == nil {
		h.LocalState, err = fileDigest(path)
		if err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// A reseller grant belongs to the previous account generation.
	a.Reseller = nil
	a.ResellerRules = nil
	a.ResellerVersion = ""
	a.Held = h
	r.Account = a
	held, err := s.managedTenant(r)
	if err != nil {
		return err
	}
	if err = a.vacant(); err != nil {
		return err
	}
	if err = writeJSON(filepath.Join(configDir, a.Name+".json"), a); err != nil {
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

// Keep the original root-only history on this host. A fresh account must
// never inherit its predecessor's downloads, queue entries or undo rights.
func preserveAccountState(path, snapshot, expected string) error {
	if !digest.MatchString(snapshot) || !digest.MatchString(expected) {
		return occupied
	}
	sum, err := fileDigest(path)
	if err != nil || sum != expected {
		return occupied
	}
	before := filepath.Join(filepath.Dir(path), "before-"+snapshot)
	if err = os.Link(path, before); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		old, e := os.Lstat(before)
		current, c := os.Lstat(path)
		if e != nil || c != nil || !os.SameFile(old, current) {
			return occupied
		}
	}
	return syncDir(filepath.Dir(path))
}

func fullPackage(p Point) bool {
	return p.Account && !p.Partial && digest.MatchString(p.ID) && digest.MatchString(p.Tree) && p.Bytes > 0 && (p.Archive == nil || digest.MatchString(p.Archive.Snapshot))
}

func (r Repository) accountSource(label string) (Repository, error) {
	var err error
	if label != "" {
		r, err = r.namedCopy(label)
		if err != nil {
			return Repository{}, err
		}
	}
	if r.Held == nil || r.Directory != "" || r.expectedID() == "" || private(r.Key, false) != nil {
		return Repository{}, storageUnknown
	}
	return r, nil
}

func (r Repository) sourceApproval(pt Point, previous string) string {
	return reviewDigest([]any{"restoreMissing", r.Identity, r.ID, r.Held.Snapshot, r.Repo, r.expectedID(), pt, previous})
}

func (s *Service) accountRecovery(ctx context.Context, t *Tenant, q Request) (Result, error) {
	var result Result
	r, err := t.repo.accountSource(q.Target)
	if err != nil {
		return result, err
	}
	if err = r.vacant(); err != nil {
		return result, err
	}
	state := t.view()
	if state.active() || slices.ContainsFunc(state.Jobs, Job.afterPending) {
		return result, busy
	}
	var previous string
	if len(state.Jobs) > 0 {
		previous = state.Jobs[0].ID
	}
	select {
	case s.reads <- struct{}{}:
		defer func() { <-s.reads }()
	default:
		return result, busy
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	pts, err := r.snapshots(ctx)
	if err != nil {
		return result, err
	}
	if q.Action == "accountPoints" {
		catalog := &accountCatalog{}
		for _, pt := range pts {
			if !fullPackage(pt) {
				catalog.Skipped++
				continue
			}
			var format archiveFormat
			if pt.Archive != nil {
				format = pt.Archive.Format
			}
			catalog.Points = append(catalog.Points, accountPoint{pt.ID, r.sourceApproval(pt, previous), pt.Time, pt.Bytes, format})
		}
		result.AccountPoints = catalog
		return result, nil
	}
	pt, ok := findPoint(pts, q.ID)
	if !ok || !fullPackage(pt) || q.Action != "restoreMissing" || q.Overwrite || q.Confirmation != r.Name || q.Approval != r.sourceApproval(pt, previous) {
		return result, accountChanged
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.managing || t.retired || t.cancel != nil || s.registry()[q.Account] != t || len(state.Jobs) != len(t.state.Jobs) || previous != "" && t.state.Jobs[0].ID != previous {
		return result, accountChanged
	}
	if len(state.Jobs) > 0 && state.Jobs[0].Unconfirmed && q.Reviewed != previous {
		return result, accountChanged
	}
	if err = r.vacant(); err != nil {
		return result, err
	}
	now := time.Now()
	j := Job{ID: token(), Action: q.Action, Point: q.ID, Target: q.Target, State: "Queued", Created: now}
	j.configure(r.Held.Policy.QueuePolicy, BackupPlan{})
	if err = t.acceptConditions(&j, q, "Administrator", now); err != nil {
		return result, err
	}
	if len(state.Jobs) > 0 && state.Jobs[0].Unconfirmed {
		if err = r.releaseStaging(previous); err != nil {
			return result, err
		}
	}
	if err = state.enqueue(j, false); err != nil {
		return result, err
	}
	if err = t.save(state); err == nil {
		s.signal()
	}
	return result, err
}

func (s *Service) resumeHeld(ctx context.Context, t *Tenant, q Request) error {
	t.mu.Lock()
	if t.managing || t.retired || t.state.active() || slices.ContainsFunc(t.state.Jobs, Job.afterPending) {
		t.mu.Unlock()
		return busy
	}
	if len(t.state.Jobs) > 0 && q.Reviewed != t.state.Jobs[0].ID {
		t.mu.Unlock()
		return accountChanged
	}
	t.managing = true
	t.mu.Unlock()
	defer func() { t.mu.Lock(); t.managing = false; t.mu.Unlock() }()
	flag := "--confirm-resume"
	if q.Rebind {
		flag = "--confirm-rebind"
	}
	if err := activateAccount(ctx, t.repo.Name, flag, q.Approval); err != nil {
		return err
	}
	t.mu.Lock()
	t.retired = true
	t.mu.Unlock()
	if q.Reviewed != "" {
		if err := t.repo.releaseStaging(q.Reviewed); err != nil {
			log.Print("inspect the private account recovery staging directory after activation")
		}
	}
	if err := s.reloadTenant(t.repo.Name); err != nil {
		return err
	}
	s.signal()
	return nil
}
