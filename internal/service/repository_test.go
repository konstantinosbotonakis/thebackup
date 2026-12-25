package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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

func TestResticRoundTrip(t *testing.T) {
	bin := os.Getenv("TEST_RESTIC")
	if bin == "" {
		t.Skip("set TEST_RESTIC to run real repository tests")
	}
	bin, err := exec.LookPath(bin)
	testkit.Must(t, err)
	dir := t.TempDir()
	t.Chdir(dir)
	a := account.Account{Identity: account.Identity{Name: "sample"}, ID: system.Token(), Repo: filepath.Join(dir, "repo")}
	if repo := os.Getenv("TEST_SFTP"); repo != "" {
		if !strings.HasPrefix(repo, "sftp:lab:/tmp/thebackup-") {
			t.Fatal("only isolated lab endpoints are allowed")
		}
		a.Repo = repo + a.ID
	}
	r := storage.Repository{Account: a, Restic: bin, Key: filepath.Join(dir, "key"), Work: dir}
	if os.Getenv("TEST_S3") == "1" {
		if _, err := os.Stat("/.dockerenv"); err != nil {
			t.Fatal("requires the isolated S3 test container")
		}
		r.Repo = "s3:http://127.0.0.1:19000/thebackup/" + a.ID
		r.Env = []string{"AWS_ACCESS_KEY_ID=labuser", "AWS_SECRET_ACCESS_KEY=" + os.Getenv("TEST_S3_SECRET"), "AWS_DEFAULT_REGION=us-east-1"}
	}
	testkit.Must(t, os.WriteFile(r.Key, []byte(system.Token()), 0600))
	ctx := t.Context()
	testkit.Must(t, r.Run(ctx, dir, nil, "init"))
	const file = "homedir/site/news.php"
	testkit.Must(t, os.MkdirAll(filepath.Dir(file), 0700))
	testkit.Must(t, os.Mkdir("mysql", 0700))
	testkit.Must(t, os.WriteFile("mysql/demo.sql", []byte("SELECT 1;"), 0600))
	testkit.Must(t, os.WriteFile(file, []byte("original"), 0600))
	// Keep source tree distinct from the repository.
	testkit.Must(t, os.Mkdir("package", 0700))
	for _, name := range []string{"homedir", "mysql"} {
		testkit.Must(t, os.Rename(name, "package/"+name))
	}
	source := filepath.Join(dir, "package")
	testkit.Must(t, r.Run(ctx, source, nil, "backup", "--host", a.ID, "."))
	pts, err := r.Snapshots(ctx)
	testkit.Must(t, err)
	if len(pts) != 0 {
		t.Fatal("incomplete point visible")
	}
	testkit.Must(t, r.Backup(ctx, source))
	testkit.Must(t, os.WriteFile("package/"+file, []byte("changed"), 0600))
	testkit.Must(t, r.Backup(ctx, source))
	pts, err = r.Snapshots(ctx)
	testkit.Must(t, err)
	if len(pts) != 2 || pts[0].Files != 2 {
		t.Fatalf("bad catalogue: %+v", pts)
	}
	old := pts[1].ID
	changes, err := r.Compare(ctx, old, pts[0].ID)
	testkit.Must(t, err)
	if len(changes) != 1 || changes[0].Path != "/site/news.php" || changes[0].Modifier != "M" {
		t.Fatal("wrong changes", changes)
	}
	other := r
	other.ID = system.Token()
	foreign, err := other.Snapshots(ctx)
	testkit.Must(t, err)
	if len(foreign) != 0 {
		t.Fatal("different account visible")
	}
	if _, err = other.Recover(ctx, old); !errors.Is(err, refuse.Missing) {
		t.Fatal("foreign restore accepted")
	}
	_, components, err := r.Browse(ctx, old, "")
	testkit.Must(t, err)
	if len(components) != 2 {
		t.Fatal("missing account components")
	}
	_, entries, err := r.Browse(ctx, old, "homedir")
	testkit.Must(t, err)
	if len(entries) != 1 || entries[0].Name != "site" {
		t.Fatal(entries)
	}
	out, err := os.CreateTemp(dir, "export")
	testkit.Must(t, err)
	defer out.Close()
	n, err := r.Export(ctx, old, "homedir/site", out)
	testkit.Must(t, err)
	testkit.Must(t, system.Extract(out, "TheBackup-directory", n.Type, strings.TrimPrefix(n.Path, "/")))
	check := func(file, want string) {
		t.Helper()
		b, err := os.ReadFile(file)
		testkit.Must(t, err)
		if string(b) != want {
			t.Fatalf("%s mismatched", file)
		}
	}
	check("TheBackup-directory/site/news.php", "original")
	testkit.Must(t, out.Truncate(0))
	_, err = out.Seek(0, 0)
	testkit.Must(t, err)
	n, err = r.Export(ctx, old, file, out)
	testkit.Must(t, err)
	testkit.Must(t, system.Extract(out, "TheBackup-file", n.Type, strings.TrimPrefix(n.Path, "/")))
	check("TheBackup-file/news.php", "original")
	dest, err := r.Recover(ctx, old)
	testkit.Must(t, err)
	check(filepath.Join(dest, file), "original")
	check(filepath.Join(dest, "mysql/demo.sql"), "SELECT 1;")
	check("package/"+file, "changed")
	testkit.Must(t, r.Run(ctx, dir, nil, "check", "--read-data"))
	testkit.Must(t, r.Backup(ctx, source))
	policy := job.State{Retention: plan.Retention{Last: 2}, Notes: map[string]plan.Annotation{old: {Pinned: true}}}
	pts, err = job.Retain(ctx, r, policy)
	testkit.Must(t, err)
	if len(pts) != 3 || !storage.HasPoint(pts, old) {
		t.Fatal("protected recovery point expired")
	}
	policy.Notes[old] = plan.Annotation{Pinned: true, Until: time.Now().Add(time.Hour)}
	pts, err = job.Retain(ctx, r, policy)
	testkit.Must(t, err)
	if !storage.HasPoint(pts, old) {
		t.Fatal("timed protection ignored")
	}
	policy.Notes[old] = plan.Annotation{Pinned: true, Until: time.Now().Add(-time.Hour)}
	pts, err = job.Retain(ctx, r, policy)
	testkit.Must(t, err)
	if len(pts) != 2 || storage.HasPoint(pts, old) {
		t.Fatal("expiry mismatch")
	}
	testkit.Must(t, r.Run(ctx, dir, nil, "prune"))
	testkit.Must(t, r.Run(ctx, dir, nil, "check", "--read-data"))
	testkit.Must(t, r.StoreRun(ctx, source, "account", plan.BackupPlan{Scope: plan.CaptureScope{Format: plan.GzipTar}}, system.Token()))
	pts, err = r.Snapshots(ctx)
	testkit.Must(t, err)
	if len(pts) != 3 || pts[0].Archive == nil || pts[0].Archive.Format != plan.GzipTar {
		t.Fatal("missing or duplicate archive")
	}
	archive, err := r.ExportArchive(ctx, pts[0], plan.GzipTar)
	testkit.Must(t, err)
	if archiveMembers(t, archive)["cpmove-sample/"+file] != "changed" {
		t.Fatal("archive differs")
	}
	t.Log("verified compressed recovery from repository")
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err = r.Backup(cancelCtx, source); !errors.Is(err, context.Canceled) {
		t.Fatal("cancel ignored")
	}
	testkit.Must(t, os.WriteFile(r.Key, []byte(system.Token()), 0600))
	if _, err = r.Snapshots(ctx); err == nil {
		t.Fatal("wrong key accepted")
	}
}
