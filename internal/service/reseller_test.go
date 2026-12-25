package service

import (
	"testing"

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func TestResellerReceipts(t *testing.T) {
	owner := account.Identity{Name: "partner", UID: 1001, GID: 1001, Home: "/home/partner", Created: "1"}
	a := account.Account{ID: system.Token(), Identity: account.Identity{Name: "alice", UID: 1000, GID: 1000, Home: "/home/alice", Created: "2"}, Reseller: &owner}
	s := &resellerStore{}
	tenant := &Tenant{repo: storage.Repository{Account: a}, resellers: s}
	if !a.ValidReseller() || !tenant.permits(owner.UID, "copy", false) || tenant.permits(1002, "copy", true) {
		t.Fatal("built-in grant")
	}
	previous := job.Job{UID: owner.UID, Grant: tenant.grantStamp(owner.UID)}
	if previous.Grant == "" || !tenant.ownsJob(owner.UID, previous) || tenant.ownsJob(a.UID, previous) {
		t.Fatal("unbound job")
	}
	s.current.Store(&access.ResellerPolicy{Revision: system.Token(), Defaults: account.ResellerRules{"copy": "never"}})
	if tenant.ownsJob(owner.UID, previous) || tenant.permits(owner.UID, "copy", true) || !tenant.permits(a.UID, "copy", true) || !tenant.permits(0, "copy", false) {
		t.Fatal("server policy leaked across roles")
	}
	a.ResellerRules = account.ResellerRules{"mysqlDownload": "allow"}
	if a.ValidReseller() {
		t.Fatal("unversioned exceptions")
	}
	a.ResellerVersion = system.Token()
	tenant.storage.Store(&a)
	if !a.ValidReseller() || !tenant.databasePermission(owner.UID, job.State{}, plan.MySQLEngine, true) || tenant.databasePermission(owner.UID, job.State{DatabaseRecovery: true}, plan.MySQLEngine, false) {
		t.Fatal("database rights not independent")
	}
	previous.Grant = tenant.grantStamp(owner.UID)
	next := a
	next.ResellerVersion = system.Token()
	tenant.storage.Store(&next)
	if tenant.ownsJob(owner.UID, previous) {
		t.Fatal("revoked receipt resurrected")
	}
	revoked := next
	revoked.Reseller = nil
	tenant.storage.Store(&revoked)
	if tenant.ownsJob(owner.UID, job.Job{UID: owner.UID}) {
		t.Fatal("unversioned history exposed to unbound user")
	}
	if revoked.ValidReseller() {
		t.Fatal("exceptions without an owner")
	}
}
