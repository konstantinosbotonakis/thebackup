package service

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/history"
	"thebackup/internal/hooks"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func historyBusy(state job.State) bool {
	return slices.ContainsFunc(state.Jobs, func(j job.Job) bool {
		return j.Active() || hooks.AfterPending(j) || j.PinnedRun() || j.CleanupUser != ""
	}) || len(state.Jobs) > 0 && state.Jobs[0].Action == "restoreMissing" && (state.Jobs[0].Unconfirmed || state.Jobs[0].State == "Review")
}

func historySummary(a account.Account, s job.State) (history.View, error) {
	v := history.View{Name: a.Name, Busy: historyBusy(s)}
	if a.Directory != "" || !system.Digest.MatchString(a.ID) {
		return v, refuse.Denied
	}
	who, details, err := account.Metadata(a.Name)
	if err == nil {
		v.Live = &who
		v.Owner, v.Domain, v.Suspended = details.Owner, details.Domain, details.Suspended
		v.Changed = who != a.Identity
	} else if a.MissingAccount() {
		v.Missing = true
	} else {
		return v, refuse.AccountChanged
	}
	v.Revision = system.ReviewDigest([]any{"history-v1", a, v.Live, v.Owner, v.Domain, v.Suspended, v.Missing})
	for i, item := range a.Generations() {
		h := history.Identity{Origin: item.Origin, ID: item.ID, UID: item.UID, Created: item.Created, Domain: item.Domain, Current: i == 0, Held: item.Held != nil, Matches: v.Live != nil && item.Identity == *v.Live, Count: -1}
		for _, cp := range item.Copies {
			h.Copies = append(h.Copies, cp.Label)
		}
		if i != 0 {
			prior := a.History[i-1]
			h.Archived, h.Count, h.Latest = prior.Archived, prior.Count, prior.Latest
		} else if !h.Held {
			h.Count = len(s.Points)
			if len(s.Points) > 0 {
				h.Latest = s.Points[0].Time
			}
		}
		if !v.Busy && (!h.Current || !h.Held && (v.Missing || v.Changed)) {
			h.Select = system.ReviewDigest([]string{"select", v.Revision, h.ID})
		}
		v.Entries = append(v.Entries, h)
	}
	return v, nil
}

type historySwitch struct {
	ID, Confirmation, Approval string
	Destination                string // Where a new history begins.
}

// switchHistory continues an account with an earlier history, or with a new
// and empty one.
func (s *Service) switchHistory(ctx context.Context, t *Tenant, q historySwitch, empty bool) error {
	if q.Confirmation != t.repo.Name || !system.Digest.MatchString(q.Approval) || !system.Digest.MatchString(q.ID) {
		return refuse.Denied
	}
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	t.mu.Lock()
	if t.retired || t.managing || t.orphanID != "" || t.cancel != nil || historyBusy(t.state) || len(t.browsing) != 0 {
		t.mu.Unlock()
		return refuse.Busy
	}
	t.managing, t.switching = true, true
	state := t.state
	t.mu.Unlock()
	defer func() { t.mu.Lock(); t.managing, t.switching = false, false; t.mu.Unlock(); s.signal() }()
	r := t.storageRepo()
	a, err := account.LoadAccount(t.repo.Name)
	if err != nil || s.registry()[t.repo.Name] != t || system.ReviewDigest(r.Account) != system.ReviewDigest(a) {
		return refuse.AccountChanged
	}
	view, err := historySummary(a, state)
	if err != nil {
		return err
	}
	var base string
	if empty {
		if q.ID != a.ID || view.ReadDestinations() != nil || !slices.Contains(view.Destinations, history.Destination{Name: q.Destination, Approval: q.Approval}) {
			return refuse.AccountChanged
		}
		dests, err := storage.Profiles()
		if err != nil {
			return err
		}
		base = dests[q.Destination]
		if base == "" || q.Approval != system.ReviewDigest([]string{"new", view.Revision, q.Destination, base}) {
			return refuse.AccountChanged
		}
	} else if !slices.ContainsFunc(view.Entries, func(h history.Identity) bool { return h.ID == q.ID && h.Select == q.Approval }) {
		return refuse.AccountChanged
	}
	if view.Missing {
		if err = a.Vacant(); err != nil {
			return err
		}
	}
	h, err := history.HoldFor(r, state)
	if err != nil {
		return err
	}
	if err = history.FreezeEnvironment(r); err != nil {
		return err
	}
	var fresh *account.Account
	if base != "" {
		if err = storage.PrepareStorage(base); err != nil {
			return err
		}
		id := system.Token()
		newAccount := account.Account{ID: id, Open: a.Open, Identity: *view.Live, Domain: view.Domain, Repo: strings.TrimSuffix(base, "/") + "/" + a.Name + "-" + id}
		init, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		if err = storage.InitRepository(init, &newAccount); err != nil {
			return err
		}
		fresh = &newAccount
	}
	next, err := history.RotateHistory(a, h, view, q.ID, fresh, time.Now())
	if err != nil {
		return err
	}
	if system.Private(account.KeyPath(next), false) != nil {
		return refuse.StorageUnknown
	}
	if view.Missing {
		if err = next.Vacant(); err != nil {
			return err
		}
	}
	repo, err := storage.For(next)
	if err != nil {
		return err
	}
	replacement, err := s.managedTenant(repo)
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	latest, err := historySummary(a, t.state)
	if err != nil || latest.Busy || t.retired || s.registry()[t.repo.Name] != t || latest.Revision != view.Revision || ctx.Err() != nil {
		return refuse.AccountChanged
	}
	if view.Missing && next.Vacant() != nil {
		return account.Present
	}
	if err = system.WriteJSON(filepath.Join(system.ConfigDir, a.Name+".json"), next); err != nil {
		// rename may have succeeded before a directory sync error.
		disk, e := account.LoadAccount(a.Name)
		if e != nil || system.ReviewDigest(disk) != system.ReviewDigest(next) {
			return err
		}
	}
	t.retired = true
	s.registryMu.Lock()
	tenants := maps.Clone(s.tenants)
	tenants[a.Name] = replacement
	s.tenants = tenants
	s.registryMu.Unlock()
	return err
}
