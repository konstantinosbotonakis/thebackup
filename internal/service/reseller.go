package service

import (
	"context"
	"errors"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

type resellerStore struct {
	current atomic.Pointer[access.ResellerPolicy]
}

func (s *resellerStore) snapshot() access.ResellerPolicy {
	if s != nil {
		if p := s.current.Load(); p != nil {
			return *p
		}
	}
	return access.ResellerPolicy{}
}

// The dispatch and worker boundaries verify both live identities. Keep
// individual capability checks free of filesystem I/O when rendering lists.
func (t *Tenant) permits(uid uint32, key string, accountGrant bool) bool {
	if t.repo.Directory != "" || t.repo.Held != nil {
		return false
	}
	if uid == 0 {
		return true
	}
	if uid == t.repo.UID {
		return accountGrant
	}
	a := t.storageRepo().Account
	return a.Reseller != nil && a.Reseller.UID == uid && t.resellers.snapshot().Allows(a.ResellerRules, key, accountGrant)
}

func (t *Tenant) grantStamp(uid uint32) string {
	if uid == 0 || uid == t.repo.UID {
		return ""
	}
	a := t.storageRepo().Account
	if a.Reseller == nil || a.Reseller.UID != uid {
		return ""
	}
	return system.ReviewDigest([]any{a.ID, *a.Reseller, a.ResellerVersion, t.resellers.snapshot().Revision})
}

func (t *Tenant) ownsJob(uid uint32, j job.Job) bool {
	if j.UID != uid {
		return false
	}
	if uid == 0 || uid == t.repo.UID {
		return j.Grant == ""
	}
	return j.Grant != "" && j.Grant == t.grantStamp(uid)
}
func (t *Tenant) liveGrant(j job.Job) bool {
	if j.Grant == "" {
		return j.UID == 0 || j.UID == t.repo.UID
	}
	return t.ownsJob(j.UID, j) && t.storageRepo().Role(j.UID) == "Reseller"
}

func (s *Service) reviewReseller(t *Tenant) (access.ResellerAccess, account.Identity) {
	a := t.storageRepo().Account
	v := access.ResellerAccess{ResellerPolicy: s.resellers.snapshot(), OnDemand: t.view().OnDemand, Overrides: a.ResellerRules}
	if a.Reseller != nil {
		v.GrantedTo = a.Reseller.Name
	}
	var candidate account.Identity
	current, name, err := account.Identify(a.Name)
	if err == nil && current == a.Identity && name != "root" && name != a.Name {
		if owner, _, e := account.Identify(name); e == nil && owner.UID != a.UID {
			candidate = owner
			v.Owner = name
			v.Active = a.Reseller != nil && *a.Reseller == owner
		}
	}
	if !v.Active {
		a.ResellerRules = nil
	}
	v.Effective = v.Rights(a, v.OnDemand)
	v.Approval = system.ReviewDigest([]any{a.ID, a.Identity, a.Reseller, a.ResellerVersion, candidate, v.ResellerPolicy, v.OnDemand, v.Overrides})
	return v, candidate
}

// Invalidate the previous grant's queued work and unconsumed reviews.
// Already-committing mutations must finish their own verification.
func (t *Tenant) invalidateDelegation() {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.state
	updated := false
	for id, ticket := range t.tickets {
		if ticket.UID != 0 && ticket.UID != t.repo.UID {
			delete(t.tickets, id)
		}
	}
	for i, j := range state.Jobs {
		if j.Grant == "" || t.ownsJob(j.UID, j) {
			continue
		}
		if !j.Active() {
			if j.State == "Completed" && time.Since(j.Finished) < job.Lifetime && system.Digest.MatchString(j.ID) && !slices.ContainsFunc(state.Jobs, func(other job.Job) bool { return other.Active() && other.Parent == j.ID }) {
				t.expireGrantArtifacts(j)
			}
			continue
		}
		if j.State == "Running" {
			if !committing(j) && t.cancel != nil {
				t.cancel()
			}
			continue
		}
		if !updated {
			state.Jobs = slices.Clone(state.Jobs)
			updated = true
		}
		state.Jobs[i].State = "Cancelled"
		state.Jobs[i].DBUser = nil
		state.Jobs[i].Paused = false
		state.Jobs[i].Finished = time.Now()
		state.Jobs[i].Problem = "Reseller permissions changed."
	}
	if updated {
		if err := t.save(state); err != nil {
			// The new grant is already authoritative. Worker admission also
			// rejects the stale receipt on restart.
			log.Print("unable to record a cancelled reseller request")
		}
	}
}

func (s *Service) showResellerDefaults(context.Context, *call, noInput) (Result, error) {
	return Result{Reseller: &access.ResellerAccess{ResellerPolicy: s.resellers.snapshot()}}, nil
}

type resellerDefaults struct {
	Approval string
	Rules    account.ResellerRules
}

func (s *Service) saveResellerDefaults(ctx context.Context, c *call, in resellerDefaults) (Result, error) {
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return Result{}, err
	}
	defer lock.Close()
	old := s.resellers.snapshot()
	if in.Approval != old.Revision {
		return Result{}, access.ResellerChanged
	}
	if in.Rules == nil || !in.Rules.Valid(true) {
		return Result{}, access.ResellerInvalid
	}
	if !maps.Equal(old.Defaults, in.Rules) {
		next := access.ResellerPolicy{Revision: system.Token(), Defaults: maps.Clone(in.Rules)}
		if err = system.WriteJSON(filepath.Join(system.ConfigDir, access.ResellerFile), next); err != nil {
			return Result{}, err
		}
		s.resellers.current.Store(&next)
		for _, tenant := range s.registry() {
			if tenant.storageRepo().Reseller != nil {
				tenant.invalidateDelegation()
			}
		}
		s.signal()
	}
	return s.showResellerDefaults(ctx, c, noInput{})
}

// resold finds an account that can belong to a reseller.
func (s *Service) resold(name string) (*Tenant, error) {
	t := s.registry()[name]
	if t == nil || t.repo.Directory != "" || t.repo.Held != nil {
		return nil, refuse.Denied
	}
	return t, nil
}

func (s *Service) showReseller(_ context.Context, c *call, _ noInput) (Result, error) {
	t, err := s.resold(c.account)
	if err != nil {
		return Result{}, err
	}
	v, _ := s.reviewReseller(t)
	return Result{Reseller: &v}, nil
}

// changeReseller saves the reviewed account after edit, unless that has
// nothing to change.
func (s *Service) changeReseller(name, approval string, edit func(a *account.Account, v access.ResellerAccess, owner account.Identity) (changed bool, err error)) (Result, error) {
	t, err := s.resold(name)
	if err != nil {
		return Result{}, err
	}
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return Result{}, err
	}
	defer lock.Close()
	a, err := account.LoadAccount(name)
	if err != nil || a.ID != t.repo.ID || a.Identity != t.repo.Identity || a.Held != nil || a.ResellerVersion != t.storageRepo().ResellerVersion {
		return Result{}, access.ResellerChanged
	}
	v, owner := s.reviewReseller(t)
	if v.Approval != approval {
		return Result{}, access.ResellerChanged
	}
	changed, err := edit(&a, v, owner)
	if err != nil {
		return Result{}, err
	}
	if !changed {
		return Result{Reseller: &v}, nil
	}
	a.ResellerVersion = system.Token()
	if !a.ValidReseller() {
		return Result{}, refuse.Invalid
	}
	if err = system.WriteJSON(filepath.Join(system.ConfigDir, a.Name+".json"), a); err != nil {
		return Result{}, err
	}
	t.storage.Store(&a)
	t.invalidateDelegation()
	s.signal()
	v, _ = s.reviewReseller(t)
	return Result{Reseller: &v}, nil
}

type resellerRemoval struct{ Approval string }

func (s *Service) revokeReseller(_ context.Context, c *call, in resellerRemoval) (Result, error) {
	return s.changeReseller(c.account, in.Approval, func(a *account.Account, _ access.ResellerAccess, _ account.Identity) (bool, error) {
		if a.Reseller == nil {
			return false, refuse.Missing
		}
		a.Reseller, a.ResellerRules = nil, nil
		return true, nil
	})
}

type resellerChange struct {
	Target, Approval string
	Rules            account.ResellerRules
}

func (s *Service) saveReseller(_ context.Context, c *call, in resellerChange) (Result, error) {
	return s.changeReseller(c.account, in.Approval, func(a *account.Account, v access.ResellerAccess, owner account.Identity) (bool, error) {
		if v.Owner == "" || in.Target != v.Owner || in.Rules == nil || !in.Rules.Valid(false) {
			return false, access.ResellerInvalid
		}
		for key := range in.Rules {
			if v.Defaults[key] == "never" {
				return false, access.ResellerInvalid
			}
		}
		rules := maps.Clone(in.Rules)
		if v.Active {
			// Locked exceptions are suspended, not editable. Saving a different
			// permission must not silently erase the operator's previous choice.
			for key, prior := range a.ResellerRules {
				if v.Defaults[key] == "never" {
					rules[key] = prior
				}
			}
			if maps.Equal(a.ResellerRules, rules) {
				return false, nil
			}
		}
		a.Reseller, a.ResellerRules = &owner, rules
		return true, nil
	})
}

// Recheck configuration on every chunk and the live cPanel ownership at
// least once per second during a transfer. Sent bytes cannot be recalled.
type accountReader struct {
	source *os.File
	tenant *Tenant
	uid    uint32
	stamp  string
	next   time.Time
}

func (r *accountReader) Read(b []byte) (int, error) {
	r.tenant.mu.Lock()
	retired := r.tenant.retired
	r.tenant.mu.Unlock()
	if retired || r.tenant.grantStamp(r.uid) != r.stamp {
		return 0, refuse.Denied
	}
	if now := time.Now(); !now.Before(r.next) {
		role := r.tenant.storageRepo().Role(r.uid)
		if role == "" || (role == "Reseller") != (r.stamp != "") {
			return 0, refuse.Denied
		}
		r.next = now.Add(time.Second)
	}
	return r.source.Read(b)
}

// Retire only access-specific staging files. Recovery points and undo
// journals have independent retention and are never touched here.
func (t *Tenant) expireGrantArtifacts(j job.Job) {
	var kinds []string
	switch j.Action {
	case "download", "downloadArchive", "downloadDatabase":
		kinds = []string{"download"}
	case "prepareMail":
		kinds = []string{"maildata", "mailplan"}
	case "previewFiles":
		kinds = []string{"payload", "plan"}
	}
	for _, kind := range kinds {
		err := os.Remove(filepath.Join(t.repo.Work, kind+"-"+j.ID))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Print("could not retire a revoked reseller export")
		}
	}
}
