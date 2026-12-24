package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestDatabaseUserInventory(t *testing.T) {
	r := Repository{Account: Account{Identity: Identity{Name: "alice"}, ID: token()}}
	index := dbUserIndex{1, "alice", r.ID, mysqlEngine, dbLogins{"alice_writer": {"alice_shop": {"INSERT", "SELECT"}}, "alice_spare": {}}}
	raw, err := json.Marshal(index)
	must(t, err)
	if _, err = r.decodeDBUsers(mysqlEngine, raw); err != nil {
		t.Fatal(err)
	}
	if _, err = r.decodeDBUsers(postgresEngine, raw); err == nil {
		t.Fatal("engine substituted")
	}
	other := r
	other.ID = token()
	if _, err = other.decodeDBUsers(mysqlEngine, raw); err == nil {
		t.Fatal("foreign repository")
	}
	for _, bad := range []dbLogins{
		{"alice": {}}, {"root": {}}, {"alice_test": nil},
		{"alice_test": {"mysql": {"SELECT"}}}, {"alice_test": {"alice_shop": {"GRANT OPTION"}}},
		{"alice_test": {"alice_shop": {"SELECT", "SELECT"}}}, {"alice_test": {"alice_shop": {"ALL PRIVILEGES", "SELECT"}}},
		{"alice_test": {"alice_shop": {}}}, {"alice_test": {"alice_shop": {"SELECT", "INSERT"}}},
		{"alice_test": {}, "Alice_Test": {}},
	} {
		index.Users = bad
		b, e := json.Marshal(index)
		must(t, e)
		if _, e = r.decodeDBUsers(mysqlEngine, b); e == nil {
			t.Fatalf("invalid index: %v", bad)
		}
	}
	selected := indexUsers(dbLogins{"writer": {"store": {"SELECT"}, "other": {"UPDATE"}}, "reader": {"other": {"SELECT"}}, "empty": {}}, &DatabaseFilter{selected: []string{"store"}})
	if len(selected) != 1 || len(selected["writer"]) != 1 || selected["writer"]["store"][0] != "SELECT" {
		t.Fatal(selected)
	}
}

func TestDatabaseGrantSelection(t *testing.T) {
	review := dbUserReview{Revision: token(), Engine: mysqlEngine, Name: "alice_writer", Saved: dbGrants{"alice_shop": {"SELECT"}, "alice_missing": {"UPDATE"}}, Current: dbGrants{"alice_shop": {"INSERT"}, "alice_live": {"DELETE"}}, Destinations: map[string][]string{"alice_shop": {"alice_shop", "alice_copy"}}}
	choice := &dbUserSelection{Confirm: true, Revision: review.Revision, Targets: map[string]string{"alice_shop": "alice_shop"}}
	changes, err := review.changes(choice)
	must(t, err)
	if len(changes) != 1 || !slices.Equal(changes[0].After, []string{"INSERT", "SELECT"}) {
		t.Fatal(changes)
	}
	choice.Replace = true
	changes, err = review.changes(choice)
	must(t, err)
	if !slices.Equal(changes[0].After, []string{"SELECT"}) || !slices.Equal(changes[0].Before, []string{"INSERT"}) {
		t.Fatal(changes)
	}
	choice.Targets = map[string]string{"alice_shop": "alice_copy"}
	changes, err = review.changes(choice)
	must(t, err)
	if len(changes[0].Before) != 0 || changes[0].Database != "alice_copy" {
		t.Fatal(changes)
	}
	for _, targets := range []map[string]string{nil, {"alice_shop": "bob_shop"}, {"alice_shop": "alice_live"}, {"absent": "alice_copy"}, {"alice_missing": "alice_missing"}} {
		choice.Targets = targets
		if _, err = review.changes(choice); err == nil {
			t.Fatalf("invalid grant %v", targets)
		}
	}
	review.Current = nil
	choice.Targets = nil
	if _, err = review.changes(choice); err != nil {
		t.Fatal(err)
	}
	choice.Confirm = false
	if _, err = review.changes(choice); err == nil {
		t.Fatal("unconfirmed")
	}
}

func TestPGGrantCannotExpand(t *testing.T) {
	if !slices.Equal(mergePrivileges([]string{"SELECT"}, []string{"ALL PRIVILEGES"}), []string{"ALL PRIVILEGES"}) {
		t.Fatal("all privileges")
	}
	view := dbUserReview{Revision: token(), Engine: postgresEngine, Name: "alice_reader", Saved: dbGrants{"alice_shop": {"CONNECT"}}, Current: dbGrants{}, Destinations: map[string][]string{"alice_shop": {"alice_shop"}}}
	change := &dbUserSelection{Confirm: true, Revision: view.Revision, Targets: map[string]string{"alice_shop": "alice_shop"}}
	if _, err := view.changes(change); err == nil {
		t.Fatal("partial PostgreSQL privileges expanded")
	}
	view.Saved["alice_shop"] = []string{"ALL PRIVILEGES"}
	if _, err := view.changes(change); err != nil {
		t.Fatal(err)
	}
	view.Current["alice_shop"] = []string{"CONNECT"}
	if _, err := view.changes(change); err == nil {
		t.Fatal("cannot safely reverse partial grants")
	}
}

func TestDBAccessSeparation(t *testing.T) {
	r := Repository{Account: Account{Identity: Identity{Name: "alice", UID: 10}, ID: token(), Reseller: &Identity{Name: "partner", UID: 15}, ResellerRules: resellerRules{"postgresUsers": "allow"}}}
	tenant := &Tenant{repo: r}
	s := State{DatabaseRecovery: true, PostgresRecovery: true, Points: []Point{
		{ID: token(), Partial: true, Parts: []string{"mysqlUsers"}, MySQLUserIndex: true},
		{ID: token(), Partial: true, Parts: []string{"postgresUsers"}, PostgresUserIndex: true},
		{ID: token(), MySQLUserIndex: true, PostgresUserIndex: true},
	}}
	customer := tenant.visiblePoints(10, s)
	if len(customer) != 1 || customer[0].MySQLUserIndex || customer[0].PostgresUserIndex {
		t.Fatal("dump access leaked database users")
	}
	s.MySQLUsers = true
	customer = tenant.visiblePoints(10, s)
	if len(customer) != 2 || !customer[0].MySQLUserIndex || customer[1].PostgresUserIndex {
		t.Fatal("MySQL permission widened")
	}
	reseller := tenant.visiblePoints(15, s)
	if len(reseller) != 2 || !reseller[0].PostgresUserIndex || reseller[1].MySQLUserIndex {
		t.Fatal("reseller inherited customer grants")
	}
	if tenant.dbUserAccess(22, s, mysqlEngine) || tenant.dbUserAccess(0, s, "unknown") {
		t.Fatal("unbound caller or engine")
	}
}

func TestDBGrantUndoRecord(t *testing.T) {
	dir := t.TempDir()
	r := Repository{Account: Account{Identity: Identity{Name: "alice", UID: 10}, ID: token()}, Key: filepath.Join(dir, "repo.key"), Work: dir}
	must(t, createKey(r.Key))
	history := dbGrantHistory{Engine: mysqlEngine, Login: "alice_store", Changes: []dbGrantChange{{"alice_shop", nil, []string{"SELECT"}}}}
	id := token()
	must(t, r.saveUndo("db", id, history))
	path := filepath.Join(dir, "dbundo-"+id)
	raw, err := os.ReadFile(path)
	must(t, err)
	if bytes.Contains(raw, []byte("alice_store")) || bytes.Contains(raw, []byte("SELECT")) {
		t.Fatal("plaintext permission history")
	}
	now := time.Now()
	tenant := &Tenant{repo: r}
	s := State{MySQLUsers: true, Jobs: []Job{{ID: id, UID: 10, DBEngine: mysqlEngine, Action: "restoreDBUser", DBGrants: 1, State: "Completed", Finished: now}}}
	_, err = tenant.dbUserUndo(s, id, 10, now)
	must(t, err)
	for _, other := range []uint32{0, 15, 20} {
		if _, err = tenant.dbUserUndo(s, id, other, now); err == nil {
			t.Fatal("foreign undo")
		}
	}
	if _, err = tenant.dbUserUndo(s, id, 10, now.Add(dbUndoLifetime)); err == nil {
		t.Fatal("expired undo")
	}
	s.MySQLUsers = false
	if _, err = tenant.dbUserUndo(s, id, 10, now); err == nil {
		t.Fatal("revoked permission")
	}
	var prior dbGrantHistory
	must(t, r.loadUndo("db", id, &prior))
	if prior.Login != "alice_store" {
		t.Fatal("wrong undo record")
	}
	r.ID = token()
	if r.loadUndo("db", id, &prior) == nil {
		t.Fatal("foreign repository")
	}
}
