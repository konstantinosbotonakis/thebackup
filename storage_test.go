package main

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestStoragePolicy(t *testing.T) {
	p := storagePolicy{Name: "mirror", Root: "local", Mode: storageActive, Connections: 4, DiskLimit: 75}
	if !p.valid("local") || p.valid("s3") {
		t.Fatal("invalid backend limits")
	}
	for _, bad := range []storagePolicy{
		{Name: "../../other", Mode: storageActive}, {Name: "local", Root: "ssh", Mode: storageActive}, {Name: "new", Root: "/backup", Mode: storageActive},
		{Name: "test", Mode: "bypass"}, {Name: "test", Mode: storageActive, Connections: 65}, {Name: "test", Mode: storageActive, DiskLimit: 101},
	} {
		if bad.valid("local") {
			t.Fatal("bad profile", bad)
		}
	}
	for _, u := range []storageUsage{{100, 25}, {101, 25}, {math.MaxUint64, math.MaxUint64 / 4}, {0, 0}} {
		if !u.reached(75) {
			t.Fatal("capacity guard", u)
		}
	}
	if (storageUsage{101, 26}).reached(75) || (storageUsage{100, 0}).reached(0) {
		t.Fatal("incorrect threshold")
	}
	limits := func() storageLimits { return effectiveLimits([]storageRule{{storagePolicy: p}}) }
	for _, action := range []string{"backup", "copy", "init"} {
		if !limits().needsUsage(action) || !limits().blocked(capacityReport{Total: 100, Available: 10}) {
			t.Fatal(action)
		}
	}
	if limits().needsUsage("prune") {
		t.Fatal("blocked cleanup")
	}
	must(t, limits().allow("prune"))
	p.Mode = storageReadOnly
	for _, action := range []string{"backup", "copy", "tag", "init", "prune", "forget", "new-command"} {
		if limits().allow(action) != storageProtected {
			t.Fatal(action)
		}
	}
	for _, action := range []string{"cat", "snapshots", "restore", "dump", "ls", "check", "stats"} {
		must(t, limits().allow(action))
	}
	p.Mode = storageDisabled
	if limits().allow("restore") != storagePaused {
		t.Fatal("disabled storage opened")
	}
}

func TestStorageScopeAndRedaction(t *testing.T) {
	base := "s3:https://storage.example.test/bucket/secretprefix"
	sub := storageChild(base, "east")
	root := storageRule{storagePolicy{Name: "store", Mode: storageActive}, "s3", storageBinding(base)}
	child := storageRule{storagePolicy{Name: "east", Root: "store", Mode: storageReadOnly}, "s3", storageBinding(sub)}
	rules := map[string]storageRule{"store": root, "east": child}
	if got := matchesStorage(rules, sub+"/alice"); !slices.Equal(got, []storageRule{child, root}) {
		t.Fatal("ancestor rule missing")
	}
	for _, repo := range []string{base + "2/alice", "s3:https://other.example.test/bucket/secretprefix/alice", "/srv/store"} {
		if len(matchesStorage(rules, repo)) != 0 {
			t.Fatal("unrelated repository")
		}
	}
	svc := Service{tenants: map[string]*Tenant{}}
	r := Repository{Account: Account{Identity: Identity{Name: "alice"}, Repo: sub + "/alice", ID: token()}}
	tnt := &Tenant{repo: r}
	svc.tenants["alice"] = tnt
	book := storageBook{profiles: map[string]storageProfile{"east": {storagePolicy: child.storagePolicy, base: sub, Type: "s3"}}}
	got := svc.storageView(book)
	data, err := json.Marshal(got)
	must(t, err)
	// The administrator sees the address. The digest that binds a policy to
	// it, keys and account IDs stay on the server.
	if len(got.Repositories) != 1 || got.Repositories[0].Destination != "east" || got.Repositories[0].Address != sub+"/alice" || got.Profiles[0].Address != sub {
		t.Fatal("wrong binding or address")
	}
	if strings.Contains(string(data), child.Binding) || strings.Contains(string(data), r.ID) {
		t.Fatal("leaked internal identity")
	}
	for repo, want := range map[string]string{"sftp://u:hidden@box/a": "sftp://u:xxxxx@box/a", "s3:https://id:hidden@s3.example.test/b": "s3:https://id:xxxxx@s3.example.test/b", "sftp:alias:/a": "sftp:alias:/a", "/srv/a": "/srv/a"} {
		if got := shownAddress(repo); got != want {
			t.Fatal(got)
		}
	}
	for _, action := range []string{"storage", "saveStorage", "removeStorage", "attachStorage", "encryptStorage", "checkStorage", "findAccounts", "readFound", "bringBack"} {
		for _, uid := range []uint32{22, 33} {
			if _, err := svc.dispatch(t.Context(), Request{Action: action, Account: "alice"}, uid); err != denied {
				t.Fatal("non-admin", action)
			}
		}
	}
	tnt.managing = true
	if tnt.request(Request{Action: "backup"}, 0, "Administrator", time.Now()) != busy {
		t.Fatal("queued during configuration")
	}
}
func TestStorageIdentityAndInspection(t *testing.T) {
	bin := os.Getenv("TEST_RESTIC")
	if bin == "" {
		t.Skip("requires restic")
	}
	root := t.TempDir()
	keyID := token()
	r := Repository{Account: Account{Identity: Identity{Name: "alice"}, ID: keyID, Repo: filepath.Join(root, "repo")}, Work: root, Restic: bin, Key: filepath.Join(root, keyID+".key")}
	must(t, os.WriteFile(r.Key, []byte(token()), 0600))
	id, err := r.initStorage(t.Context(), false)
	must(t, err)
	r.RepositoryIDs = map[string]string{keyID: id}
	got, err := r.inspectStorage(t.Context())
	must(t, err)
	if !got.Pinned || got.Points != 0 || got.Referenced != 0 {
		t.Fatal(got)
	}
	r.RepositoryIDs[keyID] = token()
	if r.checkWrite(t.Context(), "backup") != storageMismatch {
		t.Fatal("substituted repository accepted")
	}
	if _, err = r.snapshots(t.Context()); !errors.Is(err, storageMismatch) {
		t.Fatal("catalogue accepted an unexpected repository identity", err)
	}
	r.RepositoryIDs = nil
	result, err := r.inspectStorage(t.Context())
	must(t, err)
	if result.Pinned {
		t.Fatal("invented identity for legacy repository")
	}
}

func TestStoragePolicyFile(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root-owned config in the disposable Linux suite")
	}
	dir := t.TempDir()
	base := "sftp:lab:/backups"
	must(t, writeJSON(filepath.Join(dir, "destinations"), map[string]string{"vault": base}))
	p := storageRule{storagePolicy{Name: "daily", Root: "vault", Mode: storageActive}, "sftp", storageBinding(storageChild(base, "daily"))}
	file := filepath.Join(dir, storageFile)
	must(t, writeJSON(file, map[string]storageRule{"daily": p}))
	profiles, err := profilesAt(dir)
	must(t, err)
	if profiles["daily"] != "sftp:lab:/backups/thebackup-daily" {
		t.Fatal("wrong namespace")
	}
	must(t, writeJSON(filepath.Join(dir, "destinations"), map[string]string{"vault": "sftp:lab:/elsewhere"}))
	profiles, err = profilesAt(dir)
	must(t, err)
	if profiles["daily"] != "" {
		t.Fatal("silent retarget")
	}
	p.Connections = -1
	must(t, writeJSON(file, map[string]storageRule{"daily": p}))
	if _, err = profilesAt(dir); err == nil {
		t.Fatal("invalid policy")
	}
}

func TestStorageInspectionPreservesSchedules(t *testing.T) {
	now := time.Now()
	tenant, err := openTenant(Repository{Work: t.TempDir()})
	must(t, err)
	tenant.managing = true
	tenant.state.Schedule = "00:00"
	must(t, tenant.request(Request{Action: "scheduled", Enqueue: true}, 0, "Administrator", now))
	if len(tenant.state.Jobs) != 1 {
		t.Fatal("scheduled work lost")
	}
	job := tenant.state.Jobs[0]
	if run, err := tenant.claim(t.Context(), job.ID, now); err != nil || run != nil {
		t.Fatal("started during inspection")
	}
	tenant.managing = false
	run, err := tenant.claim(t.Context(), job.ID, now)
	must(t, err)
	if run == nil {
		t.Fatal("did not resume after inspection")
	}
	tenant.cancel()
}

func TestStorageEditDuringWrite(t *testing.T) {
	p := storagePolicy{Name: "archive", Mode: storageActive}
	b := storageBook{profiles: map[string]storageProfile{"archive": {storagePolicy: p, base: "/srv/approved", Type: "local", Version: "old"}}}
	svc := Service{tenants: map[string]*Tenant{"alice": {repo: Repository{Account: Account{Repo: "/srv/approved/alice"}}, state: State{Jobs: []Job{{State: "Running"}}}}}}
	p.Mode = storageDisabled
	if err := svc.editStorage(b, Request{Profile: &p, Approval: "old"}); err != busy {
		t.Fatal("changed policy mid-write", err)
	}
}

func TestCopyDownloadBoundToAdministrator(t *testing.T) {
	r := Repository{Account: Account{Identity: Identity{Name: "alice", UID: 22}, ID: token(), Repo: "/srv/primary", Copies: []Replica{{Label: "mirror", KeyID: token(), Repo: "/srv/mirror"}}}, Work: t.TempDir()}
	tnt, err := openTenant(r)
	must(t, err)
	q := Request{Action: "downloadArchive", ID: token(), Target: "mirror", Path: "homedir", Format: gzipTar}
	tnt.state.Points = []Point{{ID: q.ID, Account: true}}
	for _, uid := range []uint32{22, 33} {
		if tnt.request(q, uid, "Account", time.Now()) != denied {
			t.Fatal("customer could select a secondary")
		}
	}
	q.Target = "missing"
	if tnt.request(q, 0, "Administrator", time.Now()) != missing {
		t.Fatal("unknown copy accepted")
	}
	q.Target = "mirror"
	tnt.state.Points = nil
	must(t, tnt.request(q, 0, "Administrator", time.Now()))
	if got := tnt.view().Jobs[0]; got.Point != q.ID || got.Target != "mirror" || got.UID != 0 {
		t.Fatal("secondary identity lost")
	}
}
