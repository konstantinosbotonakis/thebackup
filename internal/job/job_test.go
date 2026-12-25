package job

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestDatabaseExpiryByActualSelection(t *testing.T) {
	bin := os.Getenv("TEST_RESTIC")
	if bin == "" {
		t.Skip("requires restic")
	}
	root := t.TempDir()
	stage := filepath.Join(root, "stage")
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice"}, ID: system.Token(), Repo: filepath.Join(root, "repo")}, Work: root, Restic: bin, Key: filepath.Join(root, "key")}
	testkit.Must(t, os.WriteFile(r.Key, []byte(system.Token()), 0600))
	ctx := t.Context()
	testkit.Must(t, r.Run(ctx, root, nil, "init"))
	testkit.Must(t, os.MkdirAll(filepath.Join(stage, "mysql"), 0700))
	for _, name := range []string{"alice_shop", "alice_logs"} {
		testkit.Must(t, os.WriteFile(filepath.Join(stage, "mysql", name+".sql"), []byte("SELECT 1;"), 0600))
	}
	item := plan.BackupPlan{ID: system.Token(), Scope: plan.CaptureScope{Parts: []string{"mysql"}, MySQL: &plan.DatabaseFilter{Mode: "all", MaxMiB: 4}}, Retention: plan.Retention{Last: 2}}
	small, large := int64(4<<20), int64(4<<20)+1
	var runs []string
	for _, size := range []int64{small, large, large, large} {
		capture := item
		capture.Scope.MySQL = item.Scope.MySQL.Normalized()
		testkit.Must(t, capture.Scope.MySQL.Resolve([]plan.DatabaseInfo{{Name: "alice_shop", Bytes: &small}, {Name: "alice_logs", Bytes: &size}}, true))
		runs = append(runs, system.Token())
		testkit.Must(t, r.StoreRun(ctx, stage, "account", capture, runs[len(runs)-1]))
	}
	// The queue can resume after publication without a resolved in-memory rule.
	if _, err := RetainRun(ctx, r, State{}, item, system.Token()); !errors.Is(err, refuse.Missing) {
		t.Fatal("unknown run reached expiry", err)
	}
	points, err := RetainRun(ctx, r, State{}, item, runs[3])
	testkit.Must(t, err)
	if len(points) != 3 || points[0].RunID != runs[3] || points[1].RunID != runs[2] || points[2].RunID != runs[0] || points[2].SelectedDatabases != 2 {
		t.Fatal("previous database selection expired or current selection did not expire")
	}
}
