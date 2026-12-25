package service

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"thebackup/internal/account"
	"thebackup/internal/files"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// Linux allows line breaks and backslashes in names. Such files are listed
// and come back one by one, into a new folder and to their old place.
func TestOddNamesOneByOne(t *testing.T) {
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
	odd := []string{"back\\slash", "line\nbreak", "return\rhere", "folder\nodd/in\\side"}
	for _, name := range append([]string{"plain"}, odd...) {
		file := filepath.Join(stage, "homedir", "site", name)
		testkit.Must(t, os.MkdirAll(filepath.Dir(file), 0755))
		testkit.Must(t, os.WriteFile(file, []byte("saved "+name), 0644))
	}
	testkit.Must(t, r.Backup(ctx, stage))
	points, err := r.Snapshots(ctx)
	testkit.Must(t, err)
	id := points[0].ID
	_, entries, err := r.Browse(ctx, id, "homedir/site")
	testkit.Must(t, err)
	var names []string
	for _, n := range entries {
		names = append(names, n.Name)
		if n.WholeFolder {
			t.Errorf("%q can come back on its own", n.Name)
		}
	}
	slices.Sort(names)
	if want := []string{"back\\slash", "folder\nodd", "line\nbreak", "plain", "return\rhere"}; !slices.Equal(names, want) {
		t.Fatalf("the folder shows %q, saved were %q", names, want)
	}
	home := restoreHome(t)
	for i, name := range odd {
		path := "homedir/site/" + name
		if !storage.AllowedPath(22, "copy", path) || !storage.AllowedPath(22, "browse", path) {
			t.Fatalf("%q refused", path)
		}
		out, err := os.CreateTemp(root, "export-")
		testkit.Must(t, err)
		n, err := r.Export(ctx, id, path, out)
		testkit.Must(t, err)
		folder := "TheBackup-" + system.Token()[:12]
		testkit.Must(t, system.Extract(out, folder, n.Type, strings.TrimPrefix(n.Path, "/")))
		assertContent(t, filepath.Join(folder, filepath.Base(name)), "saved "+name)

		_, err = out.Seek(0, 0)
		testkit.Must(t, err)
		if i%2 == 0 {
			testkit.Must(t, os.MkdirAll(filepath.Dir("site/"+name), 0755))
			testkit.Must(t, os.WriteFile("site/"+name, []byte("live"), 0644))
		}
		plan, err := files.PreviewFiles(home, out, n)
		testkit.Must(t, err)
		_, err = out.Seek(0, 0)
		testkit.Must(t, err)
		undo := files.UndoPrefix + system.Token()
		testkit.Must(t, files.ApplyFiles(home, undo, plan, out, true, false))
		assertContent(t, "site/"+name, "saved "+name)
		testkit.Must(t, files.ApplyFiles(home, undo, plan, nil, true, true))
		if i%2 == 0 {
			assertContent(t, "site/"+name, "live")
		} else if _, err := os.Lstat("site/" + name); !os.IsNotExist(err) {
			t.Fatalf("%q is still there after the undo", name)
		}
	}
	for _, bad := range []string{"homedir/../mysql", "homedir/site/..", "homedir//site", "homedir/a\x00b", "homedir/\xff", "homedir2/a\nb", "../a\\b"} {
		if storage.AllowedPath(22, "copy", bad) {
			t.Errorf("accepted %q", bad)
		}
	}
}
