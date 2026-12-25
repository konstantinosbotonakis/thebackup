package main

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
)

// A portable, credential-free list. Never interpret the SQL account or
// privilege scripts shipped in a native cpmove package.
type dbGrants map[string][]string
type dbLogins map[string]dbGrants
type dbUserIndex struct {
	Version             int
	Account, Repository string
	Engine              databaseEngine
	Users               dbLogins
}
type dbDirectory struct {
	Logins    dbLogins
	Databases map[string]bool
}

const mysqlIndexName = "thebackup-mysql-users.json"
const postgresIndexName = "thebackup-postgres-users.json"
const maxDBIndex = 8 << 20

var dbUsersUnavailable = refuse(http.StatusBadRequest, "Could not verify the database users and privileges in cPanel.")
var dbUsersChanged = refuse(http.StatusConflict, "Database access changed. Review the current user and databases again.")
var dbUsersUnconfirmed = errors.New("The database user change could not be verified. Check the login and grants in cPanel before retrying.")
var dbUsersPartial = errors.New("Some changes were applied. Check the database user and review the remaining grants.")
var mysqlPrivileges = []string{"ALTER", "ALTER ROUTINE", "CREATE", "CREATE ROUTINE", "CREATE TEMPORARY TABLES", "CREATE VIEW", "DELETE", "DROP", "EVENT", "EXECUTE", "INDEX", "INSERT", "LOCK TABLES", "REFERENCES", "SELECT", "SHOW VIEW", "TRIGGER", "UPDATE"}
var pgPrivileges = []string{"CONNECT", "CREATE", "TEMPORARY"}

func (e databaseEngine) usersPart() string { return string(e) + "Users" }
func (e databaseEngine) userIndexName() string {
	if e == mysqlEngine {
		return mysqlIndexName
	}
	return postgresIndexName
}
func (e databaseEngine) login(account, name string) bool {
	if !e.validName(name) || strings.EqualFold(name, account) {
		return false
	}
	n := strings.ToLower(name)
	if n == "root" || n == "admin" || n == "postgres" || n == "public" || strings.HasPrefix(n, "pg_") {
		return false
	}
	return true
}
func allPrivileges(p []string) bool { return len(p) == 1 && p[0] == "ALL PRIVILEGES" }
func (e databaseEngine) validGrants(p []string) bool {
	if len(p) == 0 || e.module() == "" {
		return false
	}
	if allPrivileges(p) {
		return true
	}
	valid := mysqlPrivileges
	if e == postgresEngine {
		valid = pgPrivileges
	}
	for i, v := range p {
		if !slices.Contains(valid, v) || i > 0 && p[i-1] >= v {
			return false
		}
	}
	return true
}

func (r Repository) decodeDBUsers(e databaseEngine, b []byte) (dbLogins, error) {
	var index dbUserIndex
	if e.module() == "" || len(b) > maxDBIndex || readJSON(bytes.NewReader(b), &index) != nil || index.Version != 1 || index.Account != r.Name || index.Repository != r.ID || index.Engine != e || index.Users == nil {
		return nil, invalid
	}
	canonical, err := json.Marshal(index)
	if err != nil || !bytes.Equal(bytes.TrimSpace(b), canonical) {
		return nil, invalid
	}
	seen := map[string]bool{}
	for name, grants := range index.Users {
		lower := strings.ToLower(name)
		if !e.login(r.Name, name) || seen[lower] || grants == nil {
			return nil, invalid
		}
		seen[lower] = true
		for db, rights := range grants {
			if !e.validName(db) || !e.validGrants(rights) {
				return nil, invalid
			}
		}
	}
	return index.Users, nil
}

func indexUsers(logins dbLogins, f *DatabaseFilter) dbLogins {
	if f == nil {
		return logins
	}
	out := dbLogins{}
	for name, grants := range logins {
		for db, rights := range grants {
			if _, ok := slices.BinarySearch(f.selected, db); !ok {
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

func (r Repository) stageDBUsers(ctx context.Context, dir string, plan BackupPlan) error {
	for _, e := range databaseEngines {
		explicit := plan.Scope.has(e.usersPart())
		if !explicit && plan.ID != "" && !plan.Scope.has("account") {
			continue
		}
		path := filepath.Join(dir, e.userIndexName())
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return invalid
		}
		read, cancel := context.WithTimeout(ctx, 2*time.Minute)
		live, err := r.dbDirectory(read, e, "")
		cancel()
		if err != nil {
			if explicit {
				return err
			}
			// A disabled database service must not prevent a full cpmove backup.
			continue
		}
		users := indexUsers(live.Logins, plan.Scope.filter(e))
		if len(users) == 0 && !explicit {
			continue
		}
		index := dbUserIndex{1, r.Name, r.ID, e, users}
		b, err := json.Marshal(index)
		if err != nil || len(b) >= maxDBIndex {
			return tooLarge
		}
		if err = writeJSON(path, index); err != nil {
			return err
		}
	}
	return nil
}

func (r Repository) savedDBUsers(ctx context.Context, e databaseEngine, id string) (dbLogins, error) {
	name := e.userIndexName()
	node, _, err := r.browse(ctx, id, name)
	if err != nil {
		return nil, err
	}
	if node.Type != "file" || node.Size <= 0 || node.Size > maxDBIndex {
		return nil, invalid
	}
	var data bounded
	if err = r.run(ctx, r.Work, &data, "dump", id, "/"+name); err != nil {
		return nil, err
	}
	if int64(data.Len()) != node.Size {
		return nil, invalid
	}
	return r.decodeDBUsers(e, data.Bytes())
}

// Reconcile account ownership from both lists. A shared username prefix
// or a successful lookup of a single privilege is not proof of ownership.
func (a Account) dbDirectory(ctx context.Context, e databaseEngine, target string, pair ...string) (dbDirectory, error) {
	var empty dbDirectory
	var databases []struct {
		Database string
		Users    []string
	}
	if e.module() == "" || a.uapi(ctx, e.module(), "list_databases", nil, &databases) != nil || databases == nil {
		return empty, dbUsersUnavailable
	}
	members := map[string][]string{}
	seen := map[string]bool{}
	add := func(name string, dbs []string) bool {
		if name == a.Name {
			return true
		}
		n := strings.ToLower(name)
		if !e.login(a.Name, name) || seen[n] {
			return false
		}
		seen[n] = true
		members[name] = dbs
		return true
	}
	if e == mysqlEngine {
		var users []struct {
			User      string
			Databases []string
		}
		if a.mysqlAPI(ctx, "list_users", nil, &users) != nil || users == nil {
			return empty, dbUsersUnavailable
		}
		for _, u := range users {
			if u.Databases == nil || !add(u.User, u.Databases) {
				return empty, dbUsersUnavailable
			}
		}
	} else {
		var names []string
		if a.uapi(ctx, e.module(), "list_users", nil, &names) != nil || names == nil {
			return empty, dbUsersUnavailable
		}
		for _, name := range names {
			if !add(name, nil) {
				return empty, dbUsersUnavailable
			}
		}
	}
	dir := dbDirectory{dbLogins{}, map[string]bool{}}
	for name := range members {
		if target == "" || name == target {
			dir.Logins[name] = dbGrants{}
		}
	}
	seenDB := map[string]bool{}
	for _, db := range databases {
		lower := strings.ToLower(db.Database)
		if !e.validName(db.Database) || seenDB[lower] || db.Users == nil {
			return empty, dbUsersUnavailable
		}
		seenDB[lower] = true
		dir.Databases[db.Database] = true
		for _, name := range db.Users {
			if name == a.Name {
				continue
			}
			if _, ok := members[name]; !ok {
				return empty, dbUsersUnavailable
			}
			if grants := dir.Logins[name]; grants != nil {
				if _, dup := grants[db.Database]; dup {
					return empty, dbUsersUnavailable
				}
				grants[db.Database] = nil
			}
		}
	}
	if e == mysqlEngine {
		for name, grants := range dir.Logins {
			names := members[name]
			slices.Sort(names)
			if !slices.Equal(names, slices.Sorted(maps.Keys(grants))) {
				return empty, dbUsersUnavailable
			}
		}
		if len(pair) > 0 {
			grants := dir.Logins[target]
			if len(pair) != 1 || !dir.Databases[pair[0]] || grants == nil {
				return empty, dbUsersChanged
			}
			db := pair[0]
			if _, assigned := grants[db]; !assigned {
				// An empty *successful* response confirms absence before the first
				// grant or after revoke. An API error is never evidence of no access.
				var rights []string
				if a.mysqlAPI(ctx, "get_privileges_on_database", map[string]string{"user": target, "database": db}, &rights) != nil || rights == nil || len(rights) != 0 {
					return empty, dbUsersUnavailable
				}
			}
			maps.DeleteFunc(grants, func(name string, _ []string) bool { return name != db })
		}
		if err := a.readMySQLGrants(ctx, dir.Logins); err != nil {
			return empty, err
		}
	} else if err := a.readPGGrants(ctx, dir); err != nil {
		return empty, err
	}
	return dir, nil
}

// WHM returns a separate MySQL privilege list per user/database pair.
// Keep subprocess concurrency bounded even on very large accounts.
func (a Account) readMySQLGrants(ctx context.Context, users dbLogins) error {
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
				if a.mysqlAPI(ctx, "get_privileges_on_database", map[string]string{"user": item.user, "database": item.db}, &rights) != nil {
					cancel()
					return
				}
				slices.Sort(rights)
				if !mysqlEngine.validGrants(rights) {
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
		return dbUsersUnavailable
	}
	return nil
}

// cPanel only offers all-or-nothing PostgreSQL grants. Check direct ACLs
// as the Unix account. Never turn partial permissions into full access.
func (a Account) readPGGrants(ctx context.Context, d dbDirectory) error {
	if len(d.Logins) == 0 || len(d.Databases) == 0 {
		return nil
	}
	var names []string
	for name := range d.Logins {
		if !postgresEngine.login(a.Name, name) {
			return denied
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
	var output bounded
	db := slices.Sorted(maps.Keys(d.Databases))[0]
	if a.pgClient(ctx, "psql", db, strings.NewReader(query), &output, "-X", "-qAt", "--set=ON_ERROR_STOP=1") != nil {
		return dbUsersUnavailable
	}
	var rows []struct {
		Login, DB, Privilege string
		Safe, Grantable      bool
	}
	if json.Unmarshal(output.Bytes(), &rows) != nil {
		return dbUsersUnavailable
	}
	seen := map[string]bool{}
	for _, row := range rows {
		grants := d.Logins[row.Login]
		if !row.Safe || row.Grantable || grants == nil {
			return dbUsersUnavailable
		}
		seen[row.Login] = true
		if row.DB == "" {
			continue
		}
		if _, ok := grants[row.DB]; !ok {
			return dbUsersUnavailable
		}
		grants[row.DB] = append(grants[row.DB], row.Privilege)
	}
	for login, grants := range d.Logins {
		if !seen[login] {
			return dbUsersUnavailable
		}
		for name, p := range grants {
			slices.Sort(p)
			if !postgresEngine.validGrants(p) {
				return dbUsersUnavailable
			}
			if slices.Equal(p, pgPrivileges) {
				grants[name] = []string{"ALL PRIVILEGES"}
			}
		}
	}
	return nil
}
