package storage

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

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

// A repository without encryption has two keys. Restic tries them one after
// the other, and each try costs about half a second of computing in every
// command. The hint names our key. It is no secret, and with an outdated one
// restic tries all keys as before.
func (r Repository) hintFile() string {
	return filepath.Join(r.Work, "key-hint-"+strings.TrimSuffix(filepath.Base(r.Key), ".key"))
}

func (r Repository) keyHint() string {
	if r.Keyless || !r.Open {
		return ""
	}
	id, _ := os.ReadFile(r.hintFile())
	if !system.Digest.Match(id) {
		return ""
	}
	return string(id)
}

// findKey asks once, after a command that worked, and remembers the answer.
// A failure only costs time.
func (r Repository) findKey(ctx context.Context) {
	if r.Keyless || !r.Open || r.HistoryOnly {
		return
	}
	if _, err := os.Lstat(r.hintFile()); err == nil {
		return
	}
	var out system.Bounded
	args := slices.Insert(r.sshOptions(), 0, "key", "list", "--json", "--no-lock", "--no-cache")
	if r.start(ctx, r.Work, nil, &out, args) != nil {
		return
	}
	var keys []struct {
		ID      string
		Current bool
	}
	if json.Unmarshal(out.Bytes(), &keys) != nil {
		return
	}
	for _, k := range keys {
		if k.Current && system.Digest.MatchString(k.ID) {
			_ = system.WriteFile(r.hintFile(), []byte(k.ID))
		}
	}
}
