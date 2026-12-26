package storage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"thebackup/internal/account"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

var IncompleteCopy = errors.New("secondary copy failed")
var otherKeys = refuse.New(http.StatusConflict, "The main backup and this copy would be in S3 storage with different access keys. The backup engine can only use one pair of keys for both. Choose a place with the same keys, an SFTP server or a folder.")

func objectKeys(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		return !strings.HasPrefix(kv, "AWS_ACCESS_KEY_ID=") && !strings.HasPrefix(kv, "AWS_SECRET_ACCESS_KEY=")
	})
}

func (r Repository) NamedCopy(label string) (Repository, error) {
	if !system.Username.MatchString(label) {
		return Repository{}, refuse.Invalid
	}
	for _, cp := range r.Copies {
		if cp.Label == label {
			return r.Secondary(cp), nil
		}
	}
	return Repository{}, refuse.Missing
}

func (r Repository) Secondary(cp account.Replica) Repository {
	// Keep the original account's hostname filter. restic copy retains it
	// even though the destination repository uses an independent key.
	r.Repo, r.Open = cp.Repo, cp.Open
	r.Key = filepath.Join(system.ConfigDir, cp.KeyID+".key")
	return r
}

func (r Repository) SourceForCopy(cp account.Replica) Repository {
	dst := r.Secondary(cp)
	dst.Env = append(append([]string{}, r.Env...), "RESTIC_FROM_REPOSITORY="+r.Repo, "RESTIC_FROM_PASSWORD_FILE="+r.Key)
	return dst
}

func AddCopy(ctx context.Context, name, label, dest string, encrypt bool) error {
	a, err := account.LoadAccount(name)
	if err != nil {
		return err
	}
	_, err = InitialiseCopy(ctx, a, label, dest, encrypt)
	if err == nil {
		fmt.Println("Secondary added. Refresh your recovery vault, restart the service and run Sync copies.")
	}
	return err
}
func InitialiseCopy(ctx context.Context, a account.Account, label, dest string, encrypt bool) (account.Account, error) {
	if a.Held != nil {
		return a, account.OnHold
	}
	cp := account.Replica{Label: label, Repo: dest, KeyID: system.Token(), Open: !encrypt}
	a.Copies = append(a.Copies, cp)
	if err := a.ValidateCopies(); err != nil {
		return a, err
	}
	r, err := For(a)
	if err != nil {
		return a, err
	}
	if err = r.VerifyIdentity(ctx); err != nil {
		return a, err
	}
	dst := r.SourceForCopy(cp)
	if Backend(r.Repo) == "s3" && Backend(cp.Repo) == "s3" && !slices.Equal(objectKeys(r.credentials()), objectKeys(dst.credentials())) {
		return a, otherKeys
	}
	if _, err = dst.StorageArgs(ctx, []string{"init"}); err != nil {
		return a, err
	}
	if err = system.CreateKey(dst.Key); err != nil {
		return a, err
	}
	id, err := dst.InitStorage(ctx, true)
	if err != nil {
		return a, fmt.Errorf("secondary initialisation failed, key retained in %s: %w", dst.Key, err)
	}
	if err = dst.SetEncryption(ctx, encrypt); err != nil {
		return a, fmt.Errorf("secondary created, but its encryption could not be set, key retained in %s: %w", dst.Key, err)
	}
	if a.RepositoryIDs == nil {
		a.RepositoryIDs = map[string]string{}
	}
	a.RepositoryIDs[cp.KeyID] = id
	return a, system.WriteJSON(filepath.Join(system.ConfigDir, a.Name+".json"), a)
}
