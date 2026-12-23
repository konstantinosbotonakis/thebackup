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
	"strings"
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
func (r Repository) restoreMissing(ctx context.Context, id string) error {
	if err := requireAbsent(r.Name); err != nil {
		return err
	}
	dest, err := r.restoreTree(ctx, id, "cpmove-"+r.Name, true)
	if err != nil {
		return err
	}
	fmt.Println("Verified recovery package:", dest)
	if err = requireAbsent(r.Name); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "/usr/local/cpanel/scripts/restorepkg", "--restricted", dest)
	cmd.Env = []string{"PATH=/usr/local/cpanel/bin:/usr/local/sbin:/usr/sbin:/usr/bin:/bin", "HOME=/root", "LANG=C"}
	if err = cmd.Run(); err != nil {
		return fmt.Errorf("restorepkg failed (%w), check cPanel transfer logs", err)
	}
	if _, _, err = identify(r.Name); err != nil {
		return errors.New("cPanel account could not be verified after restorepkg")
	}
	fmt.Println("Account exists. Review the cPanel transfer report for skipped components before accepting recovery.")
	return nil
}

// A separate password and repository are required to recover account keys
// after losing the host. This command never imports recovered settings.
func vault(ctx context.Context, args []string) error {
	if len(args) < 3 {
		return invalid
	}
	action, repo, key := args[0], args[1], args[2]
	if !validRepo(repo) || !filepath.IsAbs(key) {
		return invalid
	}
	real, err := filepath.EvalSymlinks(key)
	if err != nil {
		return err
	}
	if strings.HasPrefix(real, configDir+"/") || strings.HasPrefix(repo, configDir+"/") || repo == configDir {
		return invalid
	}
	if err = private(key, false); err != nil {
		return err
	}
	st, err := os.Stat(key)
	if err != nil || st.Size() < 32 {
		return errors.New("recovery password file must contain at least 32 bytes")
	}
	r := Repository{Account: Account{ID: "thebackup-config", Repo: repo}, Restic: resticBin, Work: dataDir, Key: key}
	switch action {
	case "init":
		return r.run(ctx, dataDir, nil, "init")
	case "backup":
		if err = r.store(ctx, configDir, "configuration"); err != nil {
			return err
		}
		return r.run(ctx, dataDir, nil, "check", "--read-data")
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
