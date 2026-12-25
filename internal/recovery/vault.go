package recovery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/groups"
	"thebackup/internal/hooks"
	"thebackup/internal/job"
	"thebackup/internal/mfa"
	"thebackup/internal/monitor"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

const ManifestName = "thebackup-recovery"

type VaultManifest struct {
	Schema  int
	Created time.Time
	// Policies are keyed by the stable repository identity, not username.
	Policies map[string]account.SavedPolicy
	Files    map[string]string
}

func policyFor(a account.Account) (account.SavedPolicy, error) {
	if a.Held != nil {
		return a.Held.Policy, nil
	}
	dir := filepath.Join(system.DataDir, a.ID)
	if err := system.Private(dir, true); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return account.SavedPolicy{}, nil
		}
		return account.SavedPolicy{}, err
	}
	file := filepath.Join(dir, "state.json")
	if err := system.Private(file, false); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return account.SavedPolicy{}, nil
		}
		return account.SavedPolicy{}, err
	}
	f, err := os.Open(file)
	if err != nil {
		return account.SavedPolicy{}, err
	}
	defer f.Close()
	var s job.State
	if err = system.ReadJSON(f, &s); err != nil {
		return account.SavedPolicy{}, errors.New("invalid account state")
	}
	p := job.Portable(s)
	return p, p.Validate(a)
}

// Somebody who saves a setting holds a lock for a moment. That must not cost
// the vault its only backup of the day.
func waitLock(ctx context.Context, name string) (*os.File, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	for {
		lock, err := system.Acquire(name)
		if !errors.Is(err, refuse.Busy) || !system.Pause(ctx) {
			return lock, err
		}
	}
}

// The caller holds vault.lock.
func backupVault(ctx context.Context, r storage.Repository) error {
	stage, err := os.MkdirTemp(system.ConfigDir, viewPrefix)
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err = viewSettings(ctx, r, stage); err != nil {
		return err
	}
	// The view is complete, so nobody has to wait for the upload.
	return r.Store(ctx, stage, "configuration")
}

const viewPrefix = ".vault-view-"

// Build a private hard-linked view. No second plaintext copy of a key
// is written, and an atomic replacement of a source file cannot change
// the version already included in this capture.
func viewSettings(ctx context.Context, r storage.Repository, stage string) error {
	lock, err := waitLock(ctx, "enrol.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	key, err := os.Stat(r.Key)
	if err != nil {
		return err
	}
	m := VaultManifest{Schema: 1, Created: time.Now().UTC(), Policies: map[string]account.SavedPolicy{}, Files: map[string]string{}}
	err = filepath.WalkDir(system.ConfigDir, func(src string, entry os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if src == system.ConfigDir {
			return nil
		}
		name, e := filepath.Rel(system.ConfigDir, src)
		if e != nil {
			return e
		}
		if entry.IsDir() && strings.HasPrefix(name, viewPrefix) {
			// An interrupted backup leaves its links to the keys behind.
			if src != stage {
				if err := os.RemoveAll(src); err != nil {
					return err
				}
			}
			return filepath.SkipDir
		}
		if name == ManifestName {
			return errors.New("reserved vault manifest path already exists")
		}
		if err := system.Private(src, entry.IsDir()); err != nil {
			return err
		}
		target := filepath.Join(stage, name)
		if entry.IsDir() {
			return os.Mkdir(target, 0700)
		}
		if err := os.Link(src, target); err != nil {
			return err
		}
		st, e := os.Lstat(target)
		if e != nil || !st.Mode().IsRegular() || os.SameFile(st, key) {
			return refuse.Denied
		}
		sum, e := account.FileDigest(target)
		if e != nil {
			return e
		}
		m.Files[name] = sum
		if system.Single(name) && strings.HasSuffix(name, ".json") {
			a, err := account.ReadAccount(stage, strings.TrimSuffix(name, ".json"))
			if err != nil {
				return err
			}
			p, err := policyFor(a)
			if err != nil {
				return fmt.Errorf("cannot back up policy for %s: %w", a.Name, err)
			}
			m.Policies[a.ID] = p
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err = system.WriteJSON(filepath.Join(stage, ManifestName), m); err != nil {
		return err
	}
	_, _, err = ReadVault(stage)
	return err
}

// Verify the whole restored tree before importing even one account.
// Never accept links, unlisted files or a policy for another repository.
func ReadVault(dir string) (VaultManifest, []account.Account, error) {
	var m VaultManifest
	if err := system.Private(dir, true); err != nil {
		return m, nil, err
	}
	path := filepath.Join(dir, ManifestName)
	if err := system.Private(path, false); err != nil {
		return m, nil, errors.New("missing or unsafe recovery manifest, use vault recover for manual inspection")
	}
	f, err := os.Open(path)
	if err != nil {
		return m, nil, err
	}
	defer f.Close()
	if err = system.ReadJSON(f, &m); err != nil || m.Schema != 1 || m.Created.IsZero() || len(m.Files) == 0 {
		return m, nil, refuse.Invalid
	}
	count := 0
	var accounts []account.Account
	err = filepath.WalkDir(dir, func(src string, entry os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if src == dir || src == path {
			return nil
		}
		if e = system.Private(src, entry.IsDir()); e != nil {
			return e
		}
		if entry.IsDir() {
			return nil
		}
		name, e := filepath.Rel(dir, src)
		if e != nil {
			return e
		}
		sum, e := account.FileDigest(src)
		if e != nil || m.Files[name] != sum {
			return errors.New("vault file mismatched its manifest")
		}
		count++
		if system.Single(name) && strings.HasSuffix(name, ".json") {
			a, e := account.ReadAccount(dir, strings.TrimSuffix(name, ".json"))
			if e != nil {
				return errors.New("invalid account configuration")
			}
			accounts = append(accounts, a)
		}
		return nil
	})
	if err != nil {
		return m, nil, err
	}
	if count != len(m.Files) || len(accounts) != len(m.Policies) {
		return m, nil, refuse.Invalid
	}
	if _, err = mfa.LoadFactors(dir); err != nil {
		return m, nil, errors.New("invalid two-factor policy")
	}
	if _, err = access.LoadNotices(dir); err != nil {
		return m, nil, errors.New("invalid privacy notices")
	}
	if _, err = access.LoadResellerPolicy(dir); err != nil {
		return m, nil, errors.New("invalid reseller permissions")
	}
	if _, err = job.LoadActivity(dir); err != nil {
		return m, nil, refuse.ActivityInvalid
	}
	if _, err = monitor.LoadMonitorDelivery(dir); err != nil {
		return m, nil, errors.New("invalid monitor delivery settings")
	}
	if _, err = hooks.LoadHooks(dir); err != nil {
		return m, nil, errors.New("invalid automation hooks")
	}
	if _, err = access.LoadConditions(dir); err != nil {
		return m, nil, errors.New("invalid restore conditions")
	}
	if _, err = groups.LoadGroups(dir); err != nil {
		return m, nil, errors.New("invalid account group jobs")
	}
	if _, err = storage.ProfilesAt(dir); err != nil {
		return m, nil, errors.New("invalid destination profiles")
	}
	ids := map[string]bool{}
	for _, a := range accounts {
		p, ok := m.Policies[a.ID]
		if !ok || p.Validate(a) != nil {
			return m, nil, refuse.Invalid
		}
		for _, generation := range a.Generations() {
			if _, err = (storage.Repository{Account: generation}).Environment(dir); err != nil {
				return m, nil, errors.New("invalid storage environment")
			}
			keys := generation.KeyIDs()
			for _, id := range keys {
				name := id + ".key"
				if ids[id] || m.Files[name] == "" {
					return m, nil, errors.New("missing or repeated repository key")
				}
				ids[id] = true
				if st, err := os.Stat(filepath.Join(dir, name)); err != nil || st.Size() < 32 {
					return m, nil, errors.New("invalid repository key")
				}
			}
		}
	}
	return m, accounts, nil
}
