package database

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
)

// What a job says when its backup is saved without all databases.
var (
	Incomplete = errors.New("The backup is saved, but a database in it is not complete. Repair its damaged table or remove its broken view in phpMyAdmin, then make a new backup.")
	Unlisted   = errors.New("The backup is saved, but cPanel could not name the databases of this account. They may be missing. Check the database server, then make a new backup.")
)

// Rescue makes up for databases that cPanel's packager left out. One damaged
// table or broken view is enough for that, and the packager still reports
// success. It returns the databases that could not be read completely, with
// Incomplete or Unlisted.
func Rescue(ctx context.Context, a account.Account, dir string, item plan.BackupPlan) (incomplete []string, warning error) {
	for _, e := range plan.DatabaseEngines {
		if item.ID != "" && !item.Scope.Has("account") && !item.Scope.Has(string(e)) {
			continue
		}
		names, err := expected(ctx, a, item.Scope, e)
		if err != nil {
			// Most servers have no PostgreSQL, and some plans no databases.
			if e == plan.MySQLEngine && a.HasFeature(ctx, "mysql") {
				a.Unread("databases", err)
				warning = Unlisted
			}
			continue
		}
		for _, name := range names {
			if saved(dir, e, name) {
				continue
			}
			whole := false
			if e == plan.MySQLEngine {
				if whole, err = export(ctx, filepath.Join(dir, "mysql"), name); err != nil {
					log.Printf("%s: cannot export the database %s: %v", a.Name, name, err)
				}
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if !whole {
				incomplete = append(incomplete, name)
				warning = Incomplete
			}
		}
	}
	return incomplete, warning
}

func expected(ctx context.Context, a account.Account, s plan.CaptureScope, e plan.DatabaseEngine) ([]string, error) {
	if f := s.DumpSelection(e); f != nil {
		return f.Selected, nil
	}
	rows, err := a.Databases(ctx, e)
	names := make([]string, 0, len(rows))
	for _, db := range rows {
		names = append(names, db.Name)
	}
	return names, err
}

// saved tells whether the packager finished the file of a database.
func saved(dir string, e plan.DatabaseEngine, name string) bool {
	for _, root := range e.Roots() {
		files, _ := os.ReadDir(filepath.Join(dir, root))
		for _, f := range files {
			if e.DumpName(root+"/"+f.Name()) != name {
				continue
			}
			st, err := f.Info()
			if err == nil && st.Mode().IsRegular() && st.Size() > 0 && !stopsEarly(filepath.Join(dir, root, f.Name())) {
				return true
			}
		}
	}
	return false
}

// stopsEarly looks only at the start and the end of the file.
func stopsEarly(file string) bool {
	if !strings.HasSuffix(file, ".sql") {
		return false
	}
	f, err := os.Open(file)
	if err != nil {
		return true
	}
	defer f.Close()
	at, err := ending(f)
	return err != nil || at < 0
}

// ending is where the last line begins that says that an export is done, or -1
// without it. A file that names no program says nothing about its end.
func ending(f *os.File) (int64, error) {
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	n := min(st.Size(), 1024)
	head, tail := make([]byte, n), make([]byte, n)
	if _, err = f.ReadAt(head, 0); err != nil {
		return 0, err
	}
	if _, err = f.ReadAt(tail, st.Size()-n); err != nil {
		return 0, err
	}
	if !dumpName.Match(head) {
		return st.Size(), nil
	}
	if i := bytes.LastIndex(tail, dumpDone); i >= 0 {
		return st.Size() - n + int64(i), nil
	}
	return -1, nil
}

var leftover = regexp.MustCompile(`^\.[0-9e-]+$`)

// export writes a database as cPanel does, but keeps what the server can read
// when a part of it is damaged. Then the last line goes, so that a restore knows
// it too.
func export(ctx context.Context, dir, name string) (whole bool, err error) {
	if !plan.MySQLEngine.ValidName(name) {
		return false, refuse.Invalid
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return false, err
	}
	file := filepath.Join(dir, name+".sql")
	problem := exportTo(ctx, file, "--complete-insert", "--routines", "--events", "--triggers", "--", name)
	f, err := os.OpenFile(file, os.O_RDWR|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return false, errors.Join(problem, err)
	}
	defer f.Close()
	at, err := ending(f)
	if err != nil {
		return false, errors.Join(problem, err, os.Remove(file))
	}
	if problem != nil && at >= 0 {
		if err = f.Truncate(at); err != nil {
			return false, errors.Join(problem, err, os.Remove(file))
		}
	}
	// The packager also stopped before it noted the character set.
	create := filepath.Join(dir, name+".create")
	if _, err = os.Lstat(create); errors.Is(err, os.ErrNotExist) {
		_ = exportTo(ctx, create, "--skip-triggers", "--no-data", "--no-create-info", "--databases", "--", name)
	}
	files, err := os.ReadDir(dir)
	for _, f := range files {
		if rest, ok := strings.CutPrefix(f.Name(), name+".sql"); ok && leftover.MatchString(rest) {
			err = errors.Join(err, os.Remove(filepath.Join(dir, f.Name())))
		}
	}
	return problem == nil && at >= 0, errors.Join(problem, err)
}

func exportTo(ctx context.Context, file string, args ...string) error {
	cmd, err := mysqlProgram(ctx, true)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	var said lastWords
	cmd.Args = append(append(cmd.Args, "--force", "--quote-names", "--quick", "--single-transaction", "--default-character-set=utf8mb4", "--max-allowed-packet=1G"), args...)
	cmd.Stdout, cmd.Stderr = f, &said
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: %s", err, bytes.Join(bytes.Fields(said.text), []byte(" ")))
	}
	return f.Close()
}
