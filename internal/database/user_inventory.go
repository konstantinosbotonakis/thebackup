package database

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// A portable, credential-free list. Never interpret the SQL account or
// privilege scripts shipped in a native cpmove package.
type dbGrants map[string][]string
type Logins map[string]dbGrants
type dbUserIndex struct {
	Version             int
	Account, Repository string
	Engine              plan.DatabaseEngine
	Users               Logins
}
type dbDirectory struct {
	Logins    Logins
	Databases map[string]bool
}

const maxDBIndex = 8 << 20

var UsersUnavailable = refuse.New(http.StatusBadRequest, "Could not verify the database users and privileges in cPanel.")
var UsersChanged = refuse.New(http.StatusConflict, "Database access changed. Review the current user and databases again.")
var UsersUnconfirmed = errors.New("The database user change could not be verified. Check the login and grants in cPanel before retrying.")
var UsersPartial = errors.New("Some changes were applied. Check the database user and review the remaining grants.")
var mysqlPrivileges = []string{"ALTER", "ALTER ROUTINE", "CREATE", "CREATE ROUTINE", "CREATE TEMPORARY TABLES", "CREATE VIEW", "DELETE", "DROP", "EVENT", "EXECUTE", "INDEX", "INSERT", "LOCK TABLES", "REFERENCES", "SELECT", "SHOW VIEW", "TRIGGER", "UPDATE"}
var pgPrivileges = []string{"CONNECT", "CREATE", "TEMPORARY"}

func UsersPart(e plan.DatabaseEngine) string { return string(e) + "Users" }
func userIndexName(e plan.DatabaseEngine) string {
	if e == plan.MySQLEngine {
		return plan.MySQLIndexName
	}
	return plan.PostgresIndexName
}
func Login(e plan.DatabaseEngine, account, name string) bool {
	if !e.ValidName(name) || strings.EqualFold(name, account) {
		return false
	}
	n := strings.ToLower(name)
	if n == "root" || n == "admin" || n == "postgres" || n == "public" || strings.HasPrefix(n, "pg_") {
		return false
	}
	return true
}
func allPrivileges(p []string) bool { return len(p) == 1 && p[0] == "ALL PRIVILEGES" }
func validGrants(e plan.DatabaseEngine, p []string) bool {
	if len(p) == 0 || e.Module() == "" {
		return false
	}
	if allPrivileges(p) {
		return true
	}
	valid := mysqlPrivileges
	if e == plan.PostgresEngine {
		valid = pgPrivileges
	}
	for i, v := range p {
		if !slices.Contains(valid, v) || i > 0 && p[i-1] >= v {
			return false
		}
	}
	return true
}

func decodeDBUsers(r storage.Repository, e plan.DatabaseEngine, b []byte) (Logins, error) {
	var index dbUserIndex
	if e.Module() == "" || len(b) > maxDBIndex || system.ReadJSON(bytes.NewReader(b), &index) != nil || index.Version != 1 || !r.Knows(index.Account) || index.Repository != r.ID || index.Engine != e || index.Users == nil {
		return nil, refuse.Invalid
	}
	canonical, err := json.Marshal(index)
	if err != nil || !bytes.Equal(bytes.TrimSpace(b), canonical) {
		return nil, refuse.Invalid
	}
	seen := map[string]bool{}
	for name, grants := range index.Users {
		lower := strings.ToLower(name)
		if !Login(e, r.Name, name) || seen[lower] || grants == nil {
			return nil, refuse.Invalid
		}
		seen[lower] = true
		for db, rights := range grants {
			if !e.ValidName(db) || !validGrants(e, rights) {
				return nil, refuse.Invalid
			}
		}
	}
	return index.Users, nil
}

func indexUsers(logins Logins, f *plan.DatabaseFilter) Logins {
	if f == nil {
		return logins
	}
	out := Logins{}
	for name, grants := range logins {
		for db, rights := range grants {
			if _, ok := slices.BinarySearch(f.Selected, db); !ok {
				continue
			}
			if out[name] == nil {
				out[name] = dbGrants{}
			}
			out[name][db] = rights
		}
	}
	return out
}

func StageDBUsers(ctx context.Context, r storage.Repository, dir string, item plan.BackupPlan) error {
	for _, e := range plan.DatabaseEngines {
		explicit := item.Scope.Has(UsersPart(e))
		if !explicit && item.ID != "" && !item.Scope.Has("account") {
			continue
		}
		path := filepath.Join(dir, userIndexName(e))
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return refuse.Invalid
		}
		read, cancel := context.WithTimeout(ctx, 2*time.Minute)
		live, err := Directory(read, r.Account, e, "")
		cancel()
		if err != nil {
			if explicit {
				return err
			}
			// A disabled database service must not prevent a full cpmove backup.
			// Most servers have no PostgreSQL.
			if e == plan.MySQLEngine {
				r.Account.Unread("database users", err)
			}
			continue
		}
		users := indexUsers(live.Logins, item.Scope.Filter(e))
		if len(users) == 0 && !explicit {
			continue
		}
		index := dbUserIndex{1, r.Name, r.ID, e, users}
		b, err := json.Marshal(index)
		if err != nil || len(b) >= maxDBIndex {
			return refuse.TooLarge
		}
		if err = system.WriteJSON(path, index); err != nil {
			return err
		}
	}
	return nil
}

// Renamed gives the logins and databases of an older backup the names that they
// have since cPanel renamed the account.
func (l Logins) Renamed(present func(string) string) Logins {
	out := make(Logins, len(l))
	for name, saved := range l {
		grants := make(dbGrants, len(saved))
		for db, rights := range saved {
			grants[present(db)] = rights
		}
		out[present(name)] = grants
	}
	return out
}

func SavedDBUsers(ctx context.Context, r storage.Repository, e plan.DatabaseEngine, id string) (Logins, error) {
	name := userIndexName(e)
	node, _, err := r.Browse(ctx, id, name)
	if err != nil {
		return nil, err
	}
	if node.Type != "file" || node.Size <= 0 || node.Size > maxDBIndex {
		return nil, refuse.Invalid
	}
	var data system.Bounded
	if err = r.Run(ctx, r.Work, &data, "dump", id, "/"+name); err != nil {
		return nil, err
	}
	if int64(data.Len()) != node.Size {
		return nil, refuse.Invalid
	}
	return decodeDBUsers(r, e, data.Bytes())
}

// Reconcile account ownership from both lists. A shared username prefix
// or a successful lookup of a single privilege is not proof of ownership.
func Directory(ctx context.Context, a account.Account, e plan.DatabaseEngine, target string, pair ...string) (dbDirectory, error) {
	var empty dbDirectory
	var databases []struct {
		Database string
		Users    []string
	}
	if e.Module() == "" || a.UAPI(ctx, e.Module(), "list_databases", nil, &databases) != nil || databases == nil {
		return empty, UsersUnavailable
	}
	members := map[string][]string{}
	seen := map[string]bool{}
	add := func(name string, dbs []string) bool {
		if name == a.Name {
			return true
		}
		n := strings.ToLower(name)
		if !Login(e, a.Name, name) || seen[n] {
			return false
		}
		seen[n] = true
		members[name] = dbs
		return true
	}
	if e == plan.MySQLEngine {
		var users []struct {
			User      string
			Databases []string
		}
		if MySQLAPI(ctx, a, "list_users", nil, &users) != nil || users == nil {
			return empty, UsersUnavailable
		}
		for _, u := range users {
			if u.Databases == nil || !add(u.User, u.Databases) {
				return empty, UsersUnavailable
			}
		}
	} else {
		var names []string
		if a.UAPI(ctx, e.Module(), "list_users", nil, &names) != nil || names == nil {
			return empty, UsersUnavailable
		}
		for _, name := range names {
			if !add(name, nil) {
				return empty, UsersUnavailable
			}
		}
	}
	dir := dbDirectory{Logins{}, map[string]bool{}}
	for name := range members {
		if target == "" || name == target {
			dir.Logins[name] = dbGrants{}
		}
	}
	seenDB := map[string]bool{}
	for _, db := range databases {
		lower := strings.ToLower(db.Database)
		if !e.ValidName(db.Database) || seenDB[lower] || db.Users == nil {
			return empty, UsersUnavailable
		}
		seenDB[lower] = true
		dir.Databases[db.Database] = true
		for _, name := range db.Users {
			if name == a.Name {
				continue
			}
			if _, ok := members[name]; !ok {
				return empty, UsersUnavailable
			}
			if grants := dir.Logins[name]; grants != nil {
				if _, dup := grants[db.Database]; dup {
					return empty, UsersUnavailable
				}
				grants[db.Database] = nil
			}
		}
	}
	if e == plan.MySQLEngine {
		for name, grants := range dir.Logins {
			names := members[name]
			slices.Sort(names)
			if !slices.Equal(names, slices.Sorted(maps.Keys(grants))) {
				return empty, UsersUnavailable
			}
		}
		if len(pair) > 0 {
			grants := dir.Logins[target]
			if len(pair) != 1 || !dir.Databases[pair[0]] || grants == nil {
				return empty, UsersChanged
			}
			db := pair[0]
			if _, assigned := grants[db]; !assigned {
				// An empty *successful* response confirms absence before the first
				// grant or after revoke. An API error is never evidence of no access.
				var rights []string
				if MySQLAPI(ctx, a, "get_privileges_on_database", map[string]string{"user": target, "database": db}, &rights) != nil || rights == nil || len(rights) != 0 {
					return empty, UsersUnavailable
				}
			}
			maps.DeleteFunc(grants, func(name string, _ []string) bool { return name != db })
		}
		if err := readMySQLGrants(ctx, a, dir.Logins); err != nil {
			return empty, err
		}
	} else if err := readPGGrants(ctx, a, dir); err != nil {
		return empty, err
	}
	return dir, nil
}

// WHM returns a separate MySQL privilege list per user/database pair.
// Keep subprocess concurrency bounded even on very large accounts.
func readMySQLGrants(ctx context.Context, a account.Account, users Logins) error {
	type pair struct{ user, db string }
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var work []pair
	for user, grants := range users {
		for db := range grants {
			work = append(work, pair{user, db})
		}
	}
	for range min(3, len(work)) {
		wg.Go(func() {
			for ctx.Err() == nil {
				mu.Lock()
				if len(work) == 0 {
					mu.Unlock()
					return
				}
				item := work[len(work)-1]
				work = work[:len(work)-1]
				mu.Unlock()
				var rights []string
				if MySQLAPI(ctx, a, "get_privileges_on_database", map[string]string{"user": item.user, "database": item.db}, &rights) != nil {
					cancel()
					return
				}
				slices.Sort(rights)
				if !validGrants(plan.MySQLEngine, rights) {
					cancel()
					return
				}
				mu.Lock()
				users[item.user][item.db] = rights
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return UsersUnavailable
	}
	return nil
}

// cPanel only offers all-or-nothing PostgreSQL grants. Check direct ACLs
// as the Unix account. Never turn partial permissions into full access.
func readPGGrants(ctx context.Context, a account.Account, d dbDirectory) error {
	if len(d.Logins) == 0 || len(d.Databases) == 0 {
		return nil
	}
	var names []string
	for name := range d.Logins {
		if !Login(plan.PostgresEngine, a.Name, name) {
			return refuse.Denied
		}
		names = append(names, "'"+name+"'")
	}
	// Identifiers above are restricted to ASCII letters, digits, '_' and '-'.
	// Send the query on stdin so account data stays out of argv.
	query := `SET search_path=pg_catalog;
 SELECT coalesce(json_agg(row_to_json(checked)), '[]') FROM (
 SELECT r.rolname AS login, r.rolcanlogin AND NOT (r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls)
 AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_auth_members m WHERE m.member=r.oid) AS safe,
 a.db, a.privilege_type AS privilege, a.is_grantable AS grantable
 FROM pg_catalog.pg_roles r LEFT JOIN (
 SELECT d.datname AS db, acl.* FROM pg_catalog.pg_database d
 CROSS JOIN LATERAL pg_catalog.aclexplode(d.datacl) acl
 WHERE d.datdba=(SELECT oid FROM pg_catalog.pg_roles WHERE rolname=session_user)
 ) a ON a.grantee=r.oid WHERE r.rolname IN (` + strings.Join(names, ",") + `)
 ) checked;`
	var output system.Bounded
	db := slices.Sorted(maps.Keys(d.Databases))[0]
	if pgClient(ctx, a, "psql", db, strings.NewReader(query), &output, "-X", "-qAt", "--set=ON_ERROR_STOP=1") != nil {
		return UsersUnavailable
	}
	var rows []struct {
		Login, DB, Privilege string
		Safe, Grantable      bool
	}
	if json.Unmarshal(output.Bytes(), &rows) != nil {
		return UsersUnavailable
	}
	seen := map[string]bool{}
	for _, row := range rows {
		grants := d.Logins[row.Login]
		if !row.Safe || row.Grantable || grants == nil {
			return UsersUnavailable
		}
		seen[row.Login] = true
		if row.DB == "" {
			continue
		}
		if _, ok := grants[row.DB]; !ok {
			return UsersUnavailable
		}
		grants[row.DB] = append(grants[row.DB], row.Privilege)
	}
	for login, grants := range d.Logins {
		if !seen[login] {
			return UsersUnavailable
		}
		for name, p := range grants {
			slices.Sort(p)
			if !validGrants(plan.PostgresEngine, p) {
				return UsersUnavailable
			}
			if slices.Equal(p, pgPrivileges) {
				grants[name] = []string{"ALL PRIVILEGES"}
			}
		}
	}
	return nil
}
