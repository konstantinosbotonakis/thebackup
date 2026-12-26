package service

import (
	"archive/tar"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/files"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func restoreHome(t *testing.T) int {
	t.Helper()
	t.Chdir(t.TempDir())
	dir, err := os.Open(".")
	testkit.Must(t, err)
	t.Cleanup(func() { dir.Close() })
	return int(dir.Fd())
}
func assertContent(t *testing.T, name, want string) {
	t.Helper()
	b, err := os.ReadFile(name)
	testkit.Must(t, err)
	if string(b) != want {
		t.Fatalf("%s changed unexpectedly", name)
	}
}

func sampleFiles(t *testing.T) (storage.Node, []byte) {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, entry := range []struct{ name, content string }{
		{"site/index.php", "saved version"}, {"site/unchanged", "same"}, {"site/sub/file", "created"}, {"site/link", "skip"}, {"site/other/link", "skip"},
	} {
		testkit.Must(t, tw.WriteHeader(&tar.Header{Name: "homedir/" + entry.name, Typeflag: tar.TypeReg, Mode: 0644, Size: int64(len(entry.content)), ModTime: time.Unix(1600000000, 0)}))
		_, err := tw.Write([]byte(entry.content))
		testkit.Must(t, err)
	}
	testkit.Must(t, tw.WriteHeader(&tar.Header{Name: "homedir/site/newlink", Typeflag: tar.TypeSymlink, Linkname: "/etc"}))
	testkit.Must(t, tw.WriteHeader(&tar.Header{Name: "homedir/site/empty", Typeflag: tar.TypeDir}))
	testkit.Must(t, tw.Close())
	return storage.Node{Path: "/homedir/site", Type: "dir"}, buf.Bytes()
}

func TestRestoreOriginalAndUndo(t *testing.T) {
	for _, overwrite := range []bool{false, true} {
		t.Run(map[bool]string{true: "replace", false: "merge"}[overwrite], func(t *testing.T) {
			home := restoreHome(t)
			outside := t.TempDir()
			testkit.Must(t, os.Mkdir("site", 0755))
			testkit.Must(t, os.WriteFile("site/index.php", []byte("live"), 0600))
			testkit.Must(t, os.WriteFile("site/unchanged", []byte("same"), 0600))
			testkit.Must(t, os.WriteFile("site/live-only", []byte("untouched"), 0600))
			testkit.Must(t, os.WriteFile(filepath.Join(outside, "link"), []byte("outside"), 0600))
			testkit.Must(t, os.Symlink(filepath.Join(outside, "link"), "site/link"))
			testkit.Must(t, os.Symlink(outside, "site/other"))
			n, data := sampleFiles(t)
			plan, err := files.PreviewFiles(home, bytes.NewReader(data), n)
			testkit.Must(t, err)
			counts := map[string]int{}
			for _, item := range plan.Items {
				counts[item.Action]++
			}
			if counts["replace"] != 1 || counts["create"] != 1 || counts["mkdir"] != 1 || counts["same"] != 1 || counts["skip"] != 3 {
				t.Fatal(counts)
			}
			assertContent(t, "site/index.php", "live")
			folder := files.UndoPrefix + system.Token()
			testkit.Must(t, files.ApplyFiles(home, folder, plan, bytes.NewReader(data), overwrite, false))
			if overwrite {
				assertContent(t, "site/index.php", "saved version")
				assertContent(t, folder+"/site/index.php", "live")
			} else {
				assertContent(t, "site/index.php", "live")
			}
			assertContent(t, "site/sub/file", "created")
			assertContent(t, "site/live-only", "untouched")
			assertContent(t, filepath.Join(outside, "link"), "outside")
			if _, err := os.Lstat("site/newlink"); !os.IsNotExist(err) {
				t.Fatal("link created")
			}
			testkit.Must(t, files.ApplyFiles(home, folder, plan, nil, overwrite, true))
			assertContent(t, "site/index.php", "live")
			if _, err := os.Stat("site/sub/file"); !os.IsNotExist(err) {
				t.Fatal("created file remains after undo")
			}
			assertContent(t, folder+"/site/sub/file", "created")
			assertContent(t, "site/live-only", "untouched")
		})
	}
}

// The service creates everything for its own eyes only. A website could not
// show a picture in a folder like that.
func TestRestoreFileWithoutItsFolder(t *testing.T) {
	home := restoreHome(t)
	testkit.Must(t, os.Mkdir("public", 0750))
	defer syscall.Umask(syscall.Umask(0077))
	n := storage.Node{Path: "/homedir/public/img/2025/logo.png", Type: "file", Size: 4, Mode: 0644, Modified: time.Unix(1600000000, 0)}
	plan, err := files.PreviewFiles(home, strings.NewReader("logo"), n)
	testkit.Must(t, err)
	var folders []string
	for i := range plan.Items {
		if item := &plan.Items[i]; item.Action == "mkdir" {
			folders = append(folders, item.Path)
			item.After.Mode = 0755 // The service looks this up in the backup.
		}
	}
	if !slices.Equal(folders, []string{"public/img", "public/img/2025"}) || len(plan.Items) != 3 {
		t.Fatal("the review does not name the missing folders", plan.Items)
	}
	folder := files.UndoPrefix + system.Token()
	testkit.Must(t, files.ApplyFiles(home, folder, plan, strings.NewReader("logo"), false, false))
	assertContent(t, "public/img/2025/logo.png", "logo")
	for name, want := range map[string]os.FileMode{"public": 0750, "public/img": 0755, "public/img/2025": 0755} {
		if info, err := os.Stat(name); err != nil || info.Mode().Perm() != want {
			t.Fatal("wrong rights", name, info.Mode(), err)
		}
	}
	testkit.Must(t, files.ApplyFiles(home, folder, plan, nil, false, true))
	if _, err := os.Stat("public/img/2025/logo.png"); !os.IsNotExist(err) {
		t.Fatal("undo left the file")
	}
}

func TestRestoreRejectsChangedFiles(t *testing.T) {
	home := restoreHome(t)
	n := storage.Node{Path: "/homedir/index.php", Type: "file", Size: 5, Mode: 0644, Modified: time.Unix(1600000000, 0)}
	testkit.Must(t, os.WriteFile("index.php", []byte("first"), 0600))
	p, err := files.PreviewFiles(home, strings.NewReader("saved"), n)
	testkit.Must(t, err)
	testkit.Must(t, os.WriteFile("index.php", []byte("later"), 0600))
	if err = files.ApplyFiles(home, files.UndoPrefix+system.Token(), p, strings.NewReader("saved"), true, false); !errors.Is(err, files.Changed) {
		t.Fatalf("expected stale preview, got %v", err)
	}
	assertContent(t, "index.php", "later")
	p, err = files.PreviewFiles(home, strings.NewReader("saved"), n)
	testkit.Must(t, err)
	if err = files.ApplyFiles(home, files.UndoPrefix+system.Token(), p, strings.NewReader("wrong"), true, false); !errors.Is(err, files.Changed) {
		t.Fatal("corrupt payload accepted")
	}
	assertContent(t, "index.php", "later")
	folder := files.UndoPrefix + system.Token()
	testkit.Must(t, files.ApplyFiles(home, folder, p, strings.NewReader("saved"), true, false))
	testkit.Must(t, os.WriteFile("index.php", []byte("newer"), 0600))
	if err = files.ApplyFiles(home, folder, p, nil, true, true); !errors.Is(err, files.Changed) {
		t.Fatalf("undo did not reject edited file: %v", err)
	}
	assertContent(t, "index.php", "newer")
	assertContent(t, folder+"/index.php", "later")
}

// A restore that stops before it changed anything must not leave its copies in
// an account that may be full. Its undo has nothing to do then.
func TestStoppedRestoreFreesItsSpace(t *testing.T) {
	home := restoreHome(t)
	testkit.Must(t, os.Mkdir("site", 0755))
	testkit.Must(t, os.WriteFile("site/index.php", []byte("live"), 0600))
	n, data := sampleFiles(t)
	plan, err := files.PreviewFiles(home, bytes.NewReader(data), n)
	testkit.Must(t, err)
	folder := files.UndoPrefix + system.Token()
	broken := bytes.Replace(data, []byte("created"), []byte("altered"), 1)
	if err = files.ApplyFiles(home, folder, plan, bytes.NewReader(broken), true, false); err == nil {
		t.Fatal("broken data accepted")
	}
	left, err := os.ReadDir(folder)
	testkit.Must(t, err)
	if len(left) != 0 {
		t.Fatal("unused copies stay in the account", left)
	}
	assertContent(t, "site/index.php", "live")
	testkit.Must(t, files.ApplyFiles(home, folder, plan, nil, true, true))
	assertContent(t, "site/index.php", "live")
}

func TestRestoreRejectsRedirection(t *testing.T) {
	home := restoreHome(t)
	outside := t.TempDir()
	testkit.Must(t, os.Mkdir("original", 0700))
	n := storage.Node{Path: "/homedir/original/file", Type: "file", Size: 3, Mode: 0644, Modified: time.Now()}
	p, err := files.PreviewFiles(home, strings.NewReader("abc"), n)
	testkit.Must(t, err)
	testkit.Must(t, os.Rename("original", "renamed"))
	testkit.Must(t, os.Symlink(outside, "original"))
	if err = files.ApplyFiles(home, files.UndoPrefix+system.Token(), p, strings.NewReader("abc"), true, false); err == nil {
		t.Fatal("followed symlink")
	}
	if _, err = os.Stat(filepath.Join(outside, "file")); !os.IsNotExist(err) {
		t.Fatal("outside file created")
	}
	for _, bad := range []string{"/homedir/../other", "/mysql/db.sql", "/homedir//x", "/homedir/."} {
		n.Path = bad
		if _, err = files.PreviewFiles(home, strings.NewReader("abc"), n); err == nil {
			t.Fatal("unsafe name accepted")
		}
	}
}

// Hosts take all rights from an infected file. The rest of the website must
// still come back, and nobody touches the locked file.
func TestRestoreBesideLockedFiles(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read every file")
	}
	home := restoreHome(t)
	testkit.Must(t, os.MkdirAll("site/sub", 0755))
	testkit.Must(t, os.WriteFile("site/index.php", []byte("infected"), 0000))
	testkit.Must(t, os.Chmod("site/sub", 0000))
	t.Cleanup(func() { os.Chmod("site/sub", 0700) })
	n, data := sampleFiles(t)
	plan, err := files.PreviewFiles(home, bytes.NewReader(data), n)
	testkit.Must(t, err)
	for _, item := range plan.Items {
		locked := item.Path == "site/index.php" || item.Path == "site/sub/file"
		if locked && item.Action != "skip" || item.Path == "site/unchanged" && item.Action != "create" {
			t.Fatal("wrong plan", item)
		}
	}
	testkit.Must(t, files.ApplyFiles(home, files.UndoPrefix+system.Token(), plan, bytes.NewReader(data), true, false))
	assertContent(t, "site/unchanged", "same")
	testkit.Must(t, os.Chmod("site/index.php", 0600))
	assertContent(t, "site/index.php", "infected")
}

// Somebody replaces a file by a link after the review, or after the restore.
// That is a change like any other, and the page can say so.
func TestRestoreNamesNewLinksAsChange(t *testing.T) {
	home := restoreHome(t)
	relink := func() {
		testkit.Must(t, os.Remove("site/index.php"))
		testkit.Must(t, os.Symlink("elsewhere", "site/index.php"))
	}
	testkit.Must(t, os.Mkdir("site", 0755))
	testkit.Must(t, os.WriteFile("site/index.php", []byte("live"), 0600))
	n, data := sampleFiles(t)
	plan, err := files.PreviewFiles(home, bytes.NewReader(data), n)
	testkit.Must(t, err)
	folder := files.UndoPrefix + system.Token()
	testkit.Must(t, files.ApplyFiles(home, folder, plan, bytes.NewReader(data), true, false))
	relink()
	if err = files.ApplyFiles(home, folder, plan, nil, true, true); err != files.Changed {
		t.Error("undo", err)
	}
	testkit.Must(t, os.Remove("site/index.php"))
	testkit.Must(t, os.WriteFile("site/index.php", []byte("live"), 0600))
	plan, err = files.PreviewFiles(home, bytes.NewReader(data), n)
	testkit.Must(t, err)
	relink()
	if err = files.ApplyFiles(home, files.UndoPrefix+system.Token(), plan, bytes.NewReader(data), true, false); err != files.Changed {
		t.Error("restore", err)
	}
	if to, err := os.Readlink("site/index.php"); err != nil || to != "elsewhere" {
		t.Error("the link was touched", to, err)
	}
}

func TestReviewExpiryAndPolicy(t *testing.T) {
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice", UID: 10}}, Work: t.TempDir()}
	tenant, err := openTenant(r)
	testkit.Must(t, err)
	now := time.Now()
	point, task := system.Token(), system.Token()
	tenant.state = job.State{OriginalRestore: true, Points: []storage.Point{{ID: point}}, Jobs: []job.Job{{ID: task, Action: "previewFiles", UID: 10, Point: point, State: "Completed", Totals: &job.FileTotals{Replace: 1}, Finished: now}}}
	for _, prefix := range []string{"plan-", "payload-"} {
		testkit.Must(t, os.WriteFile(filepath.Join(r.Work, prefix+task), []byte("{}"), 0600))
	}
	q := Request{Action: "applyFiles", ID: task, Overwrite: true}
	if tenant.request(q, 11, "Reseller", now) != refuse.Denied {
		t.Fatal("cross-actor approval")
	}
	if tenant.request(q, 10, "Account", now.Add(job.Lifetime)) != refuse.Missing {
		t.Fatal("expired approval")
	}
	q.Overwrite = false
	if tenant.request(q, 10, "Account", now) != refuse.Invalid {
		t.Fatal("empty merge should not start")
	}
	tenant.expire(now.Add(job.Lifetime + time.Minute))
	for _, prefix := range []string{"plan-", "payload-"} {
		if _, err := os.Stat(filepath.Join(r.Work, prefix+task)); !os.IsNotExist(err) {
			t.Fatal("expired preview remains")
		}
	}
}

func TestRestoreArchiveRejectsInvalidPaths(t *testing.T) {
	home := restoreHome(t)
	for _, p := range []string{"homedir/site/../secret", "homedir/other/file", "homedir/site/x//z", "/homedir/site/file"} {
		var buffer bytes.Buffer
		tw := tar.NewWriter(&buffer)
		testkit.Must(t, tw.WriteHeader(&tar.Header{Name: p, Typeflag: tar.TypeReg}))
		testkit.Must(t, tw.Close())
		if _, err := files.PreviewFiles(home, &buffer, storage.Node{Path: "/homedir/site", Type: "dir"}); err == nil {
			t.Fatalf("invalid path accepted: %s", p)
		}
	}
}
