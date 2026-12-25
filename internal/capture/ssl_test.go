package capture

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/testkit"
)

func TestSSLScopedCapture(t *testing.T) {
	root := t.TempDir()
	testkit.Must(t, os.MkdirAll(filepath.Join(root, "homedir", "ssl", "keys"), 0700))
	scope := plan.CaptureScope{Parts: []string{"ssl"}}
	if slices.Contains(pkgacctArgs(scope, "alice", root), "--skiphomedir") {
		t.Fatal("skipped home certificate store")
	}
	testkit.Must(t, stageSSL(scope, root))
	sources, err := storage.Sources(scope, root)
	testkit.Must(t, err)
	if !slices.Equal(sources, []string{"./ssl"}) {
		t.Fatal(sources)
	}
	if _, err = os.Stat(filepath.Join(root, "homedir", "ssl")); !os.IsNotExist(err) {
		t.Fatal("keys still in browsable path")
	}
	linked := t.TempDir()
	testkit.Must(t, os.Symlink(root, filepath.Join(linked, "homedir")))
	if stageSSL(scope, linked) != refuse.Denied {
		t.Fatal("followed home link")
	}
}
