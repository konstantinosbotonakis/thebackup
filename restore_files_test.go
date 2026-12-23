package main

import (
	"archive/tar"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func restoreHome(t *testing.T) int {
	t.Helper()
	t.Chdir(t.TempDir())
	dir, err := os.Open(".")
	must(t, err)
	t.Cleanup(func() { dir.Close() })
	return int(dir.Fd())
}
func assertContent(t *testing.T, name, want string) {
	t.Helper()
	b, err := os.ReadFile(name)
	must(t, err)
	if string(b) != want {
		t.Fatalf("%s changed unexpectedly", name)
	}
}

func sampleFiles(t *testing.T) (Node, []byte) {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, entry := range []struct{ name, content string }{
		{"site/index.php", "saved version"}, {"site/unchanged", "same"}, {"site/sub/file", "created"}, {"site/link", "skip"}, {"site/other/link", "skip"},
	} {
		must(t, tw.WriteHeader(&tar.Header{Name: "homedir/" + entry.name, Typeflag: tar.TypeReg, Mode: 0644, Size: int64(len(entry.content)), ModTime: time.Unix(1600000000, 0)}))
		_, err := tw.Write([]byte(entry.content))
		must(t, err)
	}
	must(t, tw.WriteHeader(&tar.Header{Name: "homedir/site/newlink", Typeflag: tar.TypeSymlink, Linkname: "/etc"}))
	must(t, tw.WriteHeader(&tar.Header{Name: "homedir/site/empty", Typeflag: tar.TypeDir}))
	must(t, tw.Close())
	return Node{Path: "/homedir/site", Type: "dir"}, buf.Bytes()
}

func TestRestoreOriginalAndUndo(t *testing.T) {
	for _, overwrite := range []bool{false, true} {
		t.Run(map[bool]string{true: "replace", false: "merge"}[overwrite], func(t *testing.T) {
			home := restoreHome(t)
			outside := t.TempDir()
			must(t, os.Mkdir("site", 0755))
			must(t, os.WriteFile("site/index.php", []byte("live"), 0600))
			must(t, os.WriteFile("site/unchanged", []byte("same"), 0600))
			must(t, os.WriteFile("site/live-only", []byte("untouched"), 0600))
			must(t, os.WriteFile(filepath.Join(outside, "link"), []byte("outside"), 0600))
			must(t, os.Symlink(filepath.Join(outside, "link"), "site/link"))
			must(t, os.Symlink(outside, "site/other"))
			n, data := sampleFiles(t)
			plan, err := previewFiles(home, bytes.NewReader(data), n)
			must(t, err)
			counts := map[string]int{}
			for _, item := range plan.Items {
				counts[item.Action]++
			}
			if counts["replace"] != 1 || counts["create"] != 1 || counts["mkdir"] != 1 || counts["same"] != 1 || counts["skip"] != 3 {
				t.Fatal(counts)
			}
			assertContent(t, "site/index.php", "live")
			folder := undoPrefix + token()
			must(t, applyFiles(home, folder, plan, bytes.NewReader(data), overwrite, false))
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
			must(t, applyFiles(home, folder, plan, nil, overwrite, true))
			assertContent(t, "site/index.php", "live")
			if _, err := os.Stat("site/sub/file"); !os.IsNotExist(err) {
				t.Fatal("created file remains after undo")
			}
			assertContent(t, folder+"/site/sub/file", "created")
			assertContent(t, "site/live-only", "untouched")
		})
	}
}

func TestRestoreRejectsChangedFiles(t *testing.T) {
	home := restoreHome(t)
	n := Node{Path: "/homedir/index.php", Type: "file", Size: 5, Mode: 0644, Modified: time.Unix(1600000000, 0)}
	must(t, os.WriteFile("index.php", []byte("first"), 0600))
	p, err := previewFiles(home, strings.NewReader("saved"), n)
	must(t, err)
	must(t, os.WriteFile("index.php", []byte("later"), 0600))
	if err = applyFiles(home, undoPrefix+token(), p, strings.NewReader("saved"), true, false); !errors.Is(err, changed) {
		t.Fatalf("expected stale preview, got %v", err)
	}
	assertContent(t, "index.php", "later")
	p, err = previewFiles(home, strings.NewReader("saved"), n)
	must(t, err)
	if err = applyFiles(home, undoPrefix+token(), p, strings.NewReader("wrong"), true, false); !errors.Is(err, changed) {
		t.Fatal("corrupt payload accepted")
	}
	assertContent(t, "index.php", "later")
	folder := undoPrefix + token()
	must(t, applyFiles(home, folder, p, strings.NewReader("saved"), true, false))
	must(t, os.WriteFile("index.php", []byte("newer"), 0600))
	if err = applyFiles(home, folder, p, nil, true, true); !errors.Is(err, changed) {
		t.Fatalf("undo did not reject edited file: %v", err)
	}
	assertContent(t, "index.php", "newer")
	assertContent(t, folder+"/index.php", "later")
}

func TestRestoreRejectsRedirection(t *testing.T) {
	home := restoreHome(t)
	outside := t.TempDir()
	must(t, os.Mkdir("original", 0700))
	n := Node{Path: "/homedir/original/file", Type: "file", Size: 3, Mode: 0644, Modified: time.Now()}
	p, err := previewFiles(home, strings.NewReader("abc"), n)
	must(t, err)
	must(t, os.Rename("original", "renamed"))
	must(t, os.Symlink(outside, "original"))
	if err = applyFiles(home, undoPrefix+token(), p, strings.NewReader("abc"), true, false); err == nil {
		t.Fatal("followed symlink")
	}
	if _, err = os.Stat(filepath.Join(outside, "file")); !os.IsNotExist(err) {
		t.Fatal("outside file created")
	}
	for _, bad := range []string{"/homedir/../other", "/mysql/db.sql", "/homedir//x", "/homedir/."} {
		n.Path = bad
		if _, err = previewFiles(home, strings.NewReader("abc"), n); err == nil {
			t.Fatal("unsafe name accepted")
		}
	}
}

func TestReviewExpiryAndPolicy(t *testing.T) {
	r := Repository{Account: Account{Identity: Identity{Name: "alice", UID: 10}}, Work: t.TempDir()}
	tenant, err := openTenant(r)
	must(t, err)
	now := time.Now()
	point, job := token(), token()
	tenant.state = State{OriginalRestore: true, Points: []Point{{ID: point}}, Jobs: []Job{{ID: job, Action: "previewFiles", UID: 10, Point: point, State: "Completed", Totals: &fileTotals{Replace: 1}, Finished: now}}}
	for _, prefix := range []string{"plan-", "payload-"} {
		must(t, os.WriteFile(filepath.Join(r.Work, prefix+job), []byte("{}"), 0600))
	}
	q := Request{Action: "applyFiles", ID: job, Overwrite: true}
	if tenant.request(q, 11, "Reseller", now) != denied {
		t.Fatal("cross-actor approval")
	}
	if tenant.request(q, 10, "Account", now.Add(lifetime)) != missing {
		t.Fatal("expired approval")
	}
	q.Overwrite = false
	if tenant.request(q, 10, "Account", now) != invalid {
		t.Fatal("empty merge should not start")
	}
	tenant.expire(now.Add(lifetime + time.Minute))
	for _, prefix := range []string{"plan-", "payload-"} {
		if _, err := os.Stat(filepath.Join(r.Work, prefix+job)); !os.IsNotExist(err) {
			t.Fatal("expired preview remains")
		}
	}
}

func TestRestoreArchiveRejectsInvalidPaths(t *testing.T) {
	home := restoreHome(t)
	for _, p := range []string{"homedir/site/../secret", "homedir/other/file", "homedir/site/x//z", "/homedir/site/file"} {
		var buffer bytes.Buffer
		tw := tar.NewWriter(&buffer)
		must(t, tw.WriteHeader(&tar.Header{Name: p, Typeflag: tar.TypeReg}))
		must(t, tw.Close())
		if _, err := previewFiles(home, &buffer, Node{Path: "/homedir/site", Type: "dir"}); err == nil {
			t.Fatalf("invalid path accepted: %s", p)
		}
	}
}
