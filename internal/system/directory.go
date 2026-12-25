package system

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"thebackup/internal/refuse"
)

func Inside(dir, p string) bool {
	return dir == p || strings.HasPrefix(p, dir+"/")
}

func ValidDirectory(dir, repo string) error {
	if !filepath.IsAbs(dir) || dir == "/" || filepath.Clean(dir) != dir || !ValidRepo(repo) {
		return refuse.Invalid
	}
	for _, reserved := range []string{DataDir, ConfigDir, "/proc", "/sys", "/dev", "/run"} {
		if Inside(reserved, dir) || Inside(dir, reserved) {
			return refuse.Invalid
		}
	}
	if filepath.IsAbs(repo) && (Inside(dir, repo) || Inside(repo, dir)) {
		return refuse.Invalid
	}
	return nil
}

// Server jobs only accept trusted, root-controlled trees. Do not let a
// changed symlink or an unprivileged parent redirect an enrolled path.
func CheckDirectory(dir, repo string) error {
	if err := ValidDirectory(dir, repo); err != nil {
		return err
	}
	for p := dir; p != "/"; p = filepath.Dir(p) {
		st, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if !st.IsDir() || st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != 0 {
			return refuse.Denied
		}
	}
	return nil
}
