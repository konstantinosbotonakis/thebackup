package storage

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"

	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

// The service always opens a repository with its own random key. Without
// encryption the repository accepts an empty password too, so any server can
// read the backups with nothing but the files. Encryption takes that away.
//
// openKey identifies the empty password. It returns nothing when only a real
// key opens the repository.
func (r Repository) OpenKey(ctx context.Context) (string, error) {
	var out system.Bounded
	r.Keyless = true
	err := r.Run(ctx, r.Work, &out, "key", "list", "--json", "--no-cache")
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
		return "", refuse.StorageUnknown
	}
	for _, k := range keys {
		if k.Current && system.Digest.MatchString(k.ID) {
			return k.ID, nil
		}
	}
	return "", refuse.StorageUnknown
}

func (r Repository) SetEncryption(ctx context.Context, on bool) error {
	for {
		id, err := r.OpenKey(ctx)
		if err != nil || (id == "") == on {
			return err
		}
		if !on {
			return r.Run(ctx, r.Work, nil, "key", "add", "--new-insecure-no-password")
		}
		if err = r.Run(ctx, r.Work, nil, "key", "remove", id); err != nil {
			return err
		}
	}
}
