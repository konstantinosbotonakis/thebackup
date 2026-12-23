package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Only expose database payloads, never the grants, users or control files
// that may also be present in a cpmove package.
var dumpPath = regexp.MustCompile(`^mysql/([a-zA-Z0-9_]{1,64})\.sql(\.gz)?$`)
var dbPrefix = regexp.MustCompile(`^[a-z0-9]{1,16}_$`)

func databaseName(p string) string {
	m := dumpPath.FindStringSubmatch(p)
	if m == nil {
		return ""
	}
	switch strings.ToLower(m[1]) {
	case "mysql", "sys", "information_schema", "performance_schema":
		return ""
	}
	return m[1]
}

func (t *Tenant) databaseAccess(uid uint32, s State) bool {
	return t.repo.Directory == "" && (uid == 0 || uid == t.repo.UID && s.DatabaseRecovery)
}

func (r Repository) dumpList(ctx context.Context, id string) ([]Node, error) {
	_, entries, err := r.browse(ctx, id, "mysql")
	if errors.Is(err, missing) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var dumps []Node
	for _, n := range entries {
		if n.Type == "file" && n.Size > 0 && databaseName(strings.TrimPrefix(n.Path, "/")) != "" {
			dumps = append(dumps, n)
		}
	}
	return dumps, nil
}

type mysqlLimits struct {
	Prefix   string `json:"prefix"`
	User     int    `json:"max_username_length"`
	Database int    `json:"max_database_name_length"`
}

func (l mysqlLimits) names(account string) (string, string, error) {
	prefix := l.Prefix
	if prefix == "" {
		prefix = account + "_"
	}
	if !dbPrefix.MatchString(prefix) || !strings.HasPrefix(account, strings.TrimSuffix(prefix, "_")) || len(prefix)+14 > l.Database || l.User < len(prefix)+7 {
		return "", "", denied
	}
	return prefix + "tb" + token()[:12], prefix + "t" + token()[:min(14, l.User-len(prefix)-1)], nil
}

// Use WHM's stdin JSON interface. UAPI command-line parameters would
// expose the temporary database password in the process list.
func (a Account) mysqlAPI(ctx context.Context, fn string, params map[string]string, out any) error {
	live, _, err := identify(a.Name)
	if err != nil || live != a.Identity {
		return denied
	}
	if params == nil {
		params = map[string]string{}
	}
	params["cpanel.user"] = a.Name
	params["cpanel.module"] = "Mysql"
	params["cpanel.function"] = fn
	payload, err := json.Marshal(params)
	if err != nil {
		return invalid
	}
	defer clear(payload)
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/local/cpanel/bin/whmapi1", "--output=json", "--input=json", "uapi_cpanel")
	cmd.Env = []string{"PATH=/usr/local/cpanel/bin:/usr/sbin:/usr/bin:/bin", "HOME=/root", "LANG=C"}
	cmd.Stdin = bytes.NewReader(payload)
	var b bounded
	cmd.Stdout = &b
	isolate(cmd)
	if err = cmd.Run(); err != nil {
		return fmt.Errorf("WHM Mysql %s unavailable", fn)
	}
	var reply struct {
		Metadata struct{ Result int }
		Data     struct {
			UAPI struct {
				Status int
				Errors []json.RawMessage
				Data   json.RawMessage
			}
		}
	}
	if err = json.Unmarshal(b.Bytes(), &reply); err != nil || reply.Metadata.Result != 1 || reply.Data.UAPI.Status != 1 || len(reply.Data.UAPI.Errors) != 0 {
		return fmt.Errorf("WHM Mysql %s rejected the operation", fn)
	}
	if out != nil {
		if bytes.Equal(reply.Data.UAPI.Data, []byte("null")) {
			return fmt.Errorf("empty WHM Mysql %s result", fn)
		}
		if err = json.Unmarshal(reply.Data.UAPI.Data, out); err != nil {
			return fmt.Errorf("invalid WHM Mysql %s result", fn)
		}
	}
	return nil
}

// The import process has no root identity, option files from the account,
// network fallback or access to a general-purpose database login.
type importer struct {
	user, password, db string
	uid, gid           uint32
}

func (c importer) client(ctx context.Context, in io.Reader, out io.Writer) error {
	if c.uid == 0 || c.gid == 0 {
		return denied
	}
	rd, wr, err := os.Pipe()
	if err != nil {
		return err
	}
	defer rd.Close()
	if err = rd.Chown(int(c.uid), int(c.gid)); err != nil {
		wr.Close()
		return err
	}
	// This option file fits in an empty pipe. The child receives only the read end.
	_, err = fmt.Fprintf(wr, "[client]\nuser=%s\npassword=%s\n", c.user, c.password)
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
	cmd := exec.CommandContext(ctx, path, "--defaults-file=/proc/self/fd/3", "--protocol=SOCKET", "--socket="+socket, "--binary-mode", "--batch", "--skip-column-names", "--local-infile=0", "--skip-reconnect", "--database="+c.db)
	cmd.Dir = "/"
	cmd.Env = []string{"LANG=C", "HOME=/nonexistent", "MYSQL_HISTFILE=/dev/null"}
	cmd.SysProcAttr = databaseProcess(&syscall.Credential{Uid: c.uid, Gid: c.gid, Groups: []uint32{}})
	cmd.ExtraFiles = []*os.File{rd}
	cmd.Stdin = in
	cmd.Stdout = out
	isolate(cmd)
	if err = cmd.Run(); err != nil {
		return errors.New("restricted database client failed")
	}
	return nil
}

func (c importer) restore(ctx context.Context, in io.Reader, compressed bool) (int, error) {
	if compressed {
		gz, err := gzip.NewReader(in)
		if err != nil {
			return 0, errors.New("invalid compressed SQL dump")
		}
		defer gz.Close()
		in = gz
	}
	if err := c.client(ctx, in, nil); err != nil {
		return 0, err
	}
	var count bounded
	if err := c.client(ctx, strings.NewReader("SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA=DATABASE() AND TABLE_TYPE='BASE TABLE';\n"), &count); err != nil {
		return 0, err
	}
	tables, err := strconv.Atoi(strings.TrimSpace(count.String()))
	if err != nil || tables < 1 {
		return 0, errors.New("no restored tables found")
	}
	return tables, nil
}

func (a Account) databaseExists(ctx context.Context, name string) (bool, error) {
	type schema struct{ Database string }
	var databases []schema
	if err := a.mysqlAPI(ctx, "list_databases", nil, &databases); err != nil {
		return false, err
	}
	return slices.ContainsFunc(databases, func(db schema) bool { return db.Database == name }), nil
}

func (t *Tenant) databaseCheckpoint(j Job) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.state
	if !state.active() || state.Jobs[0].ID != j.ID {
		return denied
	}
	state.Jobs = slices.Clone(state.Jobs)
	state.Jobs[0] = j
	return t.save(state)
}

// Confirm the account still owns the login and no other database uses
// it before removing a credential left over after an interrupted import.
func (a Account) revoke(ctx context.Context, j *Job, password string) error {
	if j.CleanupUser == "" {
		return nil
	}
	var users []struct {
		User      string
		Databases []string
	}
	if err := a.mysqlAPI(context.WithoutCancel(ctx), "list_users", nil, &users); err != nil {
		return err
	}
	for _, u := range users {
		if u.User != j.CleanupUser {
			continue
		}
		if len(u.Databases) > 1 || len(u.Databases) == 1 && u.Databases[0] != j.Result {
			return denied
		}
		if len(u.Databases) == 1 && (j.State == "Interrupted" || ctx.Err() != nil) {
			// A client exit or DROP USER alone does not stop a running statement.
			// Reconnect as this temporary user, which can only kill its own sessions.
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
			defer cancel()
			if password == "" {
				password = "Tb8!" + token()[:32]
				if err := a.mysqlAPI(cleanup, "set_password", map[string]string{"user": u.User, "password": password}, nil); err != nil {
					return err
				}
			}
			c := importer{u.User, password, j.Result, a.UID, a.GID}
			if err := c.disconnect(cleanup); err != nil {
				return err
			}
		}
		if err := a.mysqlAPI(context.WithoutCancel(ctx), "delete_user", map[string]string{"name": u.User}, nil); err != nil {
			return err
		}
		break
	}
	j.CleanupUser = ""
	return nil
}

func (c importer) disconnect(ctx context.Context) error {
	const query = "SELECT ID FROM information_schema.PROCESSLIST WHERE USER=SUBSTRING_INDEX(CURRENT_USER(),'@',1) AND ID<>CONNECTION_ID();\n"
	for {
		var out bounded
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
				return invalid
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

func (t *Tenant) recoverDatabase(ctx context.Context, j *Job, f *os.File) (err error) {
	a := t.repo.Account
	var limits mysqlLimits
	if err = a.mysqlAPI(ctx, "get_restrictions", nil, &limits); err != nil {
		return err
	}
	db, login, err := limits.names(a.Name)
	if err != nil {
		return err
	}
	if exists, e := a.databaseExists(ctx, db); e != nil || exists {
		return errors.New("database name unavailable")
	}
	if err = a.mysqlAPI(ctx, "create_database", map[string]string{"name": db}, nil); err != nil {
		return err
	}
	j.Result = db
	if err = t.databaseCheckpoint(*j); err != nil {
		return err
	}
	if exists, e := a.databaseExists(ctx, db); e != nil || !exists {
		return errors.New("database ownership not confirmed")
	}
	password := "Tb8!" + token()[:32]
	if err = a.mysqlAPI(ctx, "create_user", map[string]string{"name": login, "password": password}, nil); err != nil {
		return err
	}
	j.CleanupUser = login
	defer func() {
		if e := a.revoke(ctx, j, password); e != nil {
			err = errors.Join(err, errors.New("database login cleanup requires administrator attention"))
		}
	}()
	if err = t.databaseCheckpoint(*j); err != nil {
		return err
	}
	const privileges = "ALTER,CREATE,CREATE TEMPORARY TABLES,DELETE,DROP,INDEX,INSERT,LOCK TABLES,REFERENCES,SELECT,UPDATE"
	if err = a.mysqlAPI(ctx, "set_privileges_on_database", map[string]string{"database": db, "user": login, "privileges": privileges}, nil); err != nil {
		return err
	}
	j.Tables, err = (importer{login, password, db, a.UID, a.GID}).restore(ctx, f, strings.HasSuffix(j.Path, ".gz"))
	return err
}
