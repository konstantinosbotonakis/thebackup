package job

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// Only old backups that never got published go away. Everything that is
// published, foreign, protected, fresh or unclear stays.
func TestRemoveLeftovers(t *testing.T) {
	bin := os.Getenv("TEST_RESTIC")
	if bin == "" {
		t.Skip("requires restic")
	}
	root := t.TempDir()
	keyID := system.Token()
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice"}, ID: keyID, Repo: filepath.Join(root, "repo")}, Work: root, Restic: bin, Key: filepath.Join(root, keyID+".key")}
	testkit.Must(t, os.WriteFile(r.Key, []byte(system.Token()), 0600))
	ctx := t.Context()
	id, err := r.InitStorage(ctx, false)
	testkit.Must(t, err)
	r.RepositoryIDs = map[string]string{keyID: id}
	stage := filepath.Join(root, "stage")
	testkit.Must(t, os.MkdirAll(filepath.Join(stage, "homedir"), 0700))
	now := time.Now()
	old := now.Add(-25 * time.Hour)
	names := map[string]string{}
	save := func(name, host string, at time.Time, tags ...string) string {
		t.Helper()
		testkit.Must(t, os.WriteFile(filepath.Join(stage, "homedir", "index.php"), []byte(name), 0600))
		args := []string{"backup", "--quiet", "--json", "--host", host, "--time", at.Format(time.DateTime)}
		for _, tag := range tags {
			args = append(args, "--tag", tag)
		}
		var out system.Bounded
		testkit.Must(t, r.Run(ctx, stage, &out, append(args, ".")...))
		var saved struct {
			ID string `json:"snapshot_id"`
		}
		testkit.Must(t, json.Unmarshal(out.Bytes(), &saved))
		names[saved.ID] = name
		return saved.ID
	}
	present := func() []string {
		t.Helper()
		var out system.Bounded
		var found []struct{ ID string }
		testkit.Must(t, r.Run(ctx, root, &out, "snapshots", "--json"))
		testkit.Must(t, json.Unmarshal(out.Bytes(), &found))
		var list []string
		for _, p := range found {
			list = append(list, names[p.ID])
		}
		slices.Sort(list)
		return list
	}
	job := plan.BackupPlan{ID: system.Token(), Scope: plan.CaptureScope{Parts: []string{"mysql"}}}

	save("gone: from before the marks", r.ID, old, "account")
	save("gone: with a mark", r.ID, old, "account", "tb-build:"+system.Token(), "tb-run:"+system.Token())
	save("gone: from a job", r.ID, old, "account", job.Tag(), "tb-mailboxes:1")
	save("gone: a package without its backup", r.ID, old, "tb-archive-data", "tb-build:"+system.Token())
	save("gone: lock is over", r.ID, now.AddDate(0, 0, -4), "account", "tb-lock:3")

	save("kept: published", r.ID, old, "account", "ready")
	save("kept: foreign host", system.Token(), old, "account")
	save("kept: fresh", r.ID, now.Add(-23*time.Hour), "account")
	save("kept: from the future", r.ID, now.AddDate(0, 0, 3), "account")
	save("kept: still locked", r.ID, old, "account", "tb-lock:3")
	save("kept: unknown mark", r.ID, old, "account", "mine")
	save("kept: broken mark", r.ID, old, "account", "tb-run:short")
	save("kept: no mark", r.ID, old)
	save("kept: only a build mark", r.ID, old, "tb-build:"+system.Token())
	save("kept: finished package", r.ID, old, "tb-archive-data", "tb-archive:tar:5:"+system.Token()+":"+system.Token())
	pinned := save("kept: protected", r.ID, old, "account")
	state := State{Notes: map[string]plan.Annotation{pinned: {Pinned: true}}}

	before := present()
	busy := state
	busy.Jobs = []Job{{ID: system.Token(), Action: "scheduled", State: "Running"}}
	if n, err := RemoveLeftovers(ctx, r, busy, now); n != 0 || !errors.Is(err, refuse.Busy) {
		t.Error("removed something beside a running backup", n, err)
	}
	other := r
	other.RepositoryIDs = map[string]string{keyID: system.Token()}
	if n, err := RemoveLeftovers(ctx, other, state, now); n != 0 || !errors.Is(err, storage.Mismatch) {
		t.Error("touched another repository", n, err)
	}
	held := r
	held.Held = &account.RecoveryHold{}
	if n, err := RemoveLeftovers(ctx, held, state, now); n != 0 || err == nil {
		t.Error("touched a held account", n, err)
	}
	if !slices.Equal(before, present()) {
		t.Fatal("a refused run changed the repository")
	}
	// The storage place itself is locked for three days.
	locked, err := r.Leftovers(ctx, now, 3)
	testkit.Must(t, err)
	if len(locked) != 1 || names[locked[0]] != "gone: lock is over" {
		t.Error("the lock of the storage place was ignored", len(locked))
	}
	n, err := RemoveLeftovers(ctx, r, state, now)
	testkit.Must(t, err)
	want := slices.DeleteFunc(slices.Clone(before), func(name string) bool { return name[:4] == "gone" })
	if got := present(); n != 5 || !slices.Equal(got, want) {
		t.Fatalf("removed %d\nstill there %q\nexpected    %q", n, got, want)
	}
	if n, err = RemoveLeftovers(ctx, r, state, now); n != 0 || err != nil {
		t.Fatal("a second run found more", n, err)
	}
	testkit.Must(t, r.Run(ctx, root, nil, "check", "--read-data"))
}

// The package of a published backup belongs to it, also when only one of the
// two got its mark before the power went out.
func TestLeftoversKeepArchives(t *testing.T) {
	bin := os.Getenv("TEST_RESTIC")
	if bin == "" {
		t.Skip("requires restic")
	}
	root := t.TempDir()
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice"}, ID: system.Token(), Repo: filepath.Join(root, "repo")}, Work: root, Restic: bin, Key: filepath.Join(root, "key")}
	testkit.Must(t, os.WriteFile(r.Key, []byte(system.Token()), 0600))
	ctx := t.Context()
	testkit.Must(t, r.Run(ctx, root, nil, "init"))
	stage := filepath.Join(root, "stage")
	testkit.Must(t, os.MkdirAll(filepath.Join(stage, "homedir"), 0700))
	testkit.Must(t, os.WriteFile(filepath.Join(stage, "homedir", "index.php"), []byte("saved"), 0600))
	testkit.Must(t, r.StoreRun(ctx, stage, "account", plan.BackupPlan{Scope: plan.CaptureScope{Format: plan.GzipTar}}, system.Token()))
	points, err := r.Snapshots(ctx)
	testkit.Must(t, err)
	later := time.Now().Add(48 * time.Hour)
	if n, err := RemoveLeftovers(ctx, r, State{}, later); n != 0 || err != nil {
		t.Fatal("touched a complete backup", n, err)
	}
	// The backup is published and its package is missing. An unpublished one
	// may be exactly that package, so it stays until somebody has looked.
	testkit.Must(t, r.Run(ctx, root, nil, "forget", points[0].Archive.Snapshot))
	testkit.Must(t, r.Run(ctx, stage, nil, "backup", "--quiet", "--host", r.ID, "--tag", "tb-archive-data", "--tag", "tb-build:"+system.Token(), "."))
	if n, err := RemoveLeftovers(ctx, r, State{}, later); n != 0 || err != nil {
		t.Fatal("removed the package of a published backup", n, err)
	}
	testkit.Must(t, r.Run(ctx, root, nil, "forget", points[0].ID))
	if n, err := RemoveLeftovers(ctx, r, State{}, later); n != 1 || err != nil {
		t.Fatal("kept a package that nothing needs", n, err)
	}
}

// The connection broke while a backup and its package expired. The package
// alone would take its space forever.
func TestLeftoverPackageWithoutBackup(t *testing.T) {
	bin := os.Getenv("TEST_RESTIC")
	if bin == "" {
		t.Skip("requires restic")
	}
	root := t.TempDir()
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice"}, ID: system.Token(), Repo: filepath.Join(root, "repo")}, Work: root, Restic: bin, Key: filepath.Join(root, "key")}
	testkit.Must(t, os.WriteFile(r.Key, []byte(system.Token()), 0600))
	ctx := t.Context()
	testkit.Must(t, r.Run(ctx, root, nil, "init"))
	stage := filepath.Join(root, "stage")
	testkit.Must(t, os.MkdirAll(filepath.Join(stage, "homedir"), 0700))
	save := func(content string) {
		t.Helper()
		testkit.Must(t, os.WriteFile(filepath.Join(stage, "homedir", "index.php"), []byte(content), 0600))
		testkit.Must(t, r.StoreRun(ctx, stage, "account", plan.BackupPlan{Scope: plan.CaptureScope{Format: plan.GzipTar}}, system.Token()))
	}
	save("first")
	save("second")
	points, err := r.Snapshots(ctx)
	testkit.Must(t, err)
	testkit.Must(t, r.Run(ctx, root, nil, "forget", points[1].ID))
	now := time.Now()
	if ids, err := r.Leftovers(ctx, now, 0); err != nil || len(ids) != 0 {
		t.Fatal("removes something that may still be in work", ids, err)
	}
	later := now.Add(48 * time.Hour)
	if ids, err := r.Leftovers(ctx, later, 7); err != nil || len(ids) != 0 {
		t.Fatal("ignores the lock of the storage place", ids, err)
	}
	if n, err := RemoveLeftovers(ctx, r, State{}, later); n != 1 || err != nil {
		t.Fatal("the package without its backup stays", n, err)
	}
	left, err := r.Snapshots(ctx)
	testkit.Must(t, err)
	if len(left) != 1 || left[0].ID != points[0].ID || left[0].Archive.Snapshot != points[0].Archive.Snapshot {
		t.Fatal("touched the complete backup", left)
	}
}
