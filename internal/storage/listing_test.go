package storage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thebackup/internal/refuse"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// An account can put millions of files into one folder. Showing them must not
// take the memory of the service, and the folder itself can still be restored.
func TestListingWithoutEnd(t *testing.T) {
	dir := t.TempDir()
	r := Repository{Work: dir, Restic: filepath.Join(dir, "engine"), Key: filepath.Join(dir, "key")}
	name := strings.Repeat("a", 200)
	engine := fmt.Sprintf(`#!/bin/sh
rows(){ yes "$1" | head -n 200000; }
case "$1" in
 ls) echo '{"struct_type":"snapshot"}'
  echo '{"type":"dir","path":"/homedir/cache","name":"cache"}'
  rows '{"type":"file","path":"/homedir/cache/%[1]s","name":"%[1]s","size":5}';;
 diff) rows '{"message_type":"change","path":"/cache/%[1]s%[1]s","modifier":"+"}';;
 snapshots) rows '{"id":"%[1]s"}';;
 dump) echo content;;
esac
`, name)
	testkit.Must(t, os.WriteFile(r.Restic, []byte(engine), 0700))
	ctx, id := t.Context(), system.Token()
	if _, _, err := r.Browse(ctx, id, "homedir/cache"); !errors.Is(err, refuse.TooLarge) {
		t.Error("the list of a folder has no limit", err)
	}
	if _, err := r.Compare(ctx, id, system.Token()); !errors.Is(err, refuse.TooLarge) {
		t.Error("a comparison has no limit", err)
	}
	if _, err := r.Snapshots(ctx); !errors.Is(err, refuse.TooLarge) {
		t.Error("the list of backups has no limit", err)
	}
	out, err := os.CreateTemp(dir, "export-")
	testkit.Must(t, err)
	defer out.Close()
	if n, err := r.Export(ctx, id, "homedir/cache", out); err != nil || n.Type != "dir" {
		t.Error("a large folder cannot be restored", n, err)
	}
}
