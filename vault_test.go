package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVaultPortableState(t *testing.T) {
	id, original := token(), token()
	now := time.Date(2026, 12, 24, 17, 30, 0, 0, time.UTC)
	s := State{Schedule: "01:00", Retention: Retention{Last: 2}, OnDemand: true, OriginalRestore: true, DatabaseRecovery: true, MailRecovery: true,
		Plans:  []BackupPlan{{Name: "Daily", ID: token(), Scope: CaptureScope{Parts: []string{"home"}}, Times: []Trigger{{At: "08:00", Last: "yesterday", Calendar: Calendar{Zone: "UTC"}}}}},
		Points: []Point{{ID: id, Original: original}}, Notes: map[string]Annotation{id: {Pinned: true, Note: "keep"}},
		Jobs:      []Job{{ID: token(), Action: "restoreDatabase", State: "Queued", Path: "not-portable", CleanupUser: "ephemeral-user"}},
		LastAlert: now, LastRequest: now, Checked: now}
	p := portable(s)
	must(t, p.validate(Account{}))
	b, err := json.Marshal(p)
	must(t, err)
	for _, word := range []string{"ephemeral-user", "not-portable", "Queued", "yesterday", "LastRequest", "Checked", "LastAlert"} {
		if strings.Contains(string(b), word) {
			t.Fatalf("transient field included: %s", word)
		}
	}
	if s.Plans[0].Times[0].Last != "yesterday" {
		t.Fatal("backup altered live schedule")
	}
	newID := token()
	resumed := p.resume(now, []Point{{ID: newID, Original: original}}, token())
	if !resumed.ExpiryHold || !resumed.Notes[newID].Pinned || resumed.Notes[newID].Note != "keep" || !resumed.DatabaseRecovery || len(resumed.Jobs) != 0 {
		t.Fatal("incorrect restore")
	}
	if p.Plans[0].Times[0].Last != "" {
		t.Fatal("mutated recovery approval")
	}
	if _, due := resumed.due(now); due {
		t.Fatal("outage slot replayed")
	}
	if _, due := resumed.due(now.Add(24 * time.Hour)); !due {
		t.Fatal("next run missed")
	}
}

func TestVaultPolicyValidation(t *testing.T) {
	bad := []savedPolicy{
		{Schedule: "24:00"}, {Calendar: Calendar{Zone: "local/invalid"}}, {Retention: Retention{Last: 1}},
		{AlertEmail: "unsafe\nrecipient"}, {Notes: map[string]Annotation{"latest": {Pinned: true}}},
		{Origins: map[string]string{token(): token()}},
		{Plans: []BackupPlan{{ID: token(), Name: "bad", Scope: CaptureScope{Parts: []string{"home"}, Include: []string{"../escape"}}}}},
		{Plans: []BackupPlan{{ID: token(), Name: "unknown", Scope: CaptureScope{Parts: []string{"unsafe"}}}}},
	}
	for i, p := range bad {
		if p.validate(Account{}) == nil {
			t.Errorf("accepted invalid policy %d", i)
		}
	}
	if (savedPolicy{MailRecovery: true}).validate(Account{Directory: "/srv/lab"}) == nil {
		t.Fatal("directory accepted mailbox access")
	}
}

func TestHeldAccountsRejectWork(t *testing.T) {
	r := Repository{Account: Account{Identity: Identity{Name: "alice", UID: 1001}, Held: &recoveryHold{Snapshot: token()}}, Work: t.TempDir()}
	must(t, os.WriteFile(filepath.Join(r.Work, "state.json"), []byte("stale data"), 0600))
	tenant, err := openTenant(r)
	must(t, err)
	if r.role(1001) != "" || tenant.view().active() {
		t.Fatal("quarantine escaped")
	}
	for _, q := range []Request{{Action: "scheduled"}, {Action: "backup"}, {Action: "resumeExpiry", ID: "alice"}, {Action: "policy"}, {Action: "check"}, {Action: "index"}} {
		if err := tenant.request(q, 0, "Administrator", time.Now()); err != onHold {
			t.Fatalf("accepted %s", q.Action)
		}
	}
	if _, err := tenant.execute(context.Background(), &Job{Action: "backup"}); err != denied {
		t.Fatal("executed stale job")
	}
}

func TestRebuildIdentity(t *testing.T) {
	point := Point{ID: token(), Original: token(), Tree: token(), Group: "group", Partial: true}
	copy := point
	copy.ID = token()
	must(t, verifyRebuild([]Point{point}, []Point{copy}))
	for _, mutate := range []func(*Point){
		func(p *Point) { p.Tree = token() }, func(p *Point) { p.Original = token() }, func(p *Point) { p.Partial = false }, func(p *Point) { p.Group = "other" },
	} {
		other := copy
		mutate(&other)
		if verifyRebuild([]Point{point}, []Point{other}) == nil {
			t.Fatal("accepted different snapshot")
		}
	}
	if verifyRebuild(nil, nil) == nil || verifyRebuild([]Point{point}, []Point{copy, copy}) == nil {
		t.Fatal("bad inventory accepted")
	}
}

func TestVaultSchedule(t *testing.T) {
	now := time.Date(2026, 12, 24, 8, 30, 0, 0, time.FixedZone("lab", 7200))
	cfg := vaultSchedule{vaultStatus: vaultStatus{Configured: true, Schedule: "06:30"}}
	if cfg.due(now.Add(-time.Minute)) || !cfg.due(now) {
		t.Fatal("UTC schedule mismatch")
	}
	cfg.LastSlot = "2026-12-24"
	if cfg.due(now) || !cfg.due(now.Add(24*time.Hour)) {
		t.Fatal("duplicate or missed daily vault job")
	}
	cfg.Schedule = ""
	if cfg.due(now.Add(48 * time.Hour)) {
		t.Fatal("manual-only configuration triggered")
	}
	cfg.Status = "Queued"
	if !cfg.due(now) {
		t.Fatal("explicit request lost")
	}
	s := Service{}
	for _, action := range []string{"vaultBackup", "vaultStatus", "vaultSchedule"} {
		if _, err := s.vaultAction(Request{Action: action}, 1000); err != denied {
			t.Fatal("non-admin vault access")
		}
	}
}

func TestExpiryRequiresAReviewOfUnmatchedPins(t *testing.T) {
	r := Repository{Account: Account{Identity: Identity{Name: "sample"}}, Work: t.TempDir()}
	tenant, err := openTenant(r)
	must(t, err)
	tenant.state = State{ExpiryHold: true, Notes: map[string]Annotation{token(): {Pinned: true}}}
	q := Request{Action: "resumeExpiry", ID: "sample"}
	if tenant.request(q, 0, "Administrator", time.Now()) == nil || !tenant.view().ExpiryHold {
		t.Fatal("unmatched pin ignored")
	}
	q.AcknowledgeMissingPins = true
	if tenant.request(q, 99, "Account", time.Now()) != denied {
		t.Fatal("unprivileged expiry release")
	}
	must(t, tenant.request(q, 0, "Administrator", time.Now()))
	if tenant.view().ExpiryHold {
		t.Fatal("explicit release failed")
	}
}

func TestVaultFileIntegrity(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires private root-owned files in the disposable Linux suite")
	}
	dir := t.TempDir()
	must(t, os.Chmod(dir, 0700))
	a := Account{Identity: Identity{Name: "sample", UID: 1002, GID: 1002, Home: "/home/sample", Created: "1"}, ID: token(), Repo: "/storage/sample"}
	must(t, writeJSON(filepath.Join(dir, "sample.json"), a))
	key := a.ID + ".key"
	must(t, os.WriteFile(filepath.Join(dir, key), []byte(token()), 0600))
	m := vaultManifest{Schema: 1, Created: time.Now(), Policies: map[string]savedPolicy{a.ID: {}}, Files: map[string]string{}}
	for _, name := range []string{"sample.json", key} {
		sum, err := fileDigest(filepath.Join(dir, name))
		must(t, err)
		m.Files[name] = sum
	}
	manifest := filepath.Join(dir, manifestName)
	must(t, writeJSON(manifest, m))
	_, accounts, err := readVault(dir)
	must(t, err)
	if len(accounts) != 1 || accounts[0].ID != a.ID {
		t.Fatal("valid vault not recognised")
	}
	reject := func() {
		t.Helper()
		if _, _, err := readVault(dir); err == nil {
			t.Fatal("unsafe or corrupted vault accepted")
		}
	}
	rulesPath := filepath.Join(dir, resellerFile)
	for _, rule := range []string{"unknown", "never"} {
		must(t, writeJSON(rulesPath, resellerPolicy{Revision: token(), Defaults: resellerRules{"copy": rule}}))
		sum, err := fileDigest(rulesPath)
		must(t, err)
		m.Files[resellerFile] = sum
		must(t, writeJSON(manifest, m))
		if rule == "unknown" {
			reject()
		} else {
			_, _, err = readVault(dir)
			must(t, err)
		}
	}
	// A checksum alone cannot make a malformed or duplicate provider rule valid.
	policy := testConditions(t)
	store := func(p conditionPolicy) {
		t.Helper()
		path := filepath.Join(dir, conditionsFile)
		must(t, writeJSON(path, p))
		sum, err := fileDigest(path)
		must(t, err)
		m.Files[conditionsFile] = sum
		must(t, writeJSON(manifest, m))
	}
	store(policy)
	_, _, err = readVault(dir)
	must(t, err)
	store(conditionPolicy{})
	reject()
	duplicate := testConditions(t)
	duplicate.Items[1].ID = duplicate.Items[0].ID
	store(duplicate)
	reject()
	store(policy)
	bad := m
	bad.Schema = 99
	must(t, writeJSON(manifest, bad))
	reject()
	bad = m
	bad.Policies = map[string]savedPolicy{token(): {}}
	must(t, writeJSON(manifest, bad))
	reject()
	must(t, writeJSON(manifest, m))
	must(t, os.Chmod(filepath.Join(dir, key), 0644))
	reject()
	must(t, os.Chmod(filepath.Join(dir, key), 0600))
	extra := filepath.Join(dir, "extra")
	must(t, os.WriteFile(extra, []byte("unexpected"), 0600))
	reject()
	must(t, os.Remove(extra))
	must(t, os.Symlink(filepath.Join(dir, key), extra))
	reject()
	must(t, os.Remove(extra))
	must(t, os.WriteFile(filepath.Join(dir, key), []byte(token()), 0600))
	reject()
	must(t, os.Remove(filepath.Join(dir, key)))
	reject()
}
