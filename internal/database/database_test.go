package database

import (
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"strings"
	"testing"

	"thebackup/internal/testkit"
)

func TestDatabaseNaming(t *testing.T) {
	for _, rule := range []MySQLLimits{{"alice_", 32, 64}, {"verylong_", 16, 64}, {"", 32, 64}} {
		account := "alice"
		if rule.Prefix == "verylong_" {
			account = "verylongname"
		}
		db, user, err := rule.Names(account)
		testkit.Must(t, err)
		if !strings.HasPrefix(db, rule.Prefix) || !strings.HasPrefix(user, rule.Prefix) || len(user) > rule.User || len(db) > rule.Database || user == db {
			t.Fatal("unsafe name")
		}
	}
	for _, rule := range []MySQLLimits{{"bob_", 32, 64}, {"../", 32, 64}, {"alice_", 4, 64}, {"alice_", 32, 12}} {
		if _, _, err := rule.Names("alice"); err == nil {
			t.Fatalf("accepted invalid naming restrictions %+v", rule)
		}
	}
}

func TestSQLImport(t *testing.T) {
	if os.Getenv("TEST_DATABASE_CLIENT") != "1" {
		t.Skip("requires a disposable MySQL or MariaDB container")
	}
	if _, err := os.Stat("/.dockerenv"); err != nil {
		t.Fatal("requires Docker")
	}
	password := os.Getenv("TEST_DATABASE_SECRET")
	if len(password) < 32 {
		t.Fatal("missing temporary login")
	}
	c := Importer{"alice_test", password, "alice_sandbox", 65534, 65534}
	f, err := os.Open("/tmp/original.sql")
	testkit.Must(t, err)
	count, err := c.Restore(t.Context(), f, false)
	f.Close()
	testkit.Must(t, err)
	if count != 2 {
		t.Fatalf("expected 2 tables, got %d", count)
	}
	var output bytes.Buffer
	testkit.Must(t, c.client(t.Context(), strings.NewReader("SELECT name FROM inventory ORDER BY id;\n"), &output))
	if strings.TrimSpace(output.String()) != "desk\nchair" {
		t.Fatal("unexpected restored rows")
	}
	if _, err = c.Restore(t.Context(), strings.NewReader("CREATE TABLE bob_live.changed(id int);\n"), false); err == nil {
		t.Fatal("wrote to another database")
	}
	if _, err = c.Restore(t.Context(), strings.NewReader("INVALID SQL;\n"), false); err == nil {
		t.Fatal("invalid import accepted")
	}
	cut, err := os.Open("/tmp/cut.sql")
	testkit.Must(t, err)
	if _, err = c.Restore(t.Context(), cut, false); err != ImportCut {
		t.Fatal("dump that stops at a damaged table", err)
	}
	cut.Close()
	testkit.Must(t, c.client(t.Context(), strings.NewReader("DROP TABLE a_customers,orders;\n"), nil))
	if err = c.load(t.Context(), strings.NewReader("DROP TABLE inventory;\n"), fullDir()); !errors.Is(err, ImportFull) {
		t.Fatal("import on a full disk", err)
	}
	if dir := c.dataDir(t.Context()); dir != "/tmp/db/" {
		t.Fatal("data directory", dir)
	}
	if err = c.load(t.Context(), strings.NewReader("CREATE VIEW names AS SELECT name FROM inventory;\n"), ""); !errors.Is(err, ImportParts) {
		t.Fatal("view", err)
	}
	if _, err = c.Restore(t.Context(), strings.NewReader("invalid gzip"), true); err == nil {
		t.Fatal("invalid gzip accepted")
	}
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	_, err = z.Write([]byte("CREATE TABLE extra(id int);\n"))
	testkit.Must(t, err)
	testkit.Must(t, z.Close())
	count, err = c.Restore(t.Context(), &buf, true)
	testkit.Must(t, err)
	if count != 3 {
		t.Fatal("gzip restore failed")
	}
}
