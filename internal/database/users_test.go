package database

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestDatabaseUserInventory(t *testing.T) {
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice"}, ID: system.Token()}}
	index := dbUserIndex{1, "alice", r.ID, plan.MySQLEngine, Logins{"alice_writer": {"alice_shop": {"INSERT", "SELECT"}}, "alice_spare": {}}}
	raw, err := json.Marshal(index)
	testkit.Must(t, err)
	if _, err = decodeDBUsers(r, plan.MySQLEngine, raw); err != nil {
		t.Fatal(err)
	}
	if _, err = decodeDBUsers(r, plan.PostgresEngine, raw); err == nil {
		t.Fatal("engine substituted")
	}
	other := r
	other.ID = system.Token()
	if _, err = decodeDBUsers(other, plan.MySQLEngine, raw); err == nil {
		t.Fatal("foreign repository")
	}
	for _, bad := range []Logins{
		{"alice": {}}, {"root": {}}, {"alice_test": nil},
		{"alice_test": {"mysql": {"SELECT"}}}, {"alice_test": {"alice_shop": {"GRANT OPTION"}}},
		{"alice_test": {"alice_shop": {"SELECT", "SELECT"}}}, {"alice_test": {"alice_shop": {"ALL PRIVILEGES", "SELECT"}}},
		{"alice_test": {"alice_shop": {}}}, {"alice_test": {"alice_shop": {"SELECT", "INSERT"}}},
		{"alice_test": {}, "Alice_Test": {}},
	} {
		index.Users = bad
		b, e := json.Marshal(index)
		testkit.Must(t, e)
		if _, e = decodeDBUsers(r, plan.MySQLEngine, b); e == nil {
			t.Fatalf("invalid index: %v", bad)
		}
	}
	selected := indexUsers(Logins{"writer": {"store": {"SELECT"}, "other": {"UPDATE"}}, "reader": {"other": {"SELECT"}}, "empty": {}}, &plan.DatabaseFilter{Selected: []string{"store"}})
	if len(selected) != 1 || len(selected["writer"]) != 1 || selected["writer"]["store"][0] != "SELECT" {
		t.Fatal(selected)
	}
}

func TestDatabaseGrantSelection(t *testing.T) {
	review := UserReview{Revision: system.Token(), Engine: plan.MySQLEngine, Name: "alice_writer", Saved: dbGrants{"alice_shop": {"SELECT"}, "alice_missing": {"UPDATE"}}, Current: dbGrants{"alice_shop": {"INSERT"}, "alice_live": {"DELETE"}}, Destinations: map[string][]string{"alice_shop": {"alice_shop", "alice_copy"}}}
	choice := &job.DBUserSelection{Confirm: true, Revision: review.Revision, Targets: map[string]string{"alice_shop": "alice_shop"}}
	changes, err := review.Changes(choice)
	testkit.Must(t, err)
	if len(changes) != 1 || !slices.Equal(changes[0].After, []string{"INSERT", "SELECT"}) {
		t.Fatal(changes)
	}
	choice.Replace = true
	changes, err = review.Changes(choice)
	testkit.Must(t, err)
	if !slices.Equal(changes[0].After, []string{"SELECT"}) || !slices.Equal(changes[0].Before, []string{"INSERT"}) {
		t.Fatal(changes)
	}
	choice.Targets = map[string]string{"alice_shop": "alice_copy"}
	changes, err = review.Changes(choice)
	testkit.Must(t, err)
	if len(changes[0].Before) != 0 || changes[0].Database != "alice_copy" {
		t.Fatal(changes)
	}
	for _, targets := range []map[string]string{nil, {"alice_shop": "bob_shop"}, {"alice_shop": "alice_live"}, {"absent": "alice_copy"}, {"alice_missing": "alice_missing"}} {
		choice.Targets = targets
		if _, err = review.Changes(choice); err == nil {
			t.Fatalf("invalid grant %v", targets)
		}
	}
	review.Current = nil
	choice.Targets = nil
	if _, err = review.Changes(choice); err != nil {
		t.Fatal(err)
	}
	choice.Confirm = false
	if _, err = review.Changes(choice); err == nil {
		t.Fatal("unconfirmed")
	}
}

func TestPGGrantCannotExpand(t *testing.T) {
	if !slices.Equal(mergePrivileges([]string{"SELECT"}, []string{"ALL PRIVILEGES"}), []string{"ALL PRIVILEGES"}) {
		t.Fatal("all privileges")
	}
	view := UserReview{Revision: system.Token(), Engine: plan.PostgresEngine, Name: "alice_reader", Saved: dbGrants{"alice_shop": {"CONNECT"}}, Current: dbGrants{}, Destinations: map[string][]string{"alice_shop": {"alice_shop"}}}
	change := &job.DBUserSelection{Confirm: true, Revision: view.Revision, Targets: map[string]string{"alice_shop": "alice_shop"}}
	if _, err := view.Changes(change); err == nil {
		t.Fatal("partial PostgreSQL privileges expanded")
	}
	view.Saved["alice_shop"] = []string{"ALL PRIVILEGES"}
	if _, err := view.Changes(change); err != nil {
		t.Fatal(err)
	}
	view.Current["alice_shop"] = []string{"CONNECT"}
	if _, err := view.Changes(change); err == nil {
		t.Fatal("cannot safely reverse partial grants")
	}
}

func TestLoginsFollowTheAccountName(t *testing.T) {
	saved := Logins{"old_web": {"old_shop": {"SELECT"}, "blog": {"INSERT"}}}
	got := saved.Renamed(func(name string) string { return strings.Replace(name, "old_", "new_", 1) })
	if len(got) != 1 || !slices.Equal(got["new_web"]["new_shop"], []string{"SELECT"}) || !slices.Equal(got["new_web"]["blog"], []string{"INSERT"}) || saved["old_web"]["old_shop"] == nil {
		t.Fatal(got, saved)
	}
}
