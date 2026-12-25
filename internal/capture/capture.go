// Package capture collects everything that belongs to one backup.
package capture

import (
	"errors"
	"os"
	"path/filepath"

	"thebackup/internal/plan"
	"thebackup/internal/storage"
)

func pkgacctArgs(s plan.CaptureScope, name, dir string) []string {
	args := []string{"--incremental"}
	if s.IncludesDumps() {
		args = append(args, "--dbbackup=all")
	}
	if len(s.Parts) > 0 && !s.Has("account") {
		if !s.Has("home") && !s.Has("mail") && !s.Has("ssl") {
			args = append(args, "--skiphomedir")
		} else if !s.Has("home") {
			args = append(args, "--skippublichtml")
		}
		for _, opt := range [][2]string{{"mail", "--skipmail"}, {"mysql", "--skipmysql"}, {"postgres", "--skippgsql"}, {"dns", "--skipdnszones"}, {"cron", "--skipcron"}, {"ftp", "--skipftpusers"}, {"ssl", "--skipssl"}} {
			if !s.Has(opt[0]) {
				args = append(args, opt[1])
			}
		}
	}
	return append(args, name, dir)
}

// Some pkgacct versions put the SSL store only in homedir. In a scoped
// package without home access, keep that store outside the browsable mail
// tree. This runs only inside the private, disposable pkgacct staging area.
func stageSSL(s plan.CaptureScope, root string) error {
	if !s.Has("ssl") || s.Has("home") {
		return nil
	}
	if err := storage.CheckSource(root, "homedir/ssl", false); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	dest := filepath.Join(root, "ssl")
	if _, err := os.Lstat(dest); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(filepath.Join(root, "homedir", "ssl"), dest)
}
