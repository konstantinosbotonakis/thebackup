package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testHistoryAccount(name, created string) Account {
	key := token()
	return Account{Identity: Identity{Name: name, Created: created, UID: 1001, GID: 1001, Home: "/home/" + name}, Domain: "shop" + created + ".test", ID: key, Repo: "/repo/" + key, RepositoryIDs: map[string]string{key: token()}}
}
func TestHistoryRotation(t *testing.T) {
	old := testHistoryAccount("alice", "101")
	old.Reseller = &Identity{Name: "partner", UID: 1003, GID: 1003, Home: "/home/partner", Created: "91"}
	old.ResellerVersion = token()
	old.ResellerRules = resellerRules{"mysqlUsers": "allow"}
	second := testHistoryAccount("alice", "202")
	third := testHistoryAccount("alice", "303")
	now := time.Now()
	h := recoveryHold{Snapshot: token(), Policy: savedPolicy{OnDemand: true, Schedule: "00:33", MailboxRecovery: true}}
	view := historyView{Name: "alice", Live: &second.Identity, Changed: true, Entries: []historyIdentity{{ID: old.ID, Count: 12, Latest: now}}}
	got, err := rotateHistory(old, h, view, old.ID, &second, now)
	must(t, err)
	if got.ID != second.ID || got.Reseller != nil || len(got.History) != 1 || got.History[0].ID != old.ID || got.History[0].Count != 12 || got.History[0].Hold.Policy.Schedule != "00:33" {
		t.Fatal("split lost the old binding")
	}
	orphan := got.History[0].account()
	if orphan.Reseller != nil || !orphan.SeparateEnv || orphan.Held == nil || orphan.role(1001) != "" || orphan.role(1003) != "" {
		t.Fatal("history retained access")
	}
	view.Live = &third.Identity
	view.Entries[0].ID = second.ID
	latest, err := rotateHistory(got, recoveryHold{Snapshot: token()}, view, second.ID, &third, now)
	must(t, err)
	view.Entries[0].ID = third.ID
	review, err := rotateHistory(latest, recoveryHold{Snapshot: token()}, view, old.ID, nil, now)
	must(t, err)
	if review.Held == nil || review.ID != old.ID || review.Reseller != nil || len(review.History) != 2 || review.History[0].ID != third.ID || review.History[1].ID != second.ID {
		t.Fatal("incorrect reassignment")
	}
	duplicate := testHistoryAccount("alice", "303")
	duplicateView := historyView{Name: "alice", Live: &third.Identity, Changed: true, Entries: []historyIdentity{{ID: review.ID}}}
	if _, err = rotateHistory(review, *review.Held, duplicateView, review.ID, &duplicate, now); err != accountChanged {
		t.Fatal("created a second empty repository for a known live identity")
	}
	if latest.History[1].ID != old.ID || latest.History[0].ID != second.ID {
		t.Fatal("modified published history")
	}
	if _, err = rotateHistory(latest, h, view, token(), nil, now); err != missing {
		t.Fatal("foreign history")
	}
	view.Changed = false
	if _, err = rotateHistory(latest, h, view, latest.ID, &third, now); err == nil {
		t.Fatal("active record split")
	}
	view.Busy = true
	if _, err = rotateHistory(latest, h, view, old.ID, nil, now); err == nil {
		t.Fatal("busy switch")
	}
}
func TestHistoryValidation(t *testing.T) {
	current := testHistoryAccount("alice", "202")
	old := testHistoryAccount("alice", "101")
	key := token()
	old.Copies = []Replica{{"mirror", "/repo/second", key}}
	old.RepositoryIDs[key] = token()
	h := recoveryHold{Snapshot: token()}
	v := historyView{Name: old.Name, Live: &current.Identity, Changed: true, Entries: []historyIdentity{{ID: old.ID}}}
	a, err := rotateHistory(old, h, v, old.ID, &current, time.Now())
	must(t, err)
	if !a.validHistory() {
		t.Fatal("expected valid history")
	}
	encoded, err := json.Marshal(a)
	must(t, err)
	for _, breakIt := range []func(*Account){
		func(a *Account) { a.History[0].Name = "bob" },
		func(a *Account) { a.History[0].Created = "" },
		func(a *Account) { a.History[0].Repo = a.Repo },
		func(a *Account) { a.History[0].ID = a.ID },
		func(a *Account) { a.History[0].Copies[0].KeyID = a.ID },
		func(a *Account) { a.History[0].Copies[0].Repo = a.Repo },
		func(a *Account) { a.History[0].Hold.Snapshot = "invalid" },
		func(a *Account) { a.History[0].Hold.Policy.Schedule = "bad" },
		func(a *Account) { a.History = append(a.History, a.History[0]) },
		func(a *Account) { a.Directory = "/srv/reports" },
	} {
		var corrupt Account
		must(t, json.Unmarshal(encoded, &corrupt))
		breakIt(&corrupt)
		if corrupt.validHistory() {
			t.Fatal("ambiguous history accepted")
		}
	}
	if a.envFile() != "alice.env" || a.History[0].account().envFile() != old.ID+".env" {
		t.Fatal("environment alias")
	}
}
func TestHistoryReadBoundary(t *testing.T) {
	r := Repository{Account: testHistoryAccount("alice", "123"), historyOnly: true}
	for _, op := range []string{"forget", "unlock", "backup", "tag", "prune", "copy", "init", "restore", "check", ""} {
		if _, err := r.storageArgs(t.Context(), []string{op}); err != storageProtected {
			t.Fatalf("write %s: %v", op, err)
		}
	}
	for _, op := range []string{"ls", "snapshots", "dump", "cat"} {
		args, err := r.storageArgs(t.Context(), []string{op})
		must(t, err)
		if len(args) != 2 || args[1] != "--no-lock" {
			t.Fatal("repository lock requested")
		}
	}
	svc := Service{tenants: map[string]*Tenant{"alice": {repo: r}}}
	for _, action := range []string{"histories", "historyPoints", "historyBrowse", "separateHistory", "selectHistory"} {
		if _, err := svc.dispatch(t.Context(), Request{Action: action, Account: "alice"}, 1001); err != denied {
			t.Fatal(action, err)
		}
	}
	for _, state := range []Job{{State: "Queued"}, {State: "Running"}, {State: "Completed", CleanupUser: "unresolved"}, {Action: "restoreMissing", State: "Review"}, {Action: "restoreMissing", State: "Interrupted", Unconfirmed: true}} {
		if !historyBusy(State{Jobs: []Job{state}}) {
			t.Fatal("unsafe retirement")
		}
	}
	tenant := &Tenant{repo: r, retired: true}
	f, err := os.CreateTemp(t.TempDir(), "pending")
	must(t, err)
	defer f.Close()
	_, err = f.WriteString("private")
	must(t, err)
	if _, err = (&accountReader{source: f, tenant: tenant, uid: r.UID}).Read(make([]byte, 1)); err != denied {
		t.Fatal("stale transfer")
	}
}
func TestHistoryHoldAndProfile(t *testing.T) {
	r := Repository{Account: testHistoryAccount("alice", "101"), Work: t.TempDir()}
	state := State{OnDemand: true, Points: []Point{{ID: token()}}}
	h, err := holdFor(r, state)
	must(t, err)
	if !h.Policy.HadPoints || !h.Policy.OnDemand || !digest.MatchString(h.Snapshot) {
		t.Fatal("lost policy")
	}
	r.Repo = "/archive/primary"
	live := testHistoryAccount("alice", "202")
	v := historyView{Name: r.Name, Live: &live.Identity, Changed: true, Entries: []historyIdentity{{ID: r.ID}}}
	a, err := rotateHistory(r.Account, h, v, r.ID, &live, time.Now())
	must(t, err)
	s := Service{tenants: map[string]*Tenant{"alice": {repo: Repository{Account: a}}}}
	book := storageBook{profiles: map[string]storageProfile{"cold": {storagePolicy: storagePolicy{Name: "cold"}, base: "/archive"}}}
	view := s.storageView(book)
	if len(view.Profiles) != 1 || view.Profiles[0].Accounts != 1 || len(view.Repositories) != 1 {
		t.Fatal("history no longer protects storage")
	}
	b, err := json.Marshal(view)
	must(t, err)
	if strings.Contains(string(b), r.ID) || strings.Contains(string(b), filepath.Dir(r.Repo)) {
		t.Fatal("historical repository disclosed in active bindings")
	}
}
