package database

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

var PostgresUnavailable = errors.New("PostgreSQL requires local tools and a restricted account login through the server socket")
var PostgresImportFailed = errors.New("PostgreSQL could not restore and verify the database copy")
var PostgresExtension = errors.New("The backup needs a PostgreSQL extension that only the server administrator can add.")

var (
	pgExtension = regexp.MustCompile(`permission denied to create extension|extension control file|extension "[^"]*" is not available`)
	// PostgreSQL 10 and older save these with every database. A new database has
	// them already, and only a superuser may create them again.
	pgBuiltIn = regexp.MustCompile(`(?m)^\d+; \d+ \d+ (COMMENT - EXTENSION .*|SCHEMA - public \S*|COMMENT - SCHEMA public \S*)\n`)
)

func postgresSocket() (string, error) {
	owner, err := user.Lookup("postgres")
	if err != nil || owner.Uid == "0" {
		return "", PostgresUnavailable
	}
	for _, base := range []string{"/run/postgresql", "/var/run/postgresql"} {
		st, err := os.Lstat(filepath.Join(base, ".s.PGSQL.5432"))
		if err == nil && st.Mode()&os.ModeSocket != 0 && strconv.FormatUint(uint64(st.Sys().(*syscall.Stat_t).Uid), 10) == owner.Uid {
			return base, nil
		}
	}
	return "", PostgresUnavailable
}

func pgClient(ctx context.Context, a account.Account, tool, db string, in io.Reader, out io.Writer, args ...string) error {
	return pgClientFile(ctx, a, tool, db, in, out, nil, args...)
}

// pg_restore reads a database archive, never a shell or psql script. Run
// it as the enrolled account with no inherited PG settings or root login.
// The program finds the extra file as /proc/self/fd/3.
func pgClientFile(ctx context.Context, a account.Account, tool, db string, in io.Reader, out io.Writer, extra []byte, args ...string) error {
	who, _, err := account.Identify(a.Name)
	if err != nil || who != a.Identity || who.UID == 0 || who.GID == 0 {
		return refuse.Denied
	}
	socket, err := postgresSocket()
	if err != nil {
		return err
	}
	path := "/usr/bin/" + tool
	if _, err = os.Stat(path); os.IsNotExist(err) {
		path = "/usr/local/bin/" + tool
	}
	if db != "" {
		args = append(args, "--no-password", "--host="+socket, "--port=5432", "--username="+a.Name, "--dbname="+db)
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = "/"
	cmd.Env = []string{"LANG=C", "HOME=/nonexistent", "PGPASSFILE=/dev/null", "PGCONNECT_TIMEOUT=8", "PGAPPNAME=thebackup"}
	if tool == "psql" {
		cmd.Env = append(cmd.Env, "PGOPTIONS=-c search_path=pg_catalog")
	}
	cmd.SysProcAttr = system.AccountProcess(&syscall.Credential{Uid: a.UID, Gid: a.GID, Groups: []uint32{}})
	var said lastWords
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, &said
	if extra != nil {
		rd, wr, err := os.Pipe()
		if err != nil {
			return err
		}
		defer rd.Close()
		if err = rd.Chown(int(a.UID), int(a.GID)); err != nil {
			wr.Close()
			return err
		}
		cmd.ExtraFiles = []*os.File{rd}
		go func() {
			defer wr.Close()
			_, _ = wr.Write(extra)
		}()
	}
	system.Isolate(cmd)
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if pgExtension.Match(said.text) {
			return PostgresExtension
		}
		return PostgresImportFailed
	}
	return nil
}

func PGCount(ctx context.Context, a account.Account, db string) (int, error) {
	const query = `SELECT count(*) FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
 WHERE c.relkind IN ('r','p') AND pg_catalog.left(n.nspname,3) <> 'pg_' AND n.nspname <> 'information_schema'
 HAVING current_user=session_user AND pg_catalog.pg_get_userbyid((SELECT datdba FROM pg_catalog.pg_database WHERE datname=current_database()))=session_user
 AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE pg_catalog.pg_has_role(oid,'MEMBER')
 AND (rolsuper OR rolcreaterole OR rolcreatedb OR rolreplication OR rolbypassrls OR (pg_catalog.left(rolname,3) = 'pg_' AND rolname!='pg_database_owner')));`
	var buf system.Bounded
	if err := pgClient(ctx, a, "psql", db, nil, &buf, "-X", "-At", "--set=ON_ERROR_STOP=1", "--command="+query); err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(buf.String()))
	if err != nil || n < 0 {
		return 0, PostgresUnavailable
	}
	return n, nil
}

// PGContents checks the archive and lists what it holds.
func PGContents(ctx context.Context, a account.Account, j *job.Job, f *os.File) ([]byte, error) {
	var list system.Bounded
	err := pgArchive(ctx, a, j, f, "", &list, nil, "--list")
	return list.Bytes(), err
}

func PGRestore(ctx context.Context, a account.Account, j *job.Job, f *os.File, db string, contents []byte) error {
	args := []string{"--no-owner", "--no-acl", "--no-tablespaces", "--no-publications", "--no-subscriptions", "--no-security-labels", "--single-transaction", "--exit-on-error"}
	wanted := pgBuiltIn.ReplaceAll(contents, nil)
	if len(wanted) == len(contents) {
		wanted = nil
	} else {
		args = append(args, "--use-list=/proc/self/fd/3")
	}
	return pgArchive(ctx, a, j, f, db, nil, wanted, args...)
}

func pgArchive(ctx context.Context, a account.Account, j *job.Job, f *os.File, db string, out io.Writer, list []byte, args ...string) error {
	if _, err := f.Seek(0, 0); err != nil {
		return err
	}
	var in io.Reader = f
	if strings.HasSuffix(j.Path, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return plan.DatabaseDumpMissing
		}
		defer gz.Close()
		in = gz
	}
	guard := spaceReader{in: in}
	if db != "" {
		guard.dir = pgDataDir(ctx)
	}
	err := pgClientFile(ctx, a, "pg_restore", db, &guard, out, list, append(args, "--format=tar")...)
	if guard.err != nil {
		return guard.err
	}
	return err
}

// pgDataDir is empty when the server does not store its data on this machine.
func pgDataDir(ctx context.Context) string {
	var out system.Bounded
	if pgMaintenance(ctx, "SHOW data_directory;", &out) != nil {
		return ""
	}
	dir := strings.TrimSpace(out.String())
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return ""
	}
	return dir
}
