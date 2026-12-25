package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/monitor"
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
		if _, err := s.vaultAction(Request{Action: action}, 1000); err != refuse.Denied {
			t.Fatal("non-admin vault access")
		}
	}
}

func TestVaultNews(t *testing.T) {
	now := time.Date(2026, 12, 24, 2, 30, 0, 0, time.UTC)
	file := filepath.Join(t.TempDir(), "vault-failure")
	var sent []string
	var refused error
	send := func(_ context.Context, mail string) error {
		if refused == nil {
			sent = append(sent, mail)
		}
		return refused
	}
	news := newVaultNews(file, send)
	step := func(name, to, status string, after time.Duration, want int) {
		t.Helper()
		_ = news.tell(t.Context(), to, status, now, now.Add(after))
		if len(sent) != want {
			t.Fatalf("%s: %d messages, want %d", name, len(sent), want)
		}
	}
	const ops = "ops@example.invalid"
	step("a vault that works", ops, "Completed", 0, 0)
	step("nobody to tell", "", "Failed", 0, 0)
	step("the first failure", ops, "Failed", 0, 1)
	step("the same failure", ops, "Failed", time.Minute, 1)
	step("the next night", ops, "Failed", 24*time.Hour, 1)
	step("an update under way", ops, "Running", 48*time.Hour, 1)
	news = newVaultNews(file, send)
	step("after a restart", ops, "Failed", 48*time.Hour, 1)
	step("works again", ops, "Completed", 49*time.Hour, 2)
	step("still works", ops, "Completed", 72*time.Hour, 2)
	if !strings.Contains(sent[0], "was not updated at 2026-12-24T02:30:00Z") || !strings.Contains(sent[0], "δεν ενημερώθηκε (2026-12-24T02:30:00Z)") || !strings.Contains(sent[1], "was updated at") || !strings.HasPrefix(sent[1], "To: "+ops) {
		t.Fatalf("%q", sent)
	}
	refused = errors.New("spool is full")
	step("mail refused", ops, "Failed", 73*time.Hour, 2)
	refused = nil
	step("too early for another try", ops, "Failed", 73*time.Hour+time.Minute, 2)
	step("another try", ops, "Failed", 73*time.Hour+5*time.Minute, 3)
	step("the address is gone", "", "Completed", 74*time.Hour, 3)
	step("a new failure", ops, "Failed", 75*time.Hour, 4)
	// A full disk cannot save the note. The running service remembers.
	news = newVaultNews(filepath.Join(t.TempDir(), "missing", "vault-failure"), send)
	step("first failure on a full disk", ops, "Failed", 76*time.Hour, 5)
	step("same failure on a full disk", ops, "Failed", 77*time.Hour, 5)
	step("space again", ops, "Completed", 78*time.Hour, 6)
}

func TestVaultMailStaysOff(t *testing.T) {
	var m monitorService
	m.config = monitor.Delivery{Email: "ops@example.invalid"}
	if m.recipient() != "" {
		t.Fatal("wrote to the address of the old server after an import")
	}
	m.config.Frequency = "daily"
	if m.recipient() != m.config.Email {
		t.Fatal("no recipient")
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
