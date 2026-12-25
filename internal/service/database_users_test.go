package service

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/database"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestDBAccessSeparation(t *testing.T) {
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice", UID: 10}, ID: system.Token(), Reseller: &account.Identity{Name: "partner", UID: 15}, ResellerRules: account.ResellerRules{"postgresUsers": "allow"}}}
	tenant := &Tenant{repo: r}
	s := job.State{DatabaseRecovery: true, PostgresRecovery: true, Points: []storage.Point{
		{ID: system.Token(), Partial: true, Parts: []string{"mysqlUsers"}, MySQLUserIndex: true},
		{ID: system.Token(), Partial: true, Parts: []string{"postgresUsers"}, PostgresUserIndex: true},
		{ID: system.Token(), MySQLUserIndex: true, PostgresUserIndex: true},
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
	if tenant.dbUserAccess(22, s, plan.MySQLEngine) || tenant.dbUserAccess(0, s, "unknown") {
		t.Fatal("unbound caller or engine")
	}
}

func TestDBGrantUndoRecord(t *testing.T) {
	dir := t.TempDir()
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice", UID: 10}, ID: system.Token()}, Key: filepath.Join(dir, "repo.key"), Work: dir}
	testkit.Must(t, system.CreateKey(r.Key))
	history := database.GrantHistory{Engine: plan.MySQLEngine, Login: "alice_store", Changes: []database.GrantChange{{Database: "alice_shop", Before: nil, After: []string{"SELECT"}}}}
	id := system.Token()
	testkit.Must(t, r.SaveUndo("db", id, history))
	path := filepath.Join(dir, "dbundo-"+id)
	raw, err := os.ReadFile(path)
	testkit.Must(t, err)
	if bytes.Contains(raw, []byte("alice_store")) || bytes.Contains(raw, []byte("SELECT")) {
		t.Fatal("plaintext permission history")
	}
	now := time.Now()
	tenant := &Tenant{repo: r}
	s := job.State{MySQLUsers: true, Jobs: []job.Job{{ID: id, UID: 10, DBEngine: plan.MySQLEngine, Action: "restoreDBUser", DBGrants: 1, State: "Completed", Finished: now}}}
	_, err = tenant.dbUserUndo(s, id, 10, now)
	testkit.Must(t, err)
	for _, other := range []uint32{0, 15, 20} {
		if _, err = tenant.dbUserUndo(s, id, other, now); err == nil {
			t.Fatal("foreign undo")
		}
	}
	if _, err = tenant.dbUserUndo(s, id, 10, now.Add(database.UndoLifetime)); err == nil {
		t.Fatal("expired undo")
	}
	s.MySQLUsers = false
	if _, err = tenant.dbUserUndo(s, id, 10, now); err == nil {
		t.Fatal("revoked permission")
	}
	var prior database.GrantHistory
	testkit.Must(t, r.LoadUndo("db", id, &prior))
	if prior.Login != "alice_store" {
		t.Fatal("wrong undo record")
	}
	r.ID = system.Token()
	if r.LoadUndo("db", id, &prior) == nil {
		t.Fatal("foreign repository")
	}
}
