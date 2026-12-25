package storage

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"

	"thebackup/internal/account"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestStoragePolicy(t *testing.T) {
	p := Policy{Name: "mirror", Root: "local", Mode: Active, Connections: 4, DiskLimit: 75}
	if !p.Valid("local") || p.Valid("s3") {
		t.Fatal("invalid backend limits")
	}
	for _, bad := range []Policy{
		{Name: "../../other", Mode: Active}, {Name: "local", Root: "ssh", Mode: Active}, {Name: "new", Root: "/backup", Mode: Active},
		{Name: "test", Mode: "bypass"}, {Name: "test", Mode: Active, Connections: 65}, {Name: "test", Mode: Active, DiskLimit: 101},
	} {
		if bad.Valid("local") {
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
	limits := func() Limits { return EffectiveLimits([]Rule{{Policy: p}}) }
	for _, action := range []string{"backup", "copy", "init"} {
		if !limits().needsUsage(action) || !limits().Blocked(CapacityReport{Total: 100, Available: 10}) {
			t.Fatal(action)
		}
	}
	if limits().needsUsage("prune") {
		t.Fatal("blocked cleanup")
	}
	testkit.Must(t, limits().Allow("prune"))
	p.Mode = ReadOnly
	for _, action := range []string{"backup", "copy", "tag", "init", "prune", "forget", "new-command"} {
		if limits().Allow(action) != Protected {
			t.Fatal(action)
		}
	}
	for _, action := range []string{"cat", "snapshots", "restore", "dump", "ls", "check", "stats"} {
		testkit.Must(t, limits().Allow(action))
	}
	p.Mode = Disabled
	if limits().Allow("restore") != Paused {
		t.Fatal("disabled storage opened")
	}
}
func TestStorageIdentityAndInspection(t *testing.T) {
	bin := os.Getenv("TEST_RESTIC")
	if bin == "" {
		t.Skip("requires restic")
	}
	root := t.TempDir()
	keyID := system.Token()
	r := Repository{Account: account.Account{Identity: account.Identity{Name: "alice"}, ID: keyID, Repo: filepath.Join(root, "repo")}, Work: root, Restic: bin, Key: filepath.Join(root, keyID+".key")}
	testkit.Must(t, os.WriteFile(r.Key, []byte(system.Token()), 0600))
	id, err := r.InitStorage(t.Context(), false)
	testkit.Must(t, err)
	r.RepositoryIDs = map[string]string{keyID: id}
	got, err := r.InspectStorage(t.Context())
	testkit.Must(t, err)
	if !got.Pinned || got.Points != 0 || got.Referenced != 0 {
		t.Fatal(got)
	}
	r.RepositoryIDs[keyID] = system.Token()
	if r.CheckWrite(t.Context(), "backup") != Mismatch {
		t.Fatal("substituted repository accepted")
	}
	if _, err = r.Snapshots(t.Context()); !errors.Is(err, Mismatch) {
		t.Fatal("catalogue accepted an unexpected repository identity", err)
	}
	r.RepositoryIDs = nil
	result, err := r.InspectStorage(t.Context())
	testkit.Must(t, err)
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
	testkit.Must(t, system.WriteJSON(filepath.Join(dir, "destinations"), map[string]string{"vault": base}))
	p := Rule{Policy{Name: "daily", Root: "vault", Mode: Active}, "sftp", Binding(Child(base, "daily"))}
	file := filepath.Join(dir, File)
	testkit.Must(t, system.WriteJSON(file, map[string]Rule{"daily": p}))
	profiles, err := ProfilesAt(dir)
	testkit.Must(t, err)
	if profiles["daily"] != "sftp:lab:/backups/thebackup-daily" {
		t.Fatal("wrong namespace")
	}
	testkit.Must(t, system.WriteJSON(filepath.Join(dir, "destinations"), map[string]string{"vault": "sftp:lab:/elsewhere"}))
	profiles, err = ProfilesAt(dir)
	testkit.Must(t, err)
	if profiles["daily"] != "" {
		t.Fatal("silent retarget")
	}
	p.Connections = -1
	testkit.Must(t, system.WriteJSON(file, map[string]Rule{"daily": p}))
	if _, err = ProfilesAt(dir); err == nil {
		t.Fatal("invalid policy")
	}
}
