package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
)

func requireAbsent(name string) error {
	if !username.MatchString(name) || name == "root" {
		return invalid
	}
	_, err := user.Lookup(name)
	var unknown user.UnknownUserError
	if !errors.As(err, &unknown) {
		return errors.New("account exists or lookup failed")
	}
	if _, err = os.Lstat("/var/cpanel/users/" + name); !errors.Is(err, os.ErrNotExist) {
		return errors.New("cPanel account exists or metadata is unavailable")
	}
	return nil
}

// Offline recovery only. No overwrite, force, reseller or unrestricted flags.
// A cPanel exit status alone is not evidence that every component was restored.
func (r Repository) restoreMissing(ctx context.Context, id, accepted string) error {
	if !digest.MatchString(id) {
		return invalid
	}
	if err := requireAbsent(r.Name); err != nil {
		return err
	}
	if err := r.checkOfflineConditions(id, accepted, true); err != nil {
		return err
	}
	points, err := r.snapshots(ctx)
	if err != nil {
		return err
	}
	pt, ok := findPoint(points, id)
	if !ok {
		return missing
	}
	if !fullPackage(pt) {
		return errors.New("full account restore requires a complete account snapshot")
	}
	dest, err := r.stageAccount(ctx, pt, token())
	if err != nil {
		return err
	}
	fmt.Println("Verified recovery package:", dest)
	if err = requireAbsent(r.Name); err != nil {
		return err
	}
	if err = r.checkOfflineConditions(id, accepted, false); err != nil {
		return err
	}
	return r.offlineRestore(ctx, id, func() (Identity, error) {
		if err := requireAbsent(r.Name); err != nil {
			return Identity{}, err
		}
		if err := r.checkOfflineConditions(id, accepted, false); err != nil {
			return Identity{}, err
		}
		lock, err := acquire("restorepkg.lock")
		if err != nil {
			return Identity{}, err
		}
		defer lock.Close()
		who, err := restorePackage(ctx, r.Name, dest)
		if err != nil {
			return Identity{}, err
		}
		fmt.Println("Account exists. Review the cPanel transfer report for skipped components before accepting recovery.")
		return who, nil
	})
}

// The CLI and WHM use the same fixed cPanel entry point and arguments.
// There is no overwrite, shell or reseller option exposed to the caller.
func restorePackage(ctx context.Context, name, dest string) (Identity, error) {
	if err := requireAbsent(name); err != nil {
		return Identity{}, err
	}
	cmd := exec.CommandContext(ctx, "/usr/local/cpanel/scripts/restorepkg", "--restricted", dest)
	cmd.Env = []string{"PATH=/usr/local/cpanel/bin:/usr/local/sbin:/usr/sbin:/usr/bin:/bin", "HOME=/root", "LANG=C"}
	isolate(cmd)
	if err := cmd.Run(); err != nil {
		return Identity{}, fmt.Errorf("restorepkg failed (%w), check cPanel transfer logs", err)
	}
	who, _, err := identify(name)
	if err != nil {
		return Identity{}, errors.New("cPanel account could not be verified after restorepkg")
	}

	return who, nil
}

// A separate password and repository are required to recover account keys
// after losing the host. Import is explicit and always starts on hold.
func vaultRepository(repo, key string) (Repository, error) {
	var r Repository
	if !validRepo(repo) || !filepath.IsAbs(key) {
		return r, invalid
	}
	real, err := filepath.EvalSymlinks(key)
	if err != nil {
		return r, err
	}
	if inside(configDir, real) || inside(configDir, repo) || real == schedulePath {
		return r, invalid
	}
	if err = private(key, false); err != nil {
		return r, err
	}
	st, err := os.Stat(key)
	if err != nil || st.Size() < 32 {
		return r, errors.New("recovery password file must contain at least 32 bytes")
	}
	return Repository{Account: Account{ID: "thebackup-config", Repo: repo}, Restic: resticBin, Work: dataDir, Key: key}, nil
}

func vault(ctx context.Context, args []string) error {
	if len(args) == 1 && args[0] == "status" {
		return printVaultStatus()
	}
	if len(args) < 3 {
		return invalid
	}
	action := args[0]
	if (action == "init" || action == "backup" || action == "points") && len(args) != 3 {
		return invalid
	}
	r, err := vaultRepository(args[1], args[2])
	if err != nil {
		return err
	}
	switch action {
	case "schedule":
		if len(args) != 4 {
			return invalid
		}
		return scheduleVault(ctx, r, args[3])
	case "init":
		return r.run(ctx, dataDir, nil, "init")
	case "backup":
		return r.backupVault(ctx)
	case "inspect":
		if len(args) != 4 {
			return invalid
		}
		return r.useVault(ctx, args[3], false)
	case "import":
		if len(args) != 5 || args[4] != "--confirm-empty-host" {
			return invalid
		}
		return r.useVault(ctx, args[3], true)
	case "points":
		pts, err := r.snapshots(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(pts)
	case "recover":
		if len(args) != 4 {
			return invalid
		}
		dest, err := r.restoreTree(ctx, args[3], "configuration", false)
		if err != nil {
			return err
		}
		fmt.Println(dest)
		return nil
	}
	return invalid
}
