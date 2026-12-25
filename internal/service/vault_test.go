package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/recovery"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestHeldAccountsRejectWork(t *testing.T) {
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice", UID: 1001}, Held: &account.RecoveryHold{Snapshot: system.Token()}}, Work: t.TempDir()}
	testkit.Must(t, os.WriteFile(filepath.Join(r.Work, "state.json"), []byte("stale data"), 0600))
	tenant, err := openTenant(r)
	testkit.Must(t, err)
	if r.Role(1001) != "" || active(tenant.view()) {
		t.Fatal("quarantine escaped")
	}
	for _, q := range []Request{{Action: "scheduled"}, {Action: "backup"}, {Action: "resumeExpiry", ID: "alice"}, {Action: "policy"}, {Action: "check"}, {Action: "index"}} {
		if err := tenant.request(q, 0, "Administrator", time.Now()); err != account.OnHold {
			t.Fatalf("accepted %s", q.Action)
		}
	}
	if _, err := tenant.execute(context.Background(), &job.Job{Action: "backup"}); err != refuse.Denied {
		t.Fatal("executed stale job")
	}
}

func TestVaultSchedule(t *testing.T) {
	now := time.Date(2026, 12, 24, 8, 30, 0, 0, time.FixedZone("lab", 7200))
	cfg := recovery.VaultSchedule{VaultStatus: recovery.VaultStatus{Configured: true, Schedule: "06:30"}}
	if cfg.Due(now.Add(-time.Minute)) || !cfg.Due(now) {
		t.Fatal("UTC schedule mismatch")
	}
	cfg.LastSlot = "2026-12-24"
	if cfg.Due(now) || !cfg.Due(now.Add(24*time.Hour)) {
		t.Fatal("duplicate or missed daily vault job")
	}
	cfg.Schedule = ""
	if cfg.Due(now.Add(48 * time.Hour)) {
		t.Fatal("manual-only configuration triggered")
	}
	cfg.Status = "Queued"
	if !cfg.Due(now) {
		t.Fatal("explicit request lost")
	}
	s := Service{}
	for _, action := range []string{"vaultBackup", "vaultStatus", "vaultSchedule"} {
		if _, err := s.dispatch(t.Context(), Request{Action: action}, 1000); err != refuse.Denied {
			t.Fatal("non-admin vault access")
		}
	}
}

func TestExpiryRequiresAReviewOfUnmatchedPins(t *testing.T) {
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "sample"}}, Work: t.TempDir()}
	tenant, err := openTenant(r)
	testkit.Must(t, err)
	tenant.state = job.State{ExpiryHold: true, Notes: map[string]plan.Annotation{system.Token(): {Pinned: true}}}
	q := Request{Action: "resumeExpiry", ID: "sample"}
	if tenant.request(q, 0, "Administrator", time.Now()) == nil || !tenant.view().ExpiryHold {
		t.Fatal("unmatched pin ignored")
	}
	q.AcknowledgeMissingPins = true
	if tenant.request(q, 99, "Account", time.Now()) != refuse.Denied {
		t.Fatal("unprivileged expiry release")
	}
	testkit.Must(t, tenant.request(q, 0, "Administrator", time.Now()))
	if tenant.view().ExpiryHold {
		t.Fatal("explicit release failed")
	}
}

func TestVaultFileIntegrity(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires private root-owned files in the disposable Linux suite")
	}
	dir := t.TempDir()
	testkit.Must(t, os.Chmod(dir, 0700))
	a := account.Account{Identity: account.Identity{Name: "sample", UID: 1002, GID: 1002, Home: "/home/sample", Created: "1"}, ID: system.Token(), Repo: "/storage/sample"}
	testkit.Must(t, system.WriteJSON(filepath.Join(dir, "sample.json"), a))
	key := a.ID + ".key"
	testkit.Must(t, os.WriteFile(filepath.Join(dir, key), []byte(system.Token()), 0600))
	m := recovery.VaultManifest{Schema: 1, Created: time.Now(), Policies: map[string]account.SavedPolicy{a.ID: {}}, Files: map[string]string{}}
	for _, name := range []string{"sample.json", key} {
		sum, err := account.FileDigest(filepath.Join(dir, name))
		testkit.Must(t, err)
		m.Files[name] = sum
	}
	manifest := filepath.Join(dir, recovery.ManifestName)
	testkit.Must(t, system.WriteJSON(manifest, m))
	_, accounts, err := recovery.ReadVault(dir)
	testkit.Must(t, err)
	if len(accounts) != 1 || accounts[0].ID != a.ID {
		t.Fatal("valid vault not recognised")
	}
	reject := func() {
		t.Helper()
		if _, _, err := recovery.ReadVault(dir); err == nil {
			t.Fatal("unsafe or corrupted vault accepted")
		}
	}
	rulesPath := filepath.Join(dir, access.ResellerFile)
	for _, rule := range []string{"unknown", "never"} {
		testkit.Must(t, system.WriteJSON(rulesPath, access.ResellerPolicy{Revision: system.Token(), Defaults: account.ResellerRules{"copy": rule}}))
		sum, err := account.FileDigest(rulesPath)
		testkit.Must(t, err)
		m.Files[access.ResellerFile] = sum
		testkit.Must(t, system.WriteJSON(manifest, m))
		if rule == "unknown" {
			reject()
		} else {
			_, _, err = recovery.ReadVault(dir)
			testkit.Must(t, err)
		}
	}
	// A checksum alone cannot make a malformed or duplicate provider rule valid.
	policy := testConditions(t)
	store := func(p access.ConditionPolicy) {
		t.Helper()
		path := filepath.Join(dir, access.ConditionsFile)
		testkit.Must(t, system.WriteJSON(path, p))
		sum, err := account.FileDigest(path)
		testkit.Must(t, err)
		m.Files[access.ConditionsFile] = sum
		testkit.Must(t, system.WriteJSON(manifest, m))
	}
	store(policy)
	_, _, err = recovery.ReadVault(dir)
	testkit.Must(t, err)
	store(access.ConditionPolicy{})
	reject()
	duplicate := testConditions(t)
	duplicate.Items[1].ID = duplicate.Items[0].ID
	store(duplicate)
	reject()
	store(policy)
	bad := m
	bad.Schema = 99
	testkit.Must(t, system.WriteJSON(manifest, bad))
	reject()
	bad = m
	bad.Policies = map[string]account.SavedPolicy{system.Token(): {}}
	testkit.Must(t, system.WriteJSON(manifest, bad))
	reject()
	testkit.Must(t, system.WriteJSON(manifest, m))
	testkit.Must(t, os.Chmod(filepath.Join(dir, key), 0644))
	reject()
	testkit.Must(t, os.Chmod(filepath.Join(dir, key), 0600))
	extra := filepath.Join(dir, "extra")
	testkit.Must(t, os.WriteFile(extra, []byte("unexpected"), 0600))
	reject()
	testkit.Must(t, os.Remove(extra))
	testkit.Must(t, os.Symlink(filepath.Join(dir, key), extra))
	reject()
	testkit.Must(t, os.Remove(extra))
	testkit.Must(t, os.WriteFile(filepath.Join(dir, key), []byte(system.Token()), 0600))
	reject()
	testkit.Must(t, os.Remove(filepath.Join(dir, key)))
	reject()
}
