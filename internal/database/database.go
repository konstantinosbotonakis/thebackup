// Package database restores and replaces MySQL, MariaDB and PostgreSQL
// databases and their users.
package database

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func Name(p string) string {
	return plan.MySQLEngine.DumpName(p)
}

func DumpEngine(p string) plan.DatabaseEngine {
	for _, engine := range plan.DatabaseEngines {
		if engine.DumpName(p) != "" {
			return engine
		}
	}
	return ""
}

// Only expose database payloads, never the grants, users or control files
// that may also be present in a cpmove package.
func DumpList(ctx context.Context, r storage.Repository, id string, engine plan.DatabaseEngine) ([]storage.Node, error) {
	var dumps []storage.Node
	for _, root := range engine.Roots() {
		_, entries, err := r.Browse(ctx, id, root)
		if errors.Is(err, refuse.Missing) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, n := range entries {
			if n.Type == "file" && n.Size > 0 && engine.DumpName(strings.TrimPrefix(n.Path, "/")) != "" {
				dumps = append(dumps, n)
			}
		}
	}
	return dumps, nil
}

type MySQLLimits struct {
	Prefix   string `json:"prefix"`
	User     int    `json:"max_username_length"`
	Database int    `json:"max_database_name_length"`
}

func (l MySQLLimits) Names(who string) (string, string, error) {
	prefix := l.Prefix
	if prefix == "" {
		prefix = who + "_"
	}
	if !account.DBPrefix.MatchString(prefix) || !strings.HasPrefix(who, strings.TrimSuffix(prefix, "_")) || len(prefix)+14 > l.Database || l.User < len(prefix)+7 {
		return "", "", refuse.Denied
	}
	return prefix + "tb" + system.Token()[:12], prefix + "t" + system.Token()[:min(14, l.User-len(prefix)-1)], nil
}

func MySQLAPI(ctx context.Context, a account.Account, fn string, params map[string]string, out any) error {
	return a.UAPI(ctx, "Mysql", fn, params, out)
}

// The import process has no root identity, option files from the account,
// network fallback or access to a general-purpose database login.
type Importer struct {
	User, Password, DB string
	UID, Gid           uint32
}

func (c Importer) client(ctx context.Context, in io.Reader, out io.Writer) error {
	if c.UID == 0 || c.Gid == 0 {
		return refuse.Denied
	}
	rd, wr, err := os.Pipe()
	if err != nil {
		return err
	}
	defer rd.Close()
	if err = rd.Chown(int(c.UID), int(c.Gid)); err != nil {
		wr.Close()
		return err
	}
	// This option file fits in an empty pipe. The child receives only the read end.
	_, err = fmt.Fprintf(wr, "[client]\nuser=%s\npassword=%s\n", c.User, c.Password)
	if closeErr := wr.Close(); err != nil || closeErr != nil {
		return errors.New("database credential transfer failed")
	}
	path := "/usr/bin/mysql"
	if _, err := os.Stat("/usr/bin/mariadb"); err == nil {
		path = "/usr/bin/mariadb"
	}
	var socket string
	for _, p := range []string{"/var/lib/mysql/mysql.sock", "/run/mysqld/mysqld.sock", "/run/mariadb/mariadb.sock"} {
		if st, e := os.Stat(p); e == nil && st.Mode()&os.ModeSocket != 0 {
			socket = p
			break
		}
	}
	if socket == "" {
		return errors.New("local database socket unavailable")
	}
	cmd := exec.CommandContext(ctx, path, "--defaults-file=/proc/self/fd/3", "--protocol=SOCKET", "--socket="+socket, "--binary-mode", "--batch", "--skip-column-names", "--local-infile=0", "--skip-reconnect", "--database="+c.DB)
	cmd.Dir = "/"
	cmd.Env = []string{"LANG=C", "HOME=/nonexistent", "MYSQL_HISTFILE=/dev/null"}
	cmd.SysProcAttr = system.AccountProcess(&syscall.Credential{Uid: c.UID, Gid: c.Gid, Groups: []uint32{}})
	cmd.ExtraFiles = []*os.File{rd}
	var said lastWords
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, &said
	system.Isolate(cmd)
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return explainMySQL(said.text)
	}
	return nil
}

// load feeds the dump to the client while the disk of the server has room.
func (c Importer) load(ctx context.Context, in io.Reader, dir string) error {
	guard := spaceReader{in: in, dir: dir}
	err := c.client(ctx, &guard, nil)
	if guard.err != nil {
		return guard.err
	}
	return err
}

// dataDir is where the server stores its data, or empty when that is not a
// directory of this machine.
func (c Importer) dataDir(ctx context.Context) string {
	var out system.Bounded
	if c.client(ctx, strings.NewReader("SELECT @@datadir;\n"), &out) != nil {
		return ""
	}
	dir := strings.TrimSpace(out.String())
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return ""
	}
	return dir
}

func (c Importer) Restore(ctx context.Context, in io.Reader, compressed bool) (int, error) {
	if compressed {
		gz, err := gzip.NewReader(in)
		if err != nil {
			return 0, errors.New("invalid compressed SQL dump")
		}
		defer gz.Close()
		in = gz
	}
	dump := dumpReader{in: in}
	err := c.load(ctx, &dump, c.dataDir(ctx))
	if ctx.Err() == nil && dump.cut() {
		return 0, ImportCut
	}
	if err != nil {
		return 0, err
	}
	var count system.Bounded
	if err := c.client(ctx, strings.NewReader("SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA=DATABASE() AND TABLE_TYPE='BASE TABLE';\n"), &count); err != nil {
		return 0, err
	}
	tables, err := strconv.Atoi(strings.TrimSpace(count.String()))
	if err != nil || tables < 1 {
		return 0, errors.New("no restored tables found")
	}
	return tables, nil
}

func Exists(ctx context.Context, a account.Account, name string) (bool, error) {
	type schema struct{ Database string }
	var databases []schema
	if err := MySQLAPI(ctx, a, "list_databases", nil, &databases); err != nil {
		return false, err
	}
	return slices.ContainsFunc(databases, func(db schema) bool { return db.Database == name }), nil
}

// Confirm the account still owns the login and no other database uses
// it before removing a credential left over after an interrupted import.
func Revoke(ctx context.Context, a account.Account, j *job.Job, password string) error {
	if j.CleanupUser == "" {
		return nil
	}
	var users []struct {
		User      string
		Databases []string
	}
	if err := MySQLAPI(context.WithoutCancel(ctx), a, "list_users", nil, &users); err != nil {
		return err
	}
	for _, u := range users {
		if u.User != j.CleanupUser {
			continue
		}
		if len(u.Databases) > 1 || len(u.Databases) == 1 && u.Databases[0] != j.Result {
			return refuse.Denied
		}
		if len(u.Databases) == 1 && (j.State == "Interrupted" || ctx.Err() != nil) {
			// A client exit or DROP USER alone does not stop a running statement.
			// Reconnect as this temporary user, which can only kill its own sessions.
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
			defer cancel()
			if password == "" {
				password = "Tb8!" + system.Token()[:32]
				if err := MySQLAPI(cleanup, a, "set_password", map[string]string{"user": u.User, "password": password}, nil); err != nil {
					return err
				}
			}
			c := Importer{u.User, password, j.Result, a.UID, a.GID}
			if err := c.disconnect(cleanup); err != nil {
				return err
			}
		}
		if err := MySQLAPI(context.WithoutCancel(ctx), a, "delete_user", map[string]string{"name": u.User}, nil); err != nil {
			return err
		}
		break
	}
	j.CleanupUser = ""
	return nil
}

func (c Importer) disconnect(ctx context.Context) error {
	const query = "SELECT ID FROM information_schema.PROCESSLIST WHERE USER=SUBSTRING_INDEX(CURRENT_USER(),'@',1) AND ID<>CONNECTION_ID();\n"
	for {
		var out system.Bounded
		if err := c.client(ctx, strings.NewReader(query), &out); err != nil {
			return err
		}
		ids := strings.Fields(out.String())
		if len(ids) == 0 {
			return nil
		}
		for _, id := range ids {
			n, err := strconv.ParseUint(id, 10, 64)
			if err != nil || n == 0 {
				return refuse.Invalid
			}
			// A concurrent disconnect can remove the identifier. The next
			// inspection confirms whether anything is still running.
			_ = c.client(ctx, strings.NewReader(fmt.Sprintf("KILL CONNECTION %d;\n", n)), nil)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

var Limit = errors.New("The hosting plan allows no more databases, and a restore needs one more. Delete a database you no longer need or ask for a higher limit, then try again.")

// CheckDatabaseLimit explains a refused database. cPanel words its own answer
// in the language of the account, so ask for the numbers instead.
func CheckDatabaseLimit(ctx context.Context, a account.Account, item string, refused error) error {
	var rows []struct {
		Maxed json.RawMessage `json:"_maxed"`
	}
	if err := a.UAPI(ctx, "StatsBar", "get_stats", map[string]string{"display": item}, &rows); err != nil {
		return errors.Join(refused, err)
	}
	if len(rows) == 1 && strings.Trim(string(rows[0].Maxed), `"`) == "1" {
		return errors.Join(Limit, refused)
	}
	return refused
}
