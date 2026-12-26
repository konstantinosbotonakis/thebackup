package account

import (
	"path/filepath"
	"slices"
	"time"

	"thebackup/internal/system"
)

// Keep the initial identity visible to WHM after reassignment, even if
// two repositories are now bound to the same current hosting account.
type HistoryOrigin struct {
	UID             uint32
	Created, Domain string
}

// The active binding and all previous generations are published with one
// atomic configuration replacement. A dormant record cannot carry a
// reseller grant, a live queue or another nested history.
type PriorAccount struct {
	Origin *HistoryOrigin `json:",omitempty"`
	Identity
	Former        []FormerName `json:",omitempty"`
	ID, Repo      string
	RepositoryIDs map[string]string
	Copies        []Replica
	Open          bool `json:",omitempty"`
	Hold          RecoveryHold
	Domain        string `json:",omitempty"`
	Archived      time.Time
	Count         int
	Latest        time.Time `json:",omitzero"`
}

func (p PriorAccount) Account() Account {
	return Account{Origin: p.Origin, Identity: p.Identity, Former: p.Former, ID: p.ID, Repo: p.Repo, Copies: p.Copies, Open: p.Open, RepositoryIDs: p.RepositoryIDs, Held: &p.Hold, SeparateEnv: true, Domain: p.Domain}
}
func (a Account) Generations() []Account {
	all := make([]Account, 1, len(a.History)+1)
	all[0] = a
	for _, p := range a.History {
		all = append(all, p.Account())
	}
	return all
}
func (a Account) KeyIDs() []string {
	ids := []string{a.ID}
	for _, cp := range a.Copies {
		ids = append(ids, cp.KeyID)
	}
	return ids
}
func (a Account) ValidHistory() bool {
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
	for i, entry := range a.Generations() {
		if i > 0 {
			p := a.History[i-1]
			if p.Origin != nil && (p.Origin.Created == "" || p.Origin.UID == 0) || p.Name != a.Name || !validNames(p.Former) || p.UID == 0 || p.GID == 0 || p.Created == "" || !filepath.IsAbs(p.Home) || p.Home == "/" || p.Archived.IsZero() || p.Count < -1 ||
				!system.Digest.MatchString(p.ID) || !system.ValidRepo(p.Repo) || entry.ValidateCopies() != nil || !system.Digest.MatchString(p.Hold.Snapshot) ||
				p.Hold.LocalState != "" && !system.Digest.MatchString(p.Hold.LocalState) || p.Hold.Policy.Validate(entry) != nil {
				return false
			}
		}
		for _, id := range entry.KeyIDs() {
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
func (a Account) EnvFile() string {
	if a.SeparateEnv {
		return a.ID + ".env"
	}
	return a.Name + ".env"
}

func (a Account) KnownHistory(live Identity) bool {
	return a.Identity == live || slices.ContainsFunc(a.History, func(h PriorAccount) bool { return h.Identity == live })
}
