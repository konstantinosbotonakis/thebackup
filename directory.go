package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func inside(dir, p string) bool {
	return dir == p || strings.HasPrefix(p, dir+"/")
}

func validDirectory(dir, repo string) error {
	if !filepath.IsAbs(dir) || dir == "/" || filepath.Clean(dir) != dir || !validRepo(repo) {
		return invalid
	}
	for _, reserved := range []string{dataDir, configDir, "/proc", "/sys", "/dev", "/run"} {
		if inside(reserved, dir) || inside(dir, reserved) {
			return invalid
		}
	}
	if filepath.IsAbs(repo) && (inside(dir, repo) || inside(repo, dir)) {
		return invalid
	}
	return nil
}

// Server jobs only accept trusted, root-controlled trees. Do not let a
// changed symlink or an unprivileged parent redirect an enrolled path.
func checkDirectory(dir, repo string) error {
	if err := validDirectory(dir, repo); err != nil {
		return err
	}
	for p := dir; p != "/"; p = filepath.Dir(p) {
		st, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if !st.IsDir() || st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != 0 {
			return denied
		}
	}
	return nil
}

func enrolDirectory(ctx context.Context, name, dir, repo string, encrypt bool) error {
	if !username.MatchString(name) || name == "root" {
		return invalid
	}
	if err := checkDirectory(dir, repo); err != nil {
		return err
	}
	return initialise(ctx, Account{Identity: Identity{Name: name}, ID: token(), Directory: dir, Repo: repo, Open: !encrypt})
}
