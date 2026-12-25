package service

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/history"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func testHistoryAccount(name, created string) account.Account {
	key := system.Token()
	return account.Account{Identity: account.Identity{Name: name, Created: created, UID: 1001, GID: 1001, Home: "/home/" + name}, Domain: "shop" + created + ".test", ID: key, Repo: "/repo/" + key, RepositoryIDs: map[string]string{key: system.Token()}}
}
func TestHistoryRotation(t *testing.T) {
	old := testHistoryAccount("alice", "101")
	old.Reseller = &account.Identity{Name: "partner", UID: 1003, GID: 1003, Home: "/home/partner", Created: "91"}
	old.ResellerVersion = system.Token()
	old.ResellerRules = account.ResellerRules{"mysqlUsers": "allow"}
	second := testHistoryAccount("alice", "202")
	third := testHistoryAccount("alice", "303")
	now := time.Now()
	h := account.RecoveryHold{Snapshot: system.Token(), Policy: account.SavedPolicy{OnDemand: true, Schedule: "00:33", MailboxRecovery: true}}
	view := history.View{Name: "alice", Live: &second.Identity, Changed: true, Entries: []history.Identity{{ID: old.ID, Count: 12, Latest: now}}}
	got, err := history.RotateHistory(old, h, view, old.ID, &second, now)
	testkit.Must(t, err)
	if got.ID != second.ID || got.Reseller != nil || len(got.History) != 1 || got.History[0].ID != old.ID || got.History[0].Count != 12 || got.History[0].Hold.Policy.Schedule != "00:33" {
		t.Fatal("split lost the old binding")
	}
	orphan := got.History[0].Account()
	if orphan.Reseller != nil || !orphan.SeparateEnv || orphan.Held == nil || orphan.Role(1001) != "" || orphan.Role(1003) != "" {
		t.Fatal("history retained access")
	}
	view.Live = &third.Identity
	view.Entries[0].ID = second.ID
	latest, err := history.RotateHistory(got, account.RecoveryHold{Snapshot: system.Token()}, view, second.ID, &third, now)
	testkit.Must(t, err)
	view.Entries[0].ID = third.ID
	review, err := history.RotateHistory(latest, account.RecoveryHold{Snapshot: system.Token()}, view, old.ID, nil, now)
	testkit.Must(t, err)
	if review.Held == nil || review.ID != old.ID || review.Reseller != nil || len(review.History) != 2 || review.History[0].ID != third.ID || review.History[1].ID != second.ID {
		t.Fatal("incorrect reassignment")
	}
	duplicate := testHistoryAccount("alice", "303")
	duplicateView := history.View{Name: "alice", Live: &third.Identity, Changed: true, Entries: []history.Identity{{ID: review.ID}}}
	if _, err = history.RotateHistory(review, *review.Held, duplicateView, review.ID, &duplicate, now); err != refuse.AccountChanged {
		t.Fatal("created a second empty repository for a known live identity")
	}
	if latest.History[1].ID != old.ID || latest.History[0].ID != second.ID {
		t.Fatal("modified published history")
	}
	if _, err = history.RotateHistory(latest, h, view, system.Token(), nil, now); err != refuse.Missing {
		t.Fatal("foreign history")
	}
	view.Changed = false
	if _, err = history.RotateHistory(latest, h, view, latest.ID, &third, now); err == nil {
		t.Fatal("active record split")
	}
	view.Busy = true
	if _, err = history.RotateHistory(latest, h, view, old.ID, nil, now); err == nil {
		t.Fatal("busy switch")
	}
}
func TestHistoryValidation(t *testing.T) {
	current := testHistoryAccount("alice", "202")
	old := testHistoryAccount("alice", "101")
	key := system.Token()
	old.Copies = []account.Replica{{Label: "mirror", Repo: "/repo/second", KeyID: key}}
	old.RepositoryIDs[key] = system.Token()
	h := account.RecoveryHold{Snapshot: system.Token()}
	v := history.View{Name: old.Name, Live: &current.Identity, Changed: true, Entries: []history.Identity{{ID: old.ID}}}
	a, err := history.RotateHistory(old, h, v, old.ID, &current, time.Now())
	testkit.Must(t, err)
	if !a.ValidHistory() {
		t.Fatal("expected valid history")
	}
	encoded, err := json.Marshal(a)
	testkit.Must(t, err)
	for _, breakIt := range []func(*account.Account){
		func(a *account.Account) { a.History[0].Name = "bob" },
		func(a *account.Account) { a.History[0].Created = "" },
		func(a *account.Account) { a.History[0].Repo = a.Repo },
		func(a *account.Account) { a.History[0].ID = a.ID },
		func(a *account.Account) { a.History[0].Copies[0].KeyID = a.ID },
		func(a *account.Account) { a.History[0].Copies[0].Repo = a.Repo },
		func(a *account.Account) { a.History[0].Hold.Snapshot = "invalid" },
		func(a *account.Account) { a.History[0].Hold.Policy.Schedule = "bad" },
		func(a *account.Account) { a.History = append(a.History, a.History[0]) },
		func(a *account.Account) { a.Directory = "/srv/reports" },
	} {
		var corrupt account.Account
		testkit.Must(t, json.Unmarshal(encoded, &corrupt))
		breakIt(&corrupt)
		if corrupt.ValidHistory() {
			t.Fatal("ambiguous history accepted")
		}
	}
	if a.EnvFile() != "alice.env" || a.History[0].Account().EnvFile() != old.ID+".env" {
		t.Fatal("environment alias")
	}
}
func TestHistoryReadBoundary(t *testing.T) {
	r := storage.Repository{Account: testHistoryAccount("alice", "123"), HistoryOnly: true}
	for _, op := range []string{"forget", "unlock", "backup", "tag", "prune", "copy", "init", "restore", "check", ""} {
		if _, err := r.StorageArgs(t.Context(), []string{op}); err != storage.Protected {
			t.Fatalf("write %s: %v", op, err)
		}
	}
	for _, op := range []string{"ls", "snapshots", "dump", "cat"} {
		args, err := r.StorageArgs(t.Context(), []string{op})
		testkit.Must(t, err)
		if len(args) != 2 || args[1] != "--no-lock" {
			t.Fatal("repository lock requested")
		}
	}
	svc := Service{tenants: map[string]*Tenant{"alice": {repo: r}}}
	for _, action := range []string{"histories", "historyPoints", "historyBrowse", "separateHistory", "selectHistory"} {
		if _, err := svc.dispatch(t.Context(), Request{Action: action, Account: "alice"}, 1001); err != refuse.Denied {
			t.Fatal(action, err)
		}
	}
	for _, state := range []job.Job{{State: "Queued"}, {State: "Running"}, {State: "Completed", CleanupUser: "unresolved"}, {Action: "restoreMissing", State: "Review"}, {Action: "restoreMissing", State: "Interrupted", Unconfirmed: true}} {
		if !historyBusy(job.State{Jobs: []job.Job{state}}) {
			t.Fatal("unsafe retirement")
		}
	}
	tenant := &Tenant{repo: r, retired: true}
	f, err := os.CreateTemp(t.TempDir(), "pending")
	testkit.Must(t, err)
	defer f.Close()
	_, err = f.WriteString("private")
	testkit.Must(t, err)
	if _, err = (&accountReader{source: f, tenant: tenant, uid: r.UID}).Read(make([]byte, 1)); err != refuse.Denied {
		t.Fatal("stale transfer")
	}
}
func TestHistoryHoldAndProfile(t *testing.T) {
	r := storage.Repository{Account: testHistoryAccount("alice", "101"), Work: t.TempDir()}
	state := job.State{OnDemand: true, Points: []storage.Point{{ID: system.Token()}}}
	h, err := history.HoldFor(r, state)
	testkit.Must(t, err)
	if !h.Policy.HadPoints || !h.Policy.OnDemand || !system.Digest.MatchString(h.Snapshot) {
		t.Fatal("lost policy")
	}
	r.Repo = "/archive/primary"
	live := testHistoryAccount("alice", "202")
	v := history.View{Name: r.Name, Live: &live.Identity, Changed: true, Entries: []history.Identity{{ID: r.ID}}}
	a, err := history.RotateHistory(r.Account, h, v, r.ID, &live, time.Now())
	testkit.Must(t, err)
	s := Service{tenants: map[string]*Tenant{"alice": {repo: storage.Repository{Account: a}}}}
	book := storage.Book{Profiles: map[string]storage.Profile{"cold": {Policy: storage.Policy{Name: "cold"}, Base: "/archive"}}}
	view := s.storageView(book)
	if len(view.Profiles) != 1 || view.Profiles[0].Accounts != 1 || len(view.Repositories) != 1 {
		t.Fatal("history no longer protects storage")
	}
	b, err := json.Marshal(view)
	testkit.Must(t, err)
	if strings.Contains(string(b), r.ID) || strings.Contains(string(b), r.Repo) {
		t.Fatal("historical repository disclosed in active bindings")
	}
}
