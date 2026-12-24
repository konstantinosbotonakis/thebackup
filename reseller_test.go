package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResellerRules(t *testing.T) {
	var p resellerPolicy
	script, err := os.ReadFile(filepath.Join("panel", "reseller.js"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, key := range resellerKeys {
		if seen[key] || !strings.Contains(string(script), key+":") {
			t.Fatalf("missing label or duplicate permission %q", key)
		}
		seen[key] = true
		if got, want := p.allows(nil, key, false), key == "browse" || key == "download" || key == "copy"; got != want {
			t.Fatalf("unexpected built-in default %q", key)
		}
		for _, tc := range []struct {
			global, local string
			want          bool
		}{
			{"allow", "", true}, {"allow", "deny", false}, {"deny", "", false}, {"deny", "allow", true}, {"never", "", false}, {"never", "allow", false},
		} {
			policy := resellerPolicy{Defaults: resellerRules{key: tc.global}}
			if key == "mysqlReplace" || key == "postgresReplace" {
				policy.Defaults[strings.TrimSuffix(key, "Replace")+"Restore"] = "allow"
			}
			if key == "mailRestrictions" {
				policy.Defaults["mailboxes"] = "allow"
			}
			overrides := resellerRules{}
			if tc.local != "" {
				overrides[key] = tc.local
			}
			if got := policy.allows(overrides, key, true); got != tc.want {
				t.Errorf("%s %+v got %v", key, tc, got)
			}
		}
	}
	if !p.allows(nil, "backup", true) || p.allows(nil, "admin", true) {
		t.Fatal("unrecognized permission or on-demand access")
	}
	for _, bad := range []resellerRules{{"admin": "allow"}, {"mail": "yes"}, {"mail": ""}} {
		if bad.valid(true) || bad.valid(false) {
			t.Fatal(bad)
		}
	}
	p.Defaults = resellerRules{"browse": "never"}
	if !p.Defaults.valid(true) || p.Defaults.valid(false) {
		t.Fatal("never is global only")
	}
	for _, key := range []string{"copy", "download", "original"} {
		if p.allows(resellerRules{key: "allow"}, key, true) {
			t.Fatal(key)
		}
	}
}

func TestResellerReceipts(t *testing.T) {
	owner := Identity{"partner", 1001, 1001, "/home/partner", "1"}
	a := Account{ID: token(), Identity: Identity{"alice", 1000, 1000, "/home/alice", "2"}, Reseller: &owner}
	s := &resellerStore{}
	tenant := &Tenant{repo: Repository{Account: a}, resellers: s}
	if !a.validReseller() || !tenant.permits(owner.UID, "copy", false) || tenant.permits(1002, "copy", true) {
		t.Fatal("built-in grant")
	}
	previous := Job{UID: owner.UID, Grant: tenant.grantStamp(owner.UID)}
	if previous.Grant == "" || !tenant.ownsJob(owner.UID, previous) || tenant.ownsJob(a.UID, previous) {
		t.Fatal("unbound job")
	}
	s.current.Store(&resellerPolicy{Revision: token(), Defaults: resellerRules{"copy": "never"}})
	if tenant.ownsJob(owner.UID, previous) || tenant.permits(owner.UID, "copy", true) || !tenant.permits(a.UID, "copy", true) || !tenant.permits(0, "copy", false) {
		t.Fatal("server policy leaked across roles")
	}
	a.ResellerRules = resellerRules{"mysqlDownload": "allow"}
	if a.validReseller() {
		t.Fatal("unversioned exceptions")
	}
	a.ResellerVersion = token()
	tenant.storage.Store(&a)
	if !a.validReseller() || !tenant.databasePermission(owner.UID, State{}, mysqlEngine, true) || tenant.databasePermission(owner.UID, State{DatabaseRecovery: true}, mysqlEngine, false) {
		t.Fatal("database rights not independent")
	}
	previous.Grant = tenant.grantStamp(owner.UID)
	next := a
	next.ResellerVersion = token()
	tenant.storage.Store(&next)
	if tenant.ownsJob(owner.UID, previous) {
		t.Fatal("revoked receipt resurrected")
	}
	revoked := next
	revoked.Reseller = nil
	tenant.storage.Store(&revoked)
	if tenant.ownsJob(owner.UID, Job{UID: owner.UID}) {
		t.Fatal("unversioned history exposed to unbound user")
	}
	if revoked.validReseller() {
		t.Fatal("exceptions without an owner")
	}
}
