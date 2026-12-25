package storage

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// A backup that fails must not stay in the repository. Nobody would see it,
// expiry would skip it, and its space would never come back.
func TestFailedBackupLeavesNothing(t *testing.T) {
	bin := os.Getenv("TEST_RESTIC")
	if bin == "" {
		t.Skip("requires restic")
	}
	if os.Geteuid() == 0 {
		t.Skip("root can read every file")
	}
	root := t.TempDir()
	r := Repository{Account: account.Account{Identity: account.Identity{Name: "alice"}, ID: system.Token(), Repo: filepath.Join(root, "repo")}, Work: root, Restic: bin, Key: filepath.Join(root, "key")}
	testkit.Must(t, os.WriteFile(r.Key, []byte(system.Token()), 0600))
	ctx := t.Context()
	testkit.Must(t, r.Run(ctx, root, nil, "init"))
	stage := filepath.Join(root, "stage")
	testkit.Must(t, os.MkdirAll(filepath.Join(stage, "homedir"), 0700))
	testkit.Must(t, os.WriteFile(filepath.Join(stage, "homedir", "index.php"), []byte("saved"), 0600))
	all := func() []struct{ Tags []string } {
		t.Helper()
		var out system.Bounded
		var found []struct{ Tags []string }
		testkit.Must(t, r.Run(ctx, root, &out, "snapshots", "--json"))
		testkit.Must(t, json.Unmarshal(out.Bytes(), &found))
		return found
	}
	secret := filepath.Join(stage, "homedir", "unreadable")
	testkit.Must(t, os.WriteFile(secret, []byte("x"), 0000))
	if r.Backup(ctx, stage) == nil {
		t.Fatal("a backup without all files was reported as success")
	}
	if left := all(); len(left) != 0 {
		t.Error("an unreadable file left a hidden backup", left)
	}
	testkit.Must(t, os.Remove(secret))
	refused := errors.New("refused")
	if err := r.StoreChecked(ctx, stage, "account", plan.BackupPlan{}, "", func() error { return refused }); !errors.Is(err, refused) {
		t.Fatal(err)
	}
	if left := all(); len(left) != 0 {
		t.Error("a refused publication left a hidden backup", left)
	}
	testkit.Must(t, r.Backup(ctx, stage))
	if kept := all(); len(kept) != 1 || len(kept[0].Tags) != 2 {
		t.Fatal("a normal backup has other marks than before", kept)
	}
}
