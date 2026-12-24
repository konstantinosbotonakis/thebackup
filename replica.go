package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
)

type Replica struct {
	Label, Repo, KeyID string
	Open               bool `json:",omitempty"` // Accepts an empty password.
}

var incompleteCopy = errors.New("secondary copy failed")

func (a Account) validateCopies() error {
	labels := map[string]bool{}
	ids := map[string]bool{a.ID: true}
	destinations := map[string]bool{a.Repo: true}
	for _, cp := range a.Copies {
		if !username.MatchString(cp.Label) || labels[cp.Label] || !digest.MatchString(cp.KeyID) || ids[cp.KeyID] || !validRepo(cp.Repo) || destinations[cp.Repo] {
			return invalid
		}
		if a.Directory != "" && validDirectory(a.Directory, cp.Repo) != nil {
			return invalid
		}
		labels[cp.Label] = true
		ids[cp.KeyID] = true
		destinations[cp.Repo] = true
	}
	for key, id := range a.RepositoryIDs {
		if !ids[key] || !digest.MatchString(id) {
			return invalid
		}
	}
	return nil
}

func (r Repository) namedCopy(label string) (Repository, error) {
	if !username.MatchString(label) {
		return Repository{}, invalid
	}
	for _, cp := range r.Copies {
		if cp.Label == label {
			return r.secondary(cp), nil
		}
	}
	return Repository{}, missing
}

func (r Repository) secondary(cp Replica) Repository {
	// Keep the original account's hostname filter. restic copy retains it
	// even though the destination repository uses an independent key.
	r.Repo, r.Open = cp.Repo, cp.Open
	r.Key = filepath.Join(configDir, cp.KeyID+".key")
	return r
}

func (r Repository) sourceForCopy(cp Replica) Repository {
	dst := r.secondary(cp)
	dst.Env = append(append([]string{}, r.Env...), "RESTIC_FROM_REPOSITORY="+r.Repo, "RESTIC_FROM_PASSWORD_FILE="+r.Key)
	return dst
}

func addCopy(ctx context.Context, name, label, dest string, encrypt bool) error {
	a, err := loadAccount(name)
	if err != nil {
		return err
	}
	_, err = initialiseCopy(ctx, a, label, dest, encrypt)
	if err == nil {
		fmt.Println("Secondary added. Refresh your recovery vault, restart the service and run Sync copies.")
	}
	return err
}
func initialiseCopy(ctx context.Context, a Account, label, dest string, encrypt bool) (Account, error) {
	if a.Held != nil {
		return a, onHold
	}
	cp := Replica{Label: label, Repo: dest, KeyID: token(), Open: !encrypt}
	a.Copies = append(a.Copies, cp)
	if err := a.validateCopies(); err != nil {
		return a, err
	}
	r, err := repository(a)
	if err != nil {
		return a, err
	}
	if err = r.verifyIdentity(ctx); err != nil {
		return a, err
	}
	dst := r.sourceForCopy(cp)
	if _, err = dst.storageArgs(ctx, []string{"init"}); err != nil {
		return a, err
	}
	if err = createKey(dst.Key); err != nil {
		return a, err
	}
	id, err := dst.initStorage(ctx, true)
	if err != nil {
		return a, fmt.Errorf("secondary initialisation failed, key retained in %s: %w", dst.Key, err)
	}
	if err = dst.setEncryption(ctx, encrypt); err != nil {
		return a, fmt.Errorf("secondary created, but its encryption could not be set, key retained in %s: %w", dst.Key, err)
	}
	if a.RepositoryIDs == nil {
		a.RepositoryIDs = map[string]string{}
	}
	a.RepositoryIDs[cp.KeyID] = id
	return a, writeJSON(filepath.Join(configDir, a.Name+".json"), a)
}

// copied runs after each secondary holds every recovery point.
func (r Repository) replicate(ctx context.Context, capture *Job, copied func(keyID string)) error {
	var failures []error
	if err := r.protectCurrent(ctx, capture); err != nil {
		failures = append(failures, err)
	}
	if len(r.Copies) > 0 {
		if err := r.verifyIdentity(ctx); err != nil {
			return errors.Join(incompleteCopy, err, errors.Join(failures...))
		}
	}
	for _, cp := range r.Copies {
		dst := r.sourceForCopy(cp)
		if err := private(dst.Key, false); err != nil {
			failures = append(failures, fmt.Errorf("%w: %s key unavailable", incompleteCopy, cp.Label))
			continue
		}
		if err := dst.run(ctx, dst.Work, nil, "copy", "--host", r.ID, "--tag", "ready"); err != nil {
			failures = append(failures, fmt.Errorf("%w: %s: %w", incompleteCopy, cp.Label, err))
			continue
		}
		if err := dst.protectCurrent(ctx, capture); err != nil {
			failures = append(failures, errors.Join(incompleteCopy, err))
			continue
		}
		copied(cp.KeyID)
	}
	return errors.Join(failures...)
}
