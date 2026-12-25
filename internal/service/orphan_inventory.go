package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/history"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// An orphan is a specific repository generation, never a username by
// itself. A recovery hold, ambiguous identity or suspension prevents expiry.
var orphanUnsafe = refuse.New(http.StatusBadRequest, "Cannot confirm this history is disconnected. Check the current identity, recovery holds and active work.")
var orphanChanged = refuse.New(http.StatusConflict, "The account, policy or backups changed. Inspect the history and preview expiry again.")
var orphanStorage = refuse.New(http.StatusBadRequest, "Cannot verify every repository. Check the keys, storage permissions, locks and backup catalogue.")
var orphanUnavailable = refuse.New(http.StatusConflict, "Orphan cleanup is paused. Check the private retention file and restart the service.")

type orphanItem struct {
	ShortID string
	Time    time.Time
	Archive bool `json:",omitempty"`
}

type orphanLocation struct {
	DuePoints              []orphanItem `json:",omitempty"`
	Label, Type            string
	Points, Due, Protected int
	Bytes                  int64
	Oldest                 time.Time `json:",omitzero"`
}

type orphanReview struct {
	Saved                 account.Identity
	Domain                string
	Account, ID, Revision string
	Days                  int
	Locations             []orphanLocation
	Next                  time.Time `json:",omitzero"`
	Approval              string    `json:",omitempty"`
}

type orphanSource struct {
	account account.Account
	index   int // -1 is the disconnected primary identity
	policy  account.SavedPolicy
	binding string
}

func disconnected(a account.Account, state job.State, v history.View, id string) (orphanSource, error) {
	var empty orphanSource
	if a.Directory != "" || a.Held != nil || state.ExpiryHold || v.Name != a.Name || v.Busy || v.Suspended || v.Changed || v.Missing != (v.Live == nil) {
		return empty, orphanUnsafe
	}
	if v.Live != nil && *v.Live != a.Identity {
		return empty, orphanUnsafe
	}
	var src orphanSource
	var epoch any
	if id == a.ID {
		if !v.Missing {
			return empty, orphanUnsafe
		}
		src = orphanSource{account: a, index: -1, policy: job.Portable(state)}
		epoch = state.RecoveredFrom
	} else {
		n := slices.IndexFunc(a.History, func(h account.PriorAccount) bool { return h.ID == id })
		if n < 0 {
			return empty, orphanUnsafe
		}
		prior := a.History[n]
		if v.Live != nil {
			// A previous selection may already belong to this customer even
			// though its repository ID or current Unix UID differs.
			if prior.Created == v.Live.Created || prior.Origin != nil && prior.Origin.Created == v.Live.Created || a.Origin != nil && (a.Origin.Created == prior.Created || prior.Origin != nil && a.Origin.Created == prior.Origin.Created) {
				return empty, orphanUnsafe
			}
		}
		src = orphanSource{account: prior.Account(), index: n, policy: prior.Hold.Policy}
		epoch = []any{prior.Archived, prior.Hold.Snapshot, state.RecoveredFrom}
	}
	g := src.account
	if g.UID == 0 || g.Name != a.Name || g.Created == "" || !system.Digest.MatchString(g.ID) {
		return empty, orphanUnsafe
	}
	// Deliberately exclude cached counts, which change after a verified run.
	src.binding = system.ReviewDigest([]any{"orphan-v1", a.ID, a.Identity, a.Origin, g.Identity, g.Origin, g.Domain, g.ID, g.SeparateEnv, g.Repo, g.Copies, g.RepositoryIDs, epoch, v.Live, v.Owner, v.Domain, src.policy.Notes, src.policy.Origins})
	return src, nil
}

func (s *Service) orphanSource(t *Tenant, id string) (orphanSource, error) {
	var empty orphanSource
	if t == nil || s.registry()[t.repo.Name] != t {
		return empty, orphanUnsafe
	}
	a := t.storageRepo().Account
	disk, err := account.LoadAccount(a.Name)
	if err != nil || system.ReviewDigest(disk) != system.ReviewDigest(a) {
		return empty, orphanChanged
	}
	t.mu.Lock()
	state := t.state
	dormant := t.orphanID == id && a.ID != id
	t.mu.Unlock()
	v, err := historySummary(a, state)
	// New jobs in the replacement account use a different key and
	// repository. They do not invalidate this generation's reservation.
	if dormant && v.Live != nil && !v.Changed {
		v.Busy = false
	}
	if err != nil {
		return empty, orphanUnsafe
	}
	src, err := disconnected(a, state, v, id)
	if err != nil {
		return empty, err
	}
	if v.Missing && (a.Vacant() != nil || src.account.Vacant() != nil) {
		return empty, orphanUnsafe
	}
	return src, nil
}

type orphanStorePlan struct {
	repo               storage.Repository
	points, drop, kept []storage.Point
}
type orphanPlan struct {
	source    orphanSource
	view      orphanReview
	stores    []orphanStorePlan
	inventory string
}

func orphanPoints(ctx context.Context, r storage.Repository) ([]storage.Point, error) {
	if r.ExpectedID() == "" || system.Private(r.Key, false) != nil {
		return nil, orphanStorage
	}
	rules, err := storage.ConfiguredStorage(system.ConfigDir)
	if err != nil {
		return nil, orphanStorage
	}
	limits, err := storage.AccessRules(storage.MatchesStorage(rules, r.Repo), "forget")
	if err != nil || limits.LockDays > 0 {
		return nil, orphanStorage
	}
	r.HistoryOnly = true
	if err = r.VerifyIdentity(ctx); err != nil {
		return nil, orphanStorage
	}
	points, err := r.ReadPoints(ctx, true)
	if err != nil {
		return nil, orphanStorage
	}
	// A filtered listing alone can hide unrelated, incomplete or untagged
	// snapshots. Require a closed inventory before offering any removal.
	var buf system.Bounded
	if err = r.Run(ctx, r.Work, &buf, "snapshots", "--json", "--no-lock", "--no-cache"); err != nil {
		return nil, orphanStorage
	}
	var all []struct{ ID, Hostname string }
	if json.Unmarshal(buf.Bytes(), &all) != nil {
		return nil, orphanStorage
	}
	seen := map[string]bool{}
	for _, p := range points {
		if seen[p.ID] || p.Time.IsZero() || p.Bytes < 0 || !system.Digest.MatchString(p.Original) {
			return nil, orphanStorage
		}
		seen[p.ID] = true
		if p.Archive != nil {
			key := p.Archive.Snapshot
			if !system.Digest.MatchString(key) || seen[key] {
				return nil, orphanStorage
			}
			seen[key] = true
		}
	}
	for _, raw := range all {
		if raw.Hostname != r.ID || !seen[raw.ID] {
			return nil, orphanStorage
		}
		delete(seen, raw.ID)
	}
	if len(seen) != 0 {
		return nil, orphanStorage
	}
	return points, nil
}

// Restic copies have distinct IDs. Use the original snapshot identity to
// apply a protection across destinations, including after a mirror rebuild.
func (p *orphanPlan) prepare(now time.Time) error {
	if p.view.Days < 0 || p.view.Days > 36500 || len(p.stores) == 0 {
		return refuse.Invalid
	}
	origins := map[string]string{}
	times := map[string]time.Time{}
	var inventories []string
	for _, store := range p.stores {
		inventories = append(inventories, pointSetID(store.points))
		for _, pt := range store.points {
			if !system.Digest.MatchString(pt.ID) || !system.Digest.MatchString(pt.Original) || pt.Time.IsZero() || pt.Time.After(now) || pt.LockDays < 0 || pt.LockDays > 36500 {
				return orphanStorage
			}
			if previous, ok := times[pt.Original]; ok && !previous.Equal(pt.Time) {
				return orphanStorage
			}
			times[pt.Original] = pt.Time
			origins[pt.ID] = pt.Original
		}
	}
	p.inventory = system.ReviewDigest([]any{p.view.Days, inventories})
	pins := map[string]plan.Annotation{}
	for id, a := range p.source.policy.Notes {
		if !a.At(now).Pinned {
			continue
		}
		original := origins[id]
		if previous := p.source.policy.Origins[id]; previous != "" {
			if original != "" && original != previous {
				return orphanStorage
			}
			original = previous
		}
		if _, ok := times[original]; !ok {
			return orphanStorage
		}
		pins[original] = pins[original].MergeProtection(a)
	}
	var removal []string
	for i := range p.stores {
		store := &p.stores[i]
		loc := orphanLocation{Type: storage.Backend(store.repo.Repo), Points: len(store.points)}
		if i != 0 {
			loc.Label = p.source.account.Copies[i-1].Label
		}
		for _, pt := range store.points {
			if loc.Oldest.IsZero() || pt.Time.Before(loc.Oldest) {
				loc.Oldest = pt.Time
			}
			pin := pins[pt.Original]
			cutoff := pt.Time.UTC().AddDate(0, 0, p.view.Days)
			lock := pt.Time.UTC().AddDate(0, 0, pt.LockDays)
			if pin.Pinned || lock.After(now) {
				loc.Protected++
			}
			if pin.Pinned && pin.Until.IsZero() {
				store.kept = append(store.kept, pt)
				continue
			}
			if lock.After(cutoff) {
				cutoff = lock
			}
			if pin.Until.After(cutoff) {
				cutoff = pin.Until
			}
			if p.view.Next.IsZero() || cutoff.Before(p.view.Next) {
				p.view.Next = cutoff
			}
			if cutoff.After(now) {
				store.kept = append(store.kept, pt)
				continue
			}
			loc.Due++
			loc.DuePoints = append(loc.DuePoints, orphanItem{ShortID: pt.ID[:12], Time: pt.Time, Archive: pt.Archive != nil})
			loc.Bytes += pt.Bytes
			store.drop = append(store.drop, pt)
		}
		removal = append(removal, system.ReviewDigest(store.drop))
		p.view.Locations = append(p.view.Locations, loc)
	}
	p.view.Approval = system.ReviewDigest([]any{p.source.binding, p.inventory, p.view, removal})
	return nil
}

func (s *Service) orphanInventory(ctx context.Context, t *Tenant, id, revision string, days int) (orphanPlan, error) {
	var p orphanPlan
	if days < 0 || days > 36500 || !system.Digest.MatchString(id) {
		return p, refuse.Invalid
	}
	src, err := s.orphanSource(t, id)
	if err != nil {
		return p, err
	}
	r, err := storage.For(src.account)
	if err != nil {
		return p, orphanStorage
	}
	p.source = src
	p.view = orphanReview{Account: r.Name, ID: id, Revision: revision, Days: days, Saved: r.Identity, Domain: r.Domain}
	stores := []storage.Repository{r}
	for _, cp := range r.Copies {
		stores = append(stores, r.Secondary(cp))
	}
	seen := map[string]bool{}
	for _, dst := range stores {
		if seen[dst.ExpectedID()] {
			return p, orphanStorage
		}
		seen[dst.ExpectedID()] = true
		points, err := orphanPoints(ctx, dst)
		if err != nil {
			return p, err
		}
		p.stores = append(p.stores, orphanStorePlan{repo: dst, points: points})
	}
	if err = p.prepare(time.Now().UTC()); err != nil {
		return p, err
	}
	check, err := s.orphanSource(t, id)
	if err != nil || check.binding != src.binding {
		return p, orphanChanged
	}
	return p, nil
}

// reviewOrphan reads every copy while nobody else uses the account. Without
// days, all backups are due except the protected ones.
func (s *Service) reviewOrphan(ctx context.Context, t *Tenant, id, revision string, days int) (orphanPlan, error) {
	if !t.beginRead(ctx, "previewOrphan") {
		return orphanPlan{}, refuse.Busy
	}
	defer func() { <-t.browsing }()
	select {
	case s.reads <- struct{}{}:
		defer func() { <-s.reads }()
	default:
		return orphanPlan{}, refuse.Busy
	}
	read, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	return s.orphanInventory(read, t, id, revision, days)
}

// schedule turns a reviewed plan into work. The worker compares the binding and
// the inventory with a fresh reading before it removes anything.
func (p orphanPlan) schedule(old orphanRule) orphanRule {
	return orphanRule{OrphanStatus: history.OrphanStatus{Account: p.view.Account, ID: p.view.ID, Revision: old.Revision, Days: p.view.Days, Next: p.view.Next, State: "Scheduled", Removed: old.Removed, Checked: old.Checked}, Binding: p.source.binding, Inventory: p.inventory}
}

func orphanProblem(err error) string {
	for _, known := range []error{orphanUnsafe, orphanChanged, orphanStorage, storage.Paused, storage.Protected, refuse.StorageUnknown, storage.Mismatch, account.Present, refuse.Busy} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return "The removal stopped before it finished. Check the service log."
}
