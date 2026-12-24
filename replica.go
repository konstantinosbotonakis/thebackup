package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
)

type Replica struct {
	Label, Repo, KeyID string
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
	return nil
}

func (r Repository) secondary(cp Replica) Repository {
	// Keep the original account's hostname filter. restic copy retains it
	// even though the destination repository uses an independent key.
	r.Repo = cp.Repo
	r.Key = filepath.Join(configDir, cp.KeyID+".key")
	return r
}

func (r Repository) sourceForCopy(cp Replica) Repository {
	dst := r.secondary(cp)
	dst.Env = append(append([]string{}, r.Env...), "RESTIC_FROM_REPOSITORY="+r.Repo, "RESTIC_FROM_PASSWORD_FILE="+r.Key)
	return dst
}

func addCopy(ctx context.Context, name, label, dest string) error {
	a, err := loadAccount(name)
	if err != nil {
		return err
	}
	if a.Held != nil {
		return onHold
	}
	cp := Replica{Label: label, Repo: dest, KeyID: token()}
	a.Copies = append(a.Copies, cp)
	if err = a.validateCopies(); err != nil {
		return err
	}
	r, err := repository(a)
	if err != nil {
		return err
	}
	dst := r.sourceForCopy(cp)
	if err = createKey(dst.Key); err != nil {
		return err
	}
	if err = dst.run(ctx, dst.Work, nil, "init", "--copy-chunker-params"); err != nil {
		return fmt.Errorf("secondary initialisation failed, key retained in %s: %w", dst.Key, err)
	}
	if err = writeJSON(filepath.Join(configDir, name+".json"), a); err != nil {
		return err
	}
	fmt.Println("Secondary added. Refresh your recovery vault, restart the service and run Sync copies.")
	return nil
}

func (r Repository) replicate(ctx context.Context) error {
	var failures []error
	for _, cp := range r.Copies {
		dst := r.sourceForCopy(cp)
		if err := private(dst.Key, false); err != nil {
			failures = append(failures, fmt.Errorf("%w: %s key unavailable", incompleteCopy, cp.Label))
			continue
		}
		if err := dst.run(ctx, dst.Work, nil, "copy", "--host", r.ID, "--tag", "ready"); err != nil {
			failures = append(failures, fmt.Errorf("%w: %s: %w", incompleteCopy, cp.Label, err))
		}
	}
	return errors.Join(failures...)
}
