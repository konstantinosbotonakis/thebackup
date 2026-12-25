// Package history keeps the backups of earlier accounts with the same username
// apart.
package history

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// Keep historical credentials separate from future changes to USER.env.
// The operator's original file stays in place. Never overwrite an earlier
// credential copy after an interrupted switch.
func FreezeEnvironment(r storage.Repository) error {
	if r.SeparateEnv {
		return nil
	}
	from, to := filepath.Join(system.ConfigDir, r.EnvFile()), filepath.Join(system.ConfigDir, r.ID+".env")
	current, err := (storage.Repository{Account: r.Account}).Environment(system.ConfigDir)
	if err != nil || !slices.Equal(current.Env, r.Env) {
		return refuse.AccountChanged
	}
	if err = system.Private(from, false); errors.Is(err, os.ErrNotExist) {
		if _, err = os.Lstat(to); !errors.Is(err, os.ErrNotExist) {
			return refuse.AccountChanged
		}
		return nil
	} else if err != nil {
		return err
	}
	if err = account.CopyPrivate(from, to); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	frozen := r.Account
	frozen.SeparateEnv = true
	check, err := (storage.Repository{Account: frozen}).Environment(system.ConfigDir)
	if err != nil || !slices.Equal(check.Env, r.Env) {
		return refuse.AccountChanged
	}
	return system.SyncDir(system.ConfigDir)
}

type Identity struct {
	CanExpire              bool                   `json:",omitempty"`
	Orphan                 *OrphanStatus          `json:",omitempty"`
	Origin                 *account.HistoryOrigin `json:",omitempty"`
	ID, Created            string
	UID                    uint32
	Domain                 string    `json:",omitempty"`
	Archived, Latest       time.Time `json:",omitzero"`
	Count                  int
	Copies                 []string `json:",omitempty"`
	Current, Held, Matches bool
	Select                 string `json:",omitempty"`
}
type Destination struct{ Name, Approval string }
type View struct {
	Name, Revision                    string
	Live                              *account.Identity `json:",omitempty"`
	Owner, Domain                     string            `json:",omitempty"`
	Missing, Changed, Suspended, Busy bool
	Entries                           []Identity
	Destinations                      []Destination `json:",omitempty"`
}

func ChangedIdentity(a account.Account) bool {
	if a.Directory != "" || a.UID == 0 {
		return false
	}
	who, _, err := account.Metadata(a.Name)
	return err == nil && who != a.Identity
}

func (v *View) ReadDestinations() error {
	if !v.Changed || v.Suspended || v.Busy || slices.ContainsFunc(v.Entries, func(h Identity) bool { return h.Matches }) {
		return nil
	}
	profiles, err := storage.Profiles()
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(profiles)) {
		v.Destinations = append(v.Destinations, Destination{name, system.ReviewDigest([]string{"new", v.Revision, name, profiles[name]})})
	}
	return nil
}

func HoldFor(r storage.Repository, state job.State) (account.RecoveryHold, error) {
	if r.Held != nil {
		return *r.Held, nil
	}
	h := account.RecoveryHold{Snapshot: system.Token(), Policy: job.Portable(state)}
	if err := h.Policy.Validate(r.Account); err != nil {
		return h, err
	}
	file := filepath.Join(r.Work, "state.json")
	if err := system.Private(file, false); err == nil {
		h.LocalState, err = account.FileDigest(file)
		if err != nil {
			return h, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return h, err
	}
	return h, nil
}

func RotateHistory(a account.Account, hold account.RecoveryHold, view View, selected string, newAccount *account.Account, now time.Time) (account.Account, error) {
	if view.Name != a.Name || len(view.Entries) == 0 || view.Entries[0].ID != a.ID || view.Busy {
		return account.Account{}, refuse.AccountChanged
	}
	prior := account.PriorAccount{Origin: a.Origin, Identity: a.Identity, ID: a.ID, Repo: a.Repo, Copies: a.Copies, Open: a.Open, RepositoryIDs: a.RepositoryIDs, Domain: a.Domain,
		Hold: hold, Archived: now.UTC(), Count: view.Entries[0].Count, Latest: view.Entries[0].Latest}
	histories := slices.Clone(a.History)
	var next account.Account
	switch {
	case newAccount != nil:
		if !view.Changed || view.Live == nil || a.KnownHistory(*view.Live) || view.Suspended || newAccount.Identity != *view.Live || newAccount.Reseller != nil || newAccount.Held != nil || newAccount.Directory != "" {
			return account.Account{}, refuse.AccountChanged
		}
		next = *newAccount
	case selected == a.ID:
		if a.Held != nil || !view.Changed && !view.Missing {
			return account.Account{}, refuse.AccountChanged
		}
		next = prior.Account()
	default:
		n := slices.IndexFunc(histories, func(h account.PriorAccount) bool { return h.ID == selected })
		if n < 0 {
			return account.Account{}, refuse.Missing
		}
		next = histories[n].Account()
		histories = slices.Delete(histories, n, n+1)
	}
	if next.ID != a.ID {
		histories = slices.Insert(histories, 0, prior)
	}
	next.History = histories
	if !next.ValidHistory() {
		return account.Account{}, refuse.Invalid
	}
	return next, nil
}

type OrphanStatus struct {
	Account, ID, Revision, State string
	Days, Removed                int       // Without days, every backup goes.
	Kept                         int       `json:",omitempty"` // Protected backups after the last run.
	Until                        time.Time `json:",omitzero"`  // When the next of these protections ends.
	Problem                      string    `json:",omitempty"`
	Next, Checked                time.Time `json:",omitzero"`
}
