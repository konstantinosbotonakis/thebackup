package storage

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"thebackup/internal/plan"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestDatabaseResolution(t *testing.T) {
	size, large := int64(1<<20), int64(1<<20)+1
	rows := []plan.DatabaseInfo{{Name: "alice_shop", Bytes: &size}, {Name: "alice_reports", Bytes: &large}, {Name: "alice_blog", Bytes: &size}}
	f := &plan.DatabaseFilter{Mode: "only", Names: []string{"alice_shop", "alice_reports"}, MaxMiB: 1}
	testkit.Must(t, f.Resolve(rows, true))
	if !slices.Equal(f.Selected, []string{"alice_shop"}) || f.Skipped != 2 {
		t.Fatal("wrong size boundary")
	}
	if err := f.Normalized().Resolve(rows[:1], false); err != plan.DatabaseChanged {
		t.Fatal("disappeared selection")
	}
	if err := f.Normalized().Resolve([]plan.DatabaseInfo{{Name: "alice_shop", Bytes: nil}, {Name: "alice_reports", Bytes: &size}}, true); err != plan.DatabaseUnavailable {
		t.Fatal("unknown size treated as zero")
	}
	f = &plan.DatabaseFilter{Mode: "except", Names: []string{"alice_reports"}}
	testkit.Must(t, f.Resolve(rows, true))
	if !slices.Equal(f.Selected, []string{"alice_blog", "alice_shop"}) {
		t.Fatal("exclusion missed")
	}
	if err := f.Normalized().Resolve(rows[:1], true); err != plan.DatabaseChanged {
		t.Fatal("accepted foreign exclusion on save")
	}
	testkit.Must(t, f.Normalized().Resolve(rows[:1], false))
	if err := f.Normalized().Resolve(rows[1:2], false); err != plan.DatabaseEmpty {
		t.Fatal("empty selection")
	}
	original := plan.BackupPlan{ID: system.Token(), Scope: plan.CaptureScope{Parts: []string{"mysql"}, MySQL: f}}
	next := original
	next.Scope.MySQL = f.Normalized()
	testkit.Must(t, next.Scope.MySQL.Resolve(append(rows, plan.DatabaseInfo{Name: "alice_new", Bytes: &size}), false))
	if original.Group() == next.Group() || original.Scope.EqualSelection(next.Scope) {
		t.Fatal("new database did not separate expiry")
	}
	raw, err := json.Marshal(next)
	testkit.Must(t, err)
	if bytes.Contains(raw, []byte("alice_new")) {
		t.Fatal("resolved set leaked into saved policy")
	}
	pt := Point{}
	testkit.Must(t, pt.ReadTags([]string{"account", next.Tag(), next.Scope.DBTag()}))
	if pt.Group != next.Group() || pt.SelectedDatabases != 3 || pt.SkippedDatabases != 1 || !pt.Partial || pt.Account {
		t.Fatal("incorrect snapshot tags")
	}
	if strings.Contains(next.Tag(), "alice_") {
		t.Fatal("database name in public tag")
	}
}

func TestDatabaseFileAllowlist(t *testing.T) {
	root := t.TempDir()
	mysql := filepath.Join(root, "mysql")
	pg := filepath.Join(root, "psql")
	testkit.Must(t, os.Mkdir(mysql, 0700))
	testkit.Must(t, os.Mkdir(pg, 0700))
	for _, name := range []string{"mysql.sql", "mysql/alice_keep.sql", "mysql/alice_other.sql", "mysql/bob_sibling.sql", "mysql/privileges.json", "psql/psql_grants.sql", "psql/1psql_users.sql"} {
		testkit.Must(t, os.WriteFile(filepath.Join(root, name), []byte("SELECT 1;\n"), 0600))
	}
	var data bytes.Buffer
	tw := tar.NewWriter(&data)
	testkit.Must(t, tw.WriteHeader(&tar.Header{Name: "toc.dat", Size: 5, Typeflag: tar.TypeReg}))
	_, err := tw.Write([]byte("PGDMP"))
	testkit.Must(t, err)
	testkit.Must(t, tw.WriteHeader(&tar.Header{Name: "123.dat", Size: 2048, Typeflag: tar.TypeReg}))
	_, err = tw.Write(make([]byte, 2048))
	testkit.Must(t, err)
	testkit.Must(t, tw.Close())
	testkit.Must(t, os.WriteFile(filepath.Join(pg, "alice_pg.tar"), data.Bytes(), 0600))
	mysqlRule := &plan.DatabaseFilter{Mode: "only", Names: []string{"alice_keep"}, Selected: []string{"alice_keep"}}
	pgRule := &plan.DatabaseFilter{Mode: "only", Names: []string{"alice_pg"}, Selected: []string{"alice_pg"}}
	scope := plan.CaptureScope{Parts: []string{"mysql", "postgres"}, MySQL: mysqlRule, Postgres: pgRule}
	files, err := Sources(scope, root)
	testkit.Must(t, err)
	if !slices.Equal(files, []string{"./mysql/alice_keep.sql", "./psql/alice_pg.tar"}) {
		t.Fatal(files)
	}
	if _, err = mysqlRule.Normalized().Files(root, plan.MySQLEngine); err != plan.DatabaseEmpty {
		t.Fatal("unresolved filter broadened")
	}
	file := filepath.Join(mysql, "alice_keep.sql")
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	_, err = gz.Write([]byte("SELECT 1;\n"))
	testkit.Must(t, err)
	testkit.Must(t, gz.Close())
	testkit.Must(t, os.WriteFile(file+".gz", compressed.Bytes(), 0600))
	if _, err = Sources(scope, root); err != plan.DatabaseDumpMissing {
		t.Fatal("ambiguous dump accepted")
	}
	testkit.Must(t, os.Rename(file, file+".original"))
	_, err = Sources(scope, root)
	testkit.Must(t, err)
	testkit.Must(t, os.WriteFile(file+".gz", compressed.Bytes()[:compressed.Len()-4], 0600))
	if _, err = Sources(scope, root); err != plan.DatabaseDumpMissing {
		t.Fatal("truncated gzip accepted")
	}
	testkit.Must(t, os.WriteFile(file+".gz", []byte("invalid"), 0600))
	if _, err = Sources(scope, root); err != plan.DatabaseDumpMissing {
		t.Fatal("bad gzip accepted")
	}
	testkit.Must(t, os.Rename(file+".gz", file+".invalid"))
	testkit.Must(t, os.Symlink(file+".original", file))
	if _, err = Sources(scope, root); err != plan.DatabaseDumpMissing {
		t.Fatal("linked dump accepted")
	}
	testkit.Must(t, os.Rename(file, file+".symlink"))
	testkit.Must(t, os.Link(file+".original", file))
	if _, err = Sources(scope, root); err != plan.DatabaseDumpMissing {
		t.Fatal("hardlink accepted")
	}
	testkit.Must(t, os.WriteFile(filepath.Join(pg, "alice_pg.tar"), data.Bytes()[:1600], 0600))
	if _, err = pgRule.Files(root, plan.PostgresEngine); err != plan.DatabaseDumpMissing {
		t.Fatal("PostgreSQL archive with truncated table data accepted")
	}
	testkit.Must(t, os.WriteFile(filepath.Join(pg, "alice_pg.tar"), nil, 0600))
	if _, err = pgRule.Files(root, plan.PostgresEngine); err != plan.DatabaseDumpMissing {
		t.Fatal("empty archive accepted")
	}
}
