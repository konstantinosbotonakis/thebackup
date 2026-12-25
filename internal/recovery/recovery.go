// Package recovery saves the settings of the service and brings them back on a
// new server.
package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"thebackup/internal/account"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// Keep the original root-only history on this host. A fresh account must
// never inherit its predecessor's downloads, queue entries or undo rights.
func preserveAccountState(path, snapshot, expected string) error {
	if !system.Digest.MatchString(snapshot) || !system.Digest.MatchString(expected) {
		return system.Occupied
	}
	sum, err := account.FileDigest(path)
	if err != nil || sum != expected {
		return system.Occupied
	}
	before := filepath.Join(filepath.Dir(path), "before-"+snapshot)
	if err = os.Link(path, before); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		old, e := os.Lstat(before)
		current, c := os.Lstat(path)
		if e != nil || c != nil || !os.SameFile(old, current) {
			return system.Occupied
		}
	}
	return system.SyncDir(filepath.Dir(path))
}

// The CLI and WHM use the same fixed cPanel entry point and arguments.
// There is no overwrite, shell or reseller option exposed to the caller.
func RestorePackage(ctx context.Context, name, dest string) (account.Identity, error) {
	if err := account.RequireAbsent(name); err != nil {
		return account.Identity{}, err
	}
	cmd := exec.CommandContext(ctx, "/usr/local/cpanel/scripts/restorepkg", "--restricted", dest)
	cmd.Env = []string{"PATH=/usr/local/cpanel/bin:/usr/local/sbin:/usr/sbin:/usr/bin:/bin", "HOME=/root", "LANG=C"}
	system.Isolate(cmd)
	if err := cmd.Run(); err != nil {
		return account.Identity{}, fmt.Errorf("restorepkg failed (%w), check cPanel transfer logs", err)
	}
	who, _, err := account.Identify(name)
	if err != nil {
		return account.Identity{}, errors.New("cPanel account could not be verified after restorepkg")
	}

	return who, nil
}

// A separate password and repository are required to recover account keys
// after losing the host. Import is explicit and always starts on hold.
func vaultRepository(repo, key string) (storage.Repository, error) {
	var r storage.Repository
	if !system.ValidRepo(repo) || !filepath.IsAbs(key) {
		return r, refuse.Invalid
	}
	real, err := filepath.EvalSymlinks(key)
	if err != nil {
		return r, err
	}
	if system.Inside(system.ConfigDir, real) || system.Inside(system.ConfigDir, repo) || real == SchedulePath {
		return r, refuse.Invalid
	}
	if err = system.Private(key, false); err != nil {
		return r, err
	}
	st, err := os.Stat(key)
	if err != nil || st.Size() < 32 {
		return r, errors.New("recovery password file must contain at least 32 bytes")
	}
	return storage.Repository{Account: account.Account{ID: "thebackup-config", Repo: repo}, Restic: system.ResticBin, Work: system.DataDir, Key: key}, nil
}

func Vault(ctx context.Context, args []string) error {
	if len(args) == 1 && args[0] == "status" {
		return printVaultStatus()
	}
	if len(args) < 3 {
		return refuse.Invalid
	}
	action := args[0]
	if (action == "init" || action == "backup" || action == "points") && len(args) != 3 {
		return refuse.Invalid
	}
	r, err := vaultRepository(args[1], args[2])
	if err != nil {
		return err
	}
	switch action {
	case "schedule":
		if len(args) != 4 {
			return refuse.Invalid
		}
		return scheduleVault(ctx, r, args[3])
	case "init":
		return r.Run(ctx, system.DataDir, nil, "init")
	case "backup":
		lock, err := waitLock(ctx, "vault.lock")
		if err != nil {
			return err
		}
		defer lock.Close()
		return backupVault(ctx, r)
	case "inspect":
		if len(args) != 4 {
			return refuse.Invalid
		}
		return useVault(ctx, r, args[3], false)
	case "import":
		if len(args) != 5 || args[4] != "--confirm-empty-host" {
			return refuse.Invalid
		}
		return useVault(ctx, r, args[3], true)
	case "points":
		pts, err := r.Snapshots(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(pts)
	case "recover":
		if len(args) != 4 {
			return refuse.Invalid
		}
		dest, err := r.RestoreTree(ctx, args[3], "configuration", false)
		if err != nil {
			return err
		}
		fmt.Println(dest)
		return nil
	}
	return refuse.Invalid
}
