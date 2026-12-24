package main

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
)

// The service always opens a repository with its own random key. Without
// encryption the repository accepts an empty password too, so any server can
// read the backups with nothing but the files. Encryption takes that away.
const emptyPassword = "--insecure-no-password"

// openKey identifies the empty password. It returns nothing when only a real
// key opens the repository.
func (r Repository) openKey(ctx context.Context) (string, error) {
	var out bounded
	err := r.run(ctx, r.Work, &out, "key", "list", "--json", "--no-cache", emptyPassword)
	var failure *exec.ExitError
	if errors.As(err, &failure) && failure.ExitCode() == 12 {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var keys []struct {
		ID      string
		Current bool
	}
	if json.Unmarshal(out.Bytes(), &keys) != nil {
		return "", storageUnknown
	}
	for _, k := range keys {
		if k.Current && digest.MatchString(k.ID) {
			return k.ID, nil
		}
	}
	return "", storageUnknown
}

func (r Repository) setEncryption(ctx context.Context, on bool) error {
	for {
		id, err := r.openKey(ctx)
		if err != nil || (id == "") == on {
			return err
		}
		if !on {
			return r.run(ctx, r.Work, nil, "key", "add", "--new-insecure-no-password")
		}
		if err = r.run(ctx, r.Work, nil, "key", "remove", id); err != nil {
			return err
		}
	}
}

// encryptStorage switches one repository. The configuration says "open" for
// the whole change, so an interruption can never hide an open repository.
func (s *Service) encryptStorage(ctx context.Context, t *Tenant, q Request) error {
	a, err := t.currentAccount(q.Account)
	if err != nil {
		return err
	}
	a.Copies = slices.Clone(a.Copies)
	r, err := repository(a)
	if err != nil {
		return err
	}
	open := &a.Open
	if q.Target != "" {
		if r, err = r.namedCopy(q.Target); err != nil {
			return err
		}
		i := slices.IndexFunc(a.Copies, func(cp Replica) bool { return cp.Label == q.Target })
		open = &a.Copies[i].Open
	}
	if err = r.verifyIdentity(ctx); err != nil {
		return err
	}
	save := func(state bool) error {
		*open = state
		if err := writeJSON(filepath.Join(configDir, a.Name+".json"), a); err != nil {
			return err
		}
		current := a
		current.Copies = slices.Clone(a.Copies)
		t.storage.Store(&current)
		return nil
	}
	if err = save(true); err != nil {
		return err
	}
	if err = r.setEncryption(ctx, q.Encrypted); err == nil {
		if q.Encrypted {
			return save(false)
		}
		return nil
	}
	// Go back to "encrypted" only when the repository confirms it.
	if id, e := r.openKey(ctx); e == nil && id == "" {
		return errors.Join(err, save(false))
	}
	return err
}
