package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"thebackup/internal/account"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// The size of the copy of a 4 GB website took 120 seconds to read from a real
// Storage Box without the cache, and 4 seconds with it.
func TestSizeIsReadWithTheCache(t *testing.T) {
	dir, id := t.TempDir(), system.Token()
	engine := filepath.Join(dir, "engine")
	script := fmt.Sprintf(`#!/bin/sh
case "$1 $*" in
cat*) echo '{"id":"%s"}';;
snapshots*) echo '[]';;
stats*--no-cache*) exit 1;;
stats*) test -n "$RESTIC_CACHE_DIR" && echo '{"total_size":42}';;
esac
`, id)
	testkit.Must(t, os.WriteFile(engine, []byte(script), 0700))
	r := Repository{Account: account.Account{ID: system.Token(), Repo: filepath.Join(dir, "repo"), RepositoryIDs: map[string]string{"key": id}}, Work: dir, Restic: engine, Key: filepath.Join(dir, "key.key")}
	report, err := r.InspectStorage(t.Context())
	testkit.Must(t, err)
	if report.Referenced != 42 || !report.Pinned {
		t.Fatal(report)
	}
}
