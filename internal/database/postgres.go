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

// pg_restore reads a database archive, never a shell or psql script. Run
// it as the enrolled account with no inherited PG settings or root login.
func pgClient(ctx context.Context, a account.Account, tool, db string, in io.Reader, out io.Writer, args ...string) error {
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
	cmd.Stdin, cmd.Stdout = in, out
	system.Isolate(cmd)
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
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

func PGArchive(ctx context.Context, a account.Account, j *job.Job, f *os.File, db string) error {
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
	args := []string{"--format=tar"}
	if db == "" {
		args = append(args, "--list")
	} else {
		args = append(args, "--no-owner", "--no-acl", "--no-tablespaces", "--no-publications", "--no-subscriptions", "--no-security-labels", "--single-transaction", "--exit-on-error")
	}
	return pgClient(ctx, a, "pg_restore", db, in, nil, args...)
}
