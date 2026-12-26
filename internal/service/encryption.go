package service

import (
	"context"
	"errors"
	"path/filepath"
	"slices"

	"thebackup/internal/account"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// encryptStorage switches one repository. The configuration says "open" for
// the whole change, so an interruption can never hide an open repository.
func (s *Service) encryptStorage(ctx context.Context, t *Tenant, q encryptionChange) error {
	a, err := t.currentAccount(t.repo.Name)
	if err != nil {
		return err
	}
	a.Copies = slices.Clone(a.Copies)
	r, err := storage.For(a)
	if err != nil {
		return err
	}
	open := &a.Open
	if q.Target != "" {
		if r, err = r.NamedCopy(q.Target); err != nil {
			return err
		}
		i := slices.IndexFunc(a.Copies, func(cp account.Replica) bool { return cp.Label == q.Target })
		open = &a.Copies[i].Open
	}
	if err = r.VerifyIdentity(ctx); err != nil {
		return err
	}
	// A read-only place must refuse before the page shows its backups as open.
	if _, err = r.StorageArgs(ctx, []string{"key"}); err != nil {
		return err
	}
	save := func(state bool) error {
		*open = state
		if err := system.WriteJSON(filepath.Join(system.ConfigDir, a.Name+".json"), a); err != nil {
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
	if err = r.SetEncryption(ctx, q.Encrypted); err == nil {
		if q.Encrypted {
			return save(false)
		}
		return nil
	}
	// Go back to "encrypted" only when the repository confirms it.
	if id, e := r.OpenKey(ctx); e == nil && id == "" {
		return errors.Join(err, save(false))
	}
	return err
}
