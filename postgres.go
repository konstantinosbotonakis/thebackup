package main

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

var postgresUnavailable = errors.New("PostgreSQL requires local tools and a restricted account login through the server socket")
var postgresImportFailed = errors.New("PostgreSQL could not restore and verify the database copy")

func postgresSocket() (string, error) {
	owner, err := user.Lookup("postgres")
	if err != nil || owner.Uid == "0" {
		return "", postgresUnavailable
	}
	for _, base := range []string{"/run/postgresql", "/var/run/postgresql"} {
		st, err := os.Lstat(filepath.Join(base, ".s.PGSQL.5432"))
		if err == nil && st.Mode()&os.ModeSocket != 0 && strconv.FormatUint(uint64(st.Sys().(*syscall.Stat_t).Uid), 10) == owner.Uid {
			return base, nil
		}
	}
	return "", postgresUnavailable
}

// pg_restore reads a database archive, never a shell or psql script. Run
// it as the enrolled account with no inherited PG settings or root login.
func (a Account) pgClient(ctx context.Context, tool, db string, in io.Reader, out io.Writer, args ...string) error {
	who, _, err := identify(a.Name)
	if err != nil || who != a.Identity || who.UID == 0 || who.GID == 0 {
		return denied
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
	cmd.SysProcAttr = accountProcess(&syscall.Credential{Uid: a.UID, Gid: a.GID, Groups: []uint32{}})
	cmd.Stdin, cmd.Stdout = in, out
	isolate(cmd)
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return postgresImportFailed
	}
	return nil
}

func (a Account) pgCount(ctx context.Context, db string) (int, error) {
	const query = `SELECT count(*) FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
 WHERE c.relkind IN ('r','p') AND pg_catalog.left(n.nspname,3) <> 'pg_' AND n.nspname <> 'information_schema'
 HAVING current_user=session_user AND pg_catalog.pg_get_userbyid((SELECT datdba FROM pg_catalog.pg_database WHERE datname=current_database()))=session_user
 AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE pg_catalog.pg_has_role(oid,'MEMBER')
 AND (rolsuper OR rolcreaterole OR rolcreatedb OR rolreplication OR rolbypassrls OR (pg_catalog.left(rolname,3) = 'pg_' AND rolname!='pg_database_owner')));`
	var buf bounded
	if err := a.pgClient(ctx, "psql", db, nil, &buf, "-X", "-At", "--set=ON_ERROR_STOP=1", "--command="+query); err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(buf.String()))
	if err != nil || n < 0 {
		return 0, postgresUnavailable
	}
	return n, nil
}

func (a Account) pgArchive(ctx context.Context, j *Job, f *os.File, db string) error {
	if _, err := f.Seek(0, 0); err != nil {
		return err
	}
	var in io.Reader = f
	if strings.HasSuffix(j.Path, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return databaseDumpMissing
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
	return a.pgClient(ctx, "pg_restore", db, in, nil, args...)
}

func (t *Tenant) recoverPostgres(ctx context.Context, j *Job, f *os.File) error {
	a := t.repo.Account
	if err := a.pgArchive(ctx, j, f, ""); err != nil {
		return err
	}
	var limits mysqlLimits
	if err := a.uapi(ctx, "Postgresql", "get_restrictions", nil, &limits); err != nil {
		return postgresUnavailable
	}
	prefix := limits.Prefix
	if prefix == "" {
		prefix = a.Name + "_"
	}
	db := prefix + "tb" + token()[:12]
	if !dbPrefix.MatchString(prefix) || !strings.HasPrefix(a.Name, strings.TrimSuffix(prefix, "_")) || len(db) > limits.Database || !postgresEngine.validName(db) {
		return denied
	}
	owned := func() (bool, error) {
		rows, err := a.databases(ctx, postgresEngine)
		return slices.ContainsFunc(rows, func(d databaseInfo) bool { return d.Name == db }), err
	}
	if exists, err := owned(); err != nil || exists {
		return databaseUnavailable
	}
	if j.Grant != "" && !t.liveGrant(*j) {
		return denied
	}
	if err := a.uapi(ctx, "Postgresql", "create_database", map[string]string{"name": db}, nil); err != nil {
		return a.checkDatabaseLimit(ctx, "postgresqldatabases", postgresUnavailable)
	}
	j.Result = db
	if err := t.checkpoint(*j); err != nil {
		return err
	}
	if exists, err := owned(); err != nil || !exists {
		return denied
	}
	if n, err := a.pgCount(ctx, db); err != nil || n != 0 {
		return postgresUnavailable
	}
	if err := a.pgArchive(ctx, j, f, db); err != nil {
		return err
	}
	tables, err := a.pgCount(ctx, db)
	if err != nil || tables < 1 {
		return postgresImportFailed
	}
	j.Tables = tables
	return nil
}
