package capture

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"thebackup/internal/database"
	"thebackup/internal/ftp"
	"thebackup/internal/mail"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// Capture saves one backup. The report names databases that are not complete.
func Capture(ctx context.Context, r storage.Repository, p plan.BackupPlan, runID string, check func() error, report func([]string, error) error) error {
	if r.Directory != "" {
		if err := system.CheckDirectory(r.Directory, r.Repo); err != nil {
			return err
		}
		return r.StoreRun(ctx, r.Directory, "directory", p, runID)
	}
	if err := check(); err != nil {
		return err
	}
	var err error
	p.Scope, err = r.ResolveDatabases(ctx, p.Scope, false)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(r.Work, "capture-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	cmd := exec.CommandContext(ctx, "/usr/local/cpanel/scripts/pkgacct", pkgacctArgs(p.Scope, r.Name, tmp)...)
	system.Isolate(cmd)
	cmd.Env = []string{"PATH=/usr/local/cpanel/bin:/usr/local/sbin:/usr/sbin:/usr/bin:/bin", "HOME=/root", "LANG=C"}
	if err = cmd.Run(); err != nil {
		return fmt.Errorf("pkgacct failed (%w)", err)
	}
	dir := filepath.Join(tmp, "cpmove-"+r.Name)
	if err = system.Private(tmp, true); err != nil {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() {
		return errors.New("pkgacct did not produce a directory")
	}
	if err = check(); err != nil {
		return err
	}
	if p.ID == "" || p.Scope.Has("account") {
		if st, e := os.Lstat(filepath.Join(dir, "homedir")); e != nil || !st.IsDir() {
			return errors.New("missing account home in package")
		}
	}
	if p.Scope.ExcludeJunk {
		if p.ID == "" || !p.Scope.Valid(false) {
			return refuse.Invalid
		}
		if err = mail.FilterMail(ctx, r, tmp, dir); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, refuse.LowSpace) {
				return refuse.LowSpace
			}
			return mail.FilterFailed
		}
	}
	if err = stageSSL(p.Scope, dir); err != nil {
		return err
	}
	names, warning := database.Rescue(ctx, r.Account, dir, p)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err = report(names, warning); err != nil {
		return err
	}
	if err = mail.StageMailboxes(ctx, r, dir, p); err != nil {
		return err
	}
	if err = mail.StageMailRules(ctx, r, dir, p); err != nil {
		return err
	}
	if err = mail.StageForwarders(ctx, r, dir, p); err != nil {
		return err
	}
	if err = database.StageDBUsers(ctx, r, dir, p); err != nil {
		return err
	}
	if err = ftp.StageFTP(ctx, r, dir, p); err != nil {
		return err
	}
	if p.Scope.IncludesDumps() {
		after, err := r.ResolveDatabases(ctx, p.Scope, false)
		if err != nil {
			return err
		}
		if !p.Scope.EqualSelection(after) {
			return plan.DatabaseChanged
		}
		p.Scope = after
	}
	return r.StoreChecked(ctx, dir, "account", p, runID, check)
}
