package plan

import (
	"os"
	"path/filepath"
	"testing"

	"thebackup/internal/testkit"
)

// A shared job for files and databases also runs for accounts without databases.
func TestAccountWithoutDatabases(t *testing.T) {
	root := t.TempDir()
	all := &DatabaseFilter{Mode: "all"}
	testkit.Must(t, all.Resolve(nil, false))
	files, err := all.Files(root, MySQLEngine)
	if err != nil || len(files) != 0 || !all.Matches(files, MySQLEngine) {
		t.Fatal(files, err)
	}
	for _, f := range []*DatabaseFilter{{Mode: "all", MaxMiB: 5}, {Mode: "except", Names: []string{"alice_logs"}}} {
		if err := f.Resolve(nil, false); err != DatabaseEmpty {
			t.Fatal("rules that leave nothing", err)
		}
	}
	scope := func(parts ...string) CaptureScope {
		return CaptureScope{Parts: parts, OwnedDumps: map[DatabaseEngine]*DatabaseFilter{MySQLEngine: all}}
	}
	if scope("home", "mysql").NoDatabases() || !scope("mysql").NoDatabases() || scope().NoDatabases() {
		t.Fatal("jobs with nothing to save")
	}
	// The list was empty, but cPanel packed a database after all.
	testkit.Must(t, os.Mkdir(filepath.Join(root, "mysql"), 0700))
	testkit.Must(t, os.WriteFile(filepath.Join(root, "mysql", "grants.txt"), []byte("x"), 0600))
	if _, err = all.Files(root, MySQLEngine); err != nil {
		t.Fatal(err)
	}
	testkit.Must(t, os.WriteFile(filepath.Join(root, "mysql", "alice_shop.sql"), []byte("x"), 0600))
	if _, err = all.Files(root, MySQLEngine); err != DatabaseDumpMissing {
		t.Fatal("dump of an unlisted database", err)
	}
}
