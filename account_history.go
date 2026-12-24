package main

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Keep the initial identity visible to WHM after reassignment, even if
// two repositories are now bound to the same current hosting account.
type historyOrigin struct {
	UID             uint32
	Created, Domain string
}

// The active binding and all previous generations are published with one
// atomic configuration replacement. A dormant record cannot carry a
// reseller grant, a live queue or another nested history.
type priorAccount struct {
	Origin *historyOrigin `json:",omitempty"`
	Identity
	ID, Repo      string
	RepositoryIDs map[string]string
	Copies        []Replica
	Open          bool `json:",omitempty"`
	Hold          recoveryHold
	Domain        string `json:",omitempty"`
	Archived      time.Time
	Count         int
	Latest        time.Time `json:",omitzero"`
}

func (p priorAccount) account() Account {
	return Account{Origin: p.Origin, Identity: p.Identity, ID: p.ID, Repo: p.Repo, Copies: p.Copies, Open: p.Open, RepositoryIDs: p.RepositoryIDs, Held: &p.Hold, SeparateEnv: true, Domain: p.Domain}
}
func (a Account) generations() []Account {
	all := make([]Account, 1, len(a.History)+1)
	all[0] = a
	for _, p := range a.History {
		all = append(all, p.account())
	}
	return all
}
func (a Account) keyIDs() []string {
	ids := []string{a.ID}
	for _, cp := range a.Copies {
		ids = append(ids, cp.KeyID)
	}
	return ids
}
func (a Account) validHistory() bool {
	if a.Origin != nil && (a.Origin.Created == "" || a.Origin.UID == 0) {
		return false
	}
	if a.Directory != "" && (a.Origin != nil || a.SeparateEnv || len(a.History) > 0) {
		return false
	}
	if len(a.History) == 0 {
		return true
	}
	keys := map[string]bool{}
	paths := map[string]bool{}
	for i, entry := range a.generations() {
		if i > 0 {
			p := a.History[i-1]
			if p.Origin != nil && (p.Origin.Created == "" || p.Origin.UID == 0) || p.Name != a.Name || p.UID == 0 || p.GID == 0 || p.Created == "" || !filepath.IsAbs(p.Home) || p.Home == "/" || p.Archived.IsZero() || p.Count < -1 ||
				!digest.MatchString(p.ID) || !validRepo(p.Repo) || entry.validateCopies() != nil || !digest.MatchString(p.Hold.Snapshot) ||
				p.Hold.LocalState != "" && !digest.MatchString(p.Hold.LocalState) || p.Hold.Policy.validate(entry) != nil {
				return false
			}
		}
		for _, id := range entry.keyIDs() {
			if keys[id] {
				return false
			}
			keys[id] = true
		}
		if paths[entry.Repo] {
			return false
		}
		paths[entry.Repo] = true
		for _, cp := range entry.Copies {
			if paths[cp.Repo] {
				return false
			}
			paths[cp.Repo] = true
		}
	}
	return true
}
func (a Account) envFile() string {
	if a.SeparateEnv {
		return a.ID + ".env"
	}
	return a.Name + ".env"
}

// Keep historical credentials separate from future changes to USER.env.
// The operator's original file stays in place. Never overwrite an earlier
// credential copy after an interrupted switch.
func freezeEnvironment(r Repository) error {
	if r.SeparateEnv {
		return nil
	}
	from, to := filepath.Join(configDir, r.envFile()), filepath.Join(configDir, r.ID+".env")
	current, err := (Repository{Account: r.Account}).environment(configDir)
	if err != nil || !slices.Equal(current.Env, r.Env) {
		return accountChanged
	}
	if err = private(from, false); errors.Is(err, os.ErrNotExist) {
		if _, err = os.Lstat(to); !errors.Is(err, os.ErrNotExist) {
			return accountChanged
		}
		return nil
	} else if err != nil {
		return err
	}
	if err = copyPrivate(from, to); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	frozen := r.Account
	frozen.SeparateEnv = true
	check, err := (Repository{Account: frozen}).environment(configDir)
	if err != nil || !slices.Equal(check.Env, r.Env) {
		return accountChanged
	}
	return syncDir(configDir)
}

type historyIdentity struct {
	CanExpire              bool           `json:",omitempty"`
	Orphan                 *orphanStatus  `json:",omitempty"`
	Origin                 *historyOrigin `json:",omitempty"`
	ID, Created            string
	UID                    uint32
	Domain                 string    `json:",omitempty"`
	Archived, Latest       time.Time `json:",omitzero"`
	Count                  int
	Copies                 []string `json:",omitempty"`
	Current, Held, Matches bool
	Select                 string `json:",omitempty"`
}
type historyDestination struct{ Name, Approval string }
type historyView struct {
	Name, Revision                    string
	Live                              *Identity `json:",omitempty"`
	Owner, Domain                     string    `json:",omitempty"`
	Missing, Changed, Suspended, Busy bool
	Entries                           []historyIdentity
	Destinations                      []historyDestination `json:",omitempty"`
}

func (a Account) knownHistory(live Identity) bool {
	return a.Identity == live || slices.ContainsFunc(a.History, func(h priorAccount) bool { return h.Identity == live })
}
func (a Account) changedIdentity() bool {
	if a.Directory != "" || a.UID == 0 {
		return false
	}
	who, _, err := accountMetadata(a.Name)
	return err == nil && who != a.Identity
}

func historyBusy(state State) bool {
	return slices.ContainsFunc(state.Jobs, func(j Job) bool {
		return j.active() || j.afterPending() || j.pinnedRun() || j.CleanupUser != ""
	}) || len(state.Jobs) > 0 && state.Jobs[0].Action == "restoreMissing" && (state.Jobs[0].Unconfirmed || state.Jobs[0].State == "Review")
}

func historySummary(a Account, s State) (historyView, error) {
	v := historyView{Name: a.Name, Busy: historyBusy(s)}
	if a.Directory != "" || !digest.MatchString(a.ID) {
		return v, denied
	}
	who, details, err := accountMetadata(a.Name)
	if err == nil {
		v.Live = &who
		v.Owner, v.Domain, v.Suspended = details.Owner, details.Domain, details.Suspended
		v.Changed = who != a.Identity
	} else if a.missingAccount() {
		v.Missing = true
	} else {
		return v, accountChanged
	}
	v.Revision = reviewDigest([]any{"history-v1", a, v.Live, v.Owner, v.Domain, v.Suspended, v.Missing})
	for i, item := range a.generations() {
		h := historyIdentity{Origin: item.Origin, ID: item.ID, UID: item.UID, Created: item.Created, Domain: item.Domain, Current: i == 0, Held: item.Held != nil, Matches: v.Live != nil && item.Identity == *v.Live, Count: -1}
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
			h.Select = reviewDigest([]string{"select", v.Revision, h.ID})
		}
		v.Entries = append(v.Entries, h)
	}
	return v, nil
}

func (v *historyView) destinations() error {
	if !v.Changed || v.Suspended || v.Busy || slices.ContainsFunc(v.Entries, func(h historyIdentity) bool { return h.Matches }) {
		return nil
	}
	profiles, err := profiles()
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(profiles)) {
		v.Destinations = append(v.Destinations, historyDestination{name, reviewDigest([]string{"new", v.Revision, name, profiles[name]})})
	}
	return nil
}

func holdFor(r Repository, state State) (recoveryHold, error) {
	if r.Held != nil {
		return *r.Held, nil
	}
	h := recoveryHold{Snapshot: token(), Policy: portable(state)}
	if err := h.Policy.validate(r.Account); err != nil {
		return h, err
	}
	file := filepath.Join(r.Work, "state.json")
	if err := private(file, false); err == nil {
		h.LocalState, err = fileDigest(file)
		if err != nil {
			return h, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return h, err
	}
	return h, nil
}

func rotateHistory(a Account, hold recoveryHold, view historyView, selected string, newAccount *Account, now time.Time) (Account, error) {
	if view.Name != a.Name || len(view.Entries) == 0 || view.Entries[0].ID != a.ID || view.Busy {
		return Account{}, accountChanged
	}
	prior := priorAccount{Origin: a.Origin, Identity: a.Identity, ID: a.ID, Repo: a.Repo, Copies: a.Copies, Open: a.Open, RepositoryIDs: a.RepositoryIDs, Domain: a.Domain,
		Hold: hold, Archived: now.UTC(), Count: view.Entries[0].Count, Latest: view.Entries[0].Latest}
	histories := slices.Clone(a.History)
	var next Account
	switch {
	case newAccount != nil:
		if !view.Changed || view.Live == nil || a.knownHistory(*view.Live) || view.Suspended || newAccount.Identity != *view.Live || newAccount.Reseller != nil || newAccount.Held != nil || newAccount.Directory != "" {
			return Account{}, accountChanged
		}
		next = *newAccount
	case selected == a.ID:
		if a.Held != nil || !view.Changed && !view.Missing {
			return Account{}, accountChanged
		}
		next = prior.account()
	default:
		n := slices.IndexFunc(histories, func(h priorAccount) bool { return h.ID == selected })
		if n < 0 {
			return Account{}, missing
		}
		next = histories[n].account()
		histories = slices.Delete(histories, n, n+1)
	}
	if next.ID != a.ID {
		histories = slices.Insert(histories, 0, prior)
	}
	next.History = histories
	if !next.validHistory() {
		return Account{}, invalid
	}
	return next, nil
}

func (s *Service) switchHistory(ctx context.Context, t *Tenant, q Request) error {
	if q.Confirmation != t.repo.Name || !digest.MatchString(q.Approval) || !digest.MatchString(q.ID) {
		return denied
	}
	lock, err := acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	t.mu.Lock()
	if t.retired || t.managing || t.orphanID != "" || t.cancel != nil || historyBusy(t.state) || len(t.browsing) != 0 {
		t.mu.Unlock()
		return busy
	}
	t.managing, t.switching = true, true
	state := t.state
	t.mu.Unlock()
	defer func() { t.mu.Lock(); t.managing, t.switching = false, false; t.mu.Unlock(); s.signal() }()
	r := t.storageRepo()
	a, err := loadAccount(q.Account)
	if err != nil || s.registry()[q.Account] != t || reviewDigest(r.Account) != reviewDigest(a) {
		return accountChanged
	}
	view, err := historySummary(a, state)
	if err != nil {
		return err
	}
	var base string
	switch q.Action {
	case "separateHistory":
		if q.ID != a.ID || view.destinations() != nil || !slices.Contains(view.Destinations, historyDestination{q.Destination, q.Approval}) {
			return accountChanged
		}
		dests, err := profiles()
		if err != nil {
			return err
		}
		base = dests[q.Destination]
		if base == "" || q.Approval != reviewDigest([]string{"new", view.Revision, q.Destination, base}) {
			return accountChanged
		}
	case "selectHistory":
		if !slices.ContainsFunc(view.Entries, func(h historyIdentity) bool { return h.ID == q.ID && h.Select == q.Approval }) {
			return accountChanged
		}
	default:
		return invalid
	}
	if view.Missing {
		if err = a.vacant(); err != nil {
			return err
		}
	}
	h, err := holdFor(r, state)
	if err != nil {
		return err
	}
	if err = freezeEnvironment(r); err != nil {
		return err
	}
	var fresh *Account
	if base != "" {
		if err = prepareStorage(base); err != nil {
			return err
		}
		id := token()
		newAccount := Account{ID: id, Open: a.Open, Identity: *view.Live, Domain: view.Domain, Repo: strings.TrimSuffix(base, "/") + "/" + a.Name + "-" + id}
		init, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		if err = initRepository(init, &newAccount); err != nil {
			return err
		}
		fresh = &newAccount
	}
	next, err := rotateHistory(a, h, view, q.ID, fresh, time.Now())
	if err != nil {
		return err
	}
	if private(keyPath(next), false) != nil {
		return storageUnknown
	}
	if view.Missing {
		if err = next.vacant(); err != nil {
			return err
		}
	}
	repo, err := repository(next)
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
	if err != nil || latest.Busy || t.retired || s.registry()[q.Account] != t || latest.Revision != view.Revision || ctx.Err() != nil {
		return accountChanged
	}
	if view.Missing && next.vacant() != nil {
		return accountPresent
	}
	if err = writeJSON(filepath.Join(configDir, a.Name+".json"), next); err != nil {
		// rename may have succeeded before a directory sync error.
		disk, e := loadAccount(a.Name)
		if e != nil || reviewDigest(disk) != reviewDigest(next) {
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
