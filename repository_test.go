package main

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestPathBoundary(t *testing.T) {
	for _, p := range []string{"", "/homedir", "homedir/../mysql", "homedir//a", "homedir/a/..", "homedir/a\nb", "homedir2", "homedir/./a", "homedir/x\\y", "homedir/."} {
		if allowedPath(22, "browse", p) {
			t.Errorf("accepted %q", p)
		}
	}
	if !allowedPath(22, "browse", "homedir/website/[v1] ένα.php") {
		t.Fatal("valid filename rejected")
	}
}

func TestExtraction(t *testing.T) {
	t.Chdir(t.TempDir())
	const folder = "TheBackup-sample"
	must(t, extract(strings.NewReader("first"), folder, "file", "homedir/config.php"))
	if err := extract(strings.NewReader("second"), folder, "file", "homedir/config.php"); err == nil {
		t.Fatal("overwritten")
	}
	for i, entry := range []tar.Header{
		{Name: "../escape"}, {Name: "/outside"}, {Name: "homedir/site/../../escape"}, {Name: "wrong/target"},
		{Name: "homedir/site/link", Typeflag: tar.TypeSymlink, Linkname: "/etc"},
		{Name: "homedir/site/hard", Typeflag: tar.TypeLink, Linkname: "elsewhere"},
		{Name: "homedir/site/dev", Typeflag: tar.TypeChar},
	} {
		var buf bytes.Buffer
		w := tar.NewWriter(&buf)
		must(t, w.WriteHeader(&entry))
		must(t, w.Close())
		dest := folder + string(rune('a'+i))
		err := extract(&buf, dest, "dir", "homedir/site")
		if entry.Typeflag != 0 {
			if !errors.Is(err, omitted) {
				t.Fatalf("expected partial warning, got %v", err)
			}
			if _, err = os.Lstat(filepath.Join(dest, strings.TrimPrefix(entry.Name, "homedir/"))); !os.IsNotExist(err) {
				t.Fatal("special file extracted")
			}
		} else if err == nil {
			t.Errorf("accepted %q", entry.Name)
		}
	}
	if _, err := os.Stat("escape"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("escaped")
	}
}

func TestResticRoundTrip(t *testing.T) {
	bin := os.Getenv("TEST_RESTIC")
	if bin == "" {
		t.Skip("set TEST_RESTIC to run real repository tests")
	}
	bin, err := exec.LookPath(bin)
	must(t, err)
	dir := t.TempDir()
	t.Chdir(dir)
	a := Account{Identity: Identity{Name: "sample"}, ID: token(), Repo: filepath.Join(dir, "repo")}
	if repo := os.Getenv("TEST_SFTP"); repo != "" {
		if !strings.HasPrefix(repo, "sftp:lab:/tmp/thebackup-") {
			t.Fatal("only isolated lab endpoints are allowed")
		}
		a.Repo = repo + a.ID
	}
	r := Repository{Account: a, Restic: bin, Key: filepath.Join(dir, "key"), Work: dir}
	if os.Getenv("TEST_S3") == "1" {
		if _, err := os.Stat("/.dockerenv"); err != nil {
			t.Fatal("requires the isolated S3 test container")
		}
		r.Repo = "s3:http://127.0.0.1:19000/thebackup/" + a.ID
		r.Env = []string{"AWS_ACCESS_KEY_ID=labuser", "AWS_SECRET_ACCESS_KEY=" + os.Getenv("TEST_S3_SECRET"), "AWS_DEFAULT_REGION=us-east-1"}
	}
	must(t, os.WriteFile(r.Key, []byte(token()), 0600))
	ctx := t.Context()
	must(t, r.run(ctx, dir, nil, "init"))
	const file = "homedir/site/news.php"
	must(t, os.MkdirAll(filepath.Dir(file), 0700))
	must(t, os.Mkdir("mysql", 0700))
	must(t, os.WriteFile("mysql/demo.sql", []byte("SELECT 1;"), 0600))
	must(t, os.WriteFile(file, []byte("original"), 0600))
	// Keep source tree distinct from the repository.
	must(t, os.Mkdir("package", 0700))
	for _, name := range []string{"homedir", "mysql"} {
		must(t, os.Rename(name, "package/"+name))
	}
	source := filepath.Join(dir, "package")
	must(t, r.run(ctx, source, nil, "backup", "--host", a.ID, "."))
	pts, err := r.snapshots(ctx)
	must(t, err)
	if len(pts) != 0 {
		t.Fatal("incomplete point visible")
	}
	must(t, r.backup(ctx, source))
	must(t, os.WriteFile("package/"+file, []byte("changed"), 0600))
	must(t, r.backup(ctx, source))
	pts, err = r.snapshots(ctx)
	must(t, err)
	if len(pts) != 2 || pts[0].Files != 2 {
		t.Fatalf("bad catalogue: %+v", pts)
	}
	old := pts[1].ID
	changes, err := r.compare(ctx, old, pts[0].ID)
	must(t, err)
	if len(changes) != 1 || changes[0].Path != "/site/news.php" || changes[0].Modifier != "M" {
		t.Fatal("wrong changes", changes)
	}
	other := r
	other.ID = token()
	foreign, err := other.snapshots(ctx)
	must(t, err)
	if len(foreign) != 0 {
		t.Fatal("different account visible")
	}
	if _, err = other.recover(ctx, old); !errors.Is(err, missing) {
		t.Fatal("foreign restore accepted")
	}
	_, components, err := r.browse(ctx, old, "")
	must(t, err)
	if len(components) != 2 {
		t.Fatal("missing account components")
	}
	_, entries, err := r.browse(ctx, old, "homedir")
	must(t, err)
	if len(entries) != 1 || entries[0].Name != "site" {
		t.Fatal(entries)
	}
	out, err := os.CreateTemp(dir, "export")
	must(t, err)
	defer out.Close()
	n, err := r.export(ctx, old, "homedir/site", out)
	must(t, err)
	must(t, extract(out, "TheBackup-directory", n.Type, strings.TrimPrefix(n.Path, "/")))
	check := func(file, want string) {
		t.Helper()
		b, err := os.ReadFile(file)
		must(t, err)
		if string(b) != want {
			t.Fatalf("%s mismatched", file)
		}
	}
	check("TheBackup-directory/site/news.php", "original")
	must(t, out.Truncate(0))
	_, err = out.Seek(0, 0)
	must(t, err)
	n, err = r.export(ctx, old, file, out)
	must(t, err)
	must(t, extract(out, "TheBackup-file", n.Type, strings.TrimPrefix(n.Path, "/")))
	check("TheBackup-file/news.php", "original")
	dest, err := r.recover(ctx, old)
	must(t, err)
	check(filepath.Join(dest, file), "original")
	check(filepath.Join(dest, "mysql/demo.sql"), "SELECT 1;")
	check("package/"+file, "changed")
	must(t, r.run(ctx, dir, nil, "check", "--read-data"))
	must(t, r.backup(ctx, source))
	policy := State{Retention: Retention{Last: 2}, Notes: map[string]Annotation{old: {Pinned: true}}}
	pts, err = r.retain(ctx, policy)
	must(t, err)
	if len(pts) != 3 || !hasPoint(pts, old) {
		t.Fatal("protected recovery point expired")
	}
	policy.Notes[old] = Annotation{Pinned: true, Until: time.Now().Add(time.Hour)}
	pts, err = r.retain(ctx, policy)
	must(t, err)
	if !hasPoint(pts, old) {
		t.Fatal("timed protection ignored")
	}
	policy.Notes[old] = Annotation{Pinned: true, Until: time.Now().Add(-time.Hour)}
	pts, err = r.retain(ctx, policy)
	must(t, err)
	if len(pts) != 2 || hasPoint(pts, old) {
		t.Fatal("expiry mismatch")
	}
	must(t, r.run(ctx, dir, nil, "prune"))
	must(t, r.run(ctx, dir, nil, "check", "--read-data"))
	must(t, r.storeRun(ctx, source, "account", BackupPlan{Scope: CaptureScope{Format: gzipTar}}, token()))
	pts, err = r.snapshots(ctx)
	must(t, err)
	if len(pts) != 3 || pts[0].Archive == nil || pts[0].Archive.Format != gzipTar {
		t.Fatal("missing or duplicate archive")
	}
	archive, err := r.exportArchive(ctx, pts[0], gzipTar)
	must(t, err)
	if archiveMembers(t, archive)["cpmove-sample/"+file] != "changed" {
		t.Fatal("archive differs")
	}
	t.Log("verified compressed recovery from repository")
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err = r.backup(cancelCtx, source); !errors.Is(err, context.Canceled) {
		t.Fatal("cancel ignored")
	}
	must(t, os.WriteFile(r.Key, []byte(token()), 0600))
	if _, err = r.snapshots(ctx); err == nil {
		t.Fatal("wrong key accepted")
	}
}

func TestArchiveVisibility(t *testing.T) {
	for _, p := range []string{"mysql", "mysql/a.sql", "ssl", "cp", "cron", "dnszones/zone"} {
		for _, action := range []string{"download", "browse", "copy"} {
			if allowedPath(22, action, p) || allowedPath(0, action, p) != (action != "copy") {
				t.Fatalf("incorrect %s permission on %s", action, p)
			}
		}
	}
	for _, p := range []string{"../cp", "homedir/../cp", "//mysql", "/", "/homedir", "./homedir", "homedir/."} {
		if allowedPath(0, "download", p) {
			t.Fatalf("invalid admin path %q", p)
		}
	}
}
