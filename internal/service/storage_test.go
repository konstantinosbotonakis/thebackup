package service

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestStorageScopeAndRedaction(t *testing.T) {
	base := "s3:https://storage.example.test/bucket/secretprefix"
	sub := storage.Child(base, "east")
	root := storage.Rule{Policy: storage.Policy{Name: "store", Mode: storage.Active}, Backend: "s3", Binding: storage.Binding(base)}
	child := storage.Rule{Policy: storage.Policy{Name: "east", Root: "store", Mode: storage.ReadOnly}, Backend: "s3", Binding: storage.Binding(sub)}
	rules := map[string]storage.Rule{"store": root, "east": child}
	if got := storage.MatchesStorage(rules, sub+"/alice"); !slices.Equal(got, []storage.Rule{child, root}) {
		t.Fatal("ancestor rule missing")
	}
	for _, repo := range []string{base + "2/alice", "s3:https://other.example.test/bucket/secretprefix/alice", "/srv/store"} {
		if len(storage.MatchesStorage(rules, repo)) != 0 {
			t.Fatal("unrelated repository")
		}
	}
	svc := Service{tenants: map[string]*Tenant{}}
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice"}, Repo: sub + "/alice", ID: system.Token()}}
	tnt := &Tenant{repo: r}
	svc.tenants["alice"] = tnt
	book := storage.Book{Profiles: map[string]storage.Profile{"east": {Policy: child.Policy, Base: sub, Type: "s3"}}}
	got := svc.storageView(book)
	data, err := json.Marshal(got)
	testkit.Must(t, err)
	// The administrator sees the address. The digest that binds a policy to
	// it, keys and account IDs stay on the server.
	if len(got.Repositories) != 1 || got.Repositories[0].Destination != "east" || got.Repositories[0].Address != sub+"/alice" || got.Profiles[0].Address != sub {
		t.Fatal("wrong binding or address")
	}
	if strings.Contains(string(data), child.Binding) || strings.Contains(string(data), r.ID) {
		t.Fatal("leaked internal identity")
	}
	for repo, want := range map[string]string{"sftp://u:hidden@box/a": "sftp://u:xxxxx@box/a", "s3:https://id:hidden@s3.example.test/b": "s3:https://id:xxxxx@s3.example.test/b", "sftp:alias:/a": "sftp:alias:/a", "/srv/a": "/srv/a"} {
		if got := storage.ShownAddress(repo); got != want {
			t.Fatal(got)
		}
	}
	for _, action := range []string{"storage", "saveStorage", "removeStorage", "attachStorage", "encryptStorage", "checkStorage", "findAccounts", "readFound", "bringBack"} {
		for _, uid := range []uint32{22, 33} {
			if _, err := svc.dispatch(t.Context(), Request{Action: action, Account: "alice"}, uid); err != refuse.Denied {
				t.Fatal("non-admin", action)
			}
		}
	}
	tnt.managing = true
	if tnt.request(Request{Action: "backup"}, 0, "Administrator", time.Now()) != refuse.Busy {
		t.Fatal("queued during configuration")
	}
}

func TestStorageInspectionPreservesSchedules(t *testing.T) {
	now := time.Now()
	tenant, err := openTenant(storage.Repository{Work: t.TempDir()})
	testkit.Must(t, err)
	tenant.managing = true
	tenant.state.Schedule = "00:00"
	testkit.Must(t, tenant.request(Request{Action: "scheduled", Enqueue: true}, 0, "Administrator", now))
	if len(tenant.state.Jobs) != 1 {
		t.Fatal("scheduled work lost")
	}
	job := tenant.state.Jobs[0]
	if run, err := tenant.claim(t.Context(), job.ID, now); err != nil || run != nil {
		t.Fatal("started during inspection")
	}
	tenant.managing = false
	run, err := tenant.claim(t.Context(), job.ID, now)
	testkit.Must(t, err)
	if run == nil {
		t.Fatal("did not resume after inspection")
	}
	tenant.cancel()
}

func TestStorageEditDuringWrite(t *testing.T) {
	p := storage.Policy{Name: "archive", Mode: storage.Active}
	b := storage.Book{Profiles: map[string]storage.Profile{"archive": {Policy: p, Base: "/srv/approved", Type: "local", Version: "old"}}}
	svc := Service{tenants: map[string]*Tenant{"alice": {repo: storage.Repository{Account: account.Account{Repo: "/srv/approved/alice"}}, state: job.State{Jobs: []job.Job{{State: "Running"}}}}}}
	p.Mode = storage.Disabled
	if err := svc.saveProfile(b, p, profileChange{Approval: "old"}); err != refuse.Busy {
		t.Fatal("changed policy mid-write", err)
	}
}

func TestCopyDownloadBoundToAdministrator(t *testing.T) {
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice", UID: 22}, ID: system.Token(), Repo: "/srv/primary", Copies: []account.Replica{{Label: "mirror", KeyID: system.Token(), Repo: "/srv/mirror"}}}, Work: t.TempDir()}
	tnt, err := openTenant(r)
	testkit.Must(t, err)
	q := Request{Action: "downloadArchive", ID: system.Token(), Target: "mirror", Path: "homedir", Format: plan.GzipTar}
	tnt.state.Points = []storage.Point{{ID: q.ID, Account: true}}
	for _, uid := range []uint32{22, 33} {
		if tnt.request(q, uid, "Account", time.Now()) != refuse.Denied {
			t.Fatal("customer could select a secondary")
		}
	}
	q.Target = "missing"
	if tnt.request(q, 0, "Administrator", time.Now()) != refuse.Missing {
		t.Fatal("unknown copy accepted")
	}
	q.Target = "mirror"
	tnt.state.Points = nil
	testkit.Must(t, tnt.request(q, 0, "Administrator", time.Now()))
	if got := tnt.view().Jobs[0]; got.Point != q.ID || got.Target != "mirror" || got.UID != 0 {
		t.Fatal("secondary identity lost")
	}
}

// Removing a storage place holds up the queue. It must not ask the disks, or a
// network mount without its server would stop every backup.
func TestDiskSpaceOnlyForThePage(t *testing.T) {
	dir := t.TempDir()
	book := storage.Book{Profiles: map[string]storage.Profile{"nas": {Policy: storage.Policy{Name: "nas"}, Base: dir, Type: "local"}}}
	view := (&Service{}).storageView(book)
	if view.Profiles[0].Usage != nil {
		t.Fatal("asked the disk")
	}
	measureLocal(&view)
	if view.Profiles[0].Usage == nil {
		t.Fatal("the page shows no free space")
	}
}

// Nobody would notice that accounts created later stay without backups.
func TestPlaceOfNewAccountsStays(t *testing.T) {
	policy := storage.Policy{Name: "nas", Mode: storage.Active}
	child := storage.Policy{Name: "nightly", Root: "nas", Mode: storage.Active}
	book := storage.Book{Rules: map[string]storage.Rule{"nightly": {Policy: child}}, Profiles: map[string]storage.Profile{
		"nas":     {Policy: policy, Base: "/srv/nas", Type: "local", Version: "seen"},
		"nightly": {Policy: child, Base: "/srv/other/thebackup-nightly", Type: "local", Version: "seen"},
	}}
	s := &Service{}
	s.newAccounts.rule = &backupStart{Destination: "nightly"}
	if err := s.removeProfile(book, child, profileChange{Approval: "seen"}); err != newAccountsHere {
		t.Error("the subfolder went away", err)
	}
	delete(book.Profiles, "nightly")
	s.newAccounts.rule = &backupStart{Destination: "nas"}
	if err := s.removeLocation(book, locationName{"nas", "seen"}); err != newAccountsHere {
		t.Error("the location went away", err)
	}
}
