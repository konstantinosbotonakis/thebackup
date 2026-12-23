package main

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDatabaseScope(t *testing.T) {
	for _, p := range []string{"mysql/../x.sql", "mysql/db.sql/other", "mysql/system.MYI", "mysql/privileges.json", "mysql/mysql.sql", "mysql/sys.sql", "homedir/db.sql", "mysql/x.sql.gz.gz", "mysql/.sql", "mysql/../mysql/test.sql", "mysql/db;test.sql"} {
		if databaseName(p) != "" {
			t.Fatalf("invalid dump accepted %s", p)
		}
	}
	r := Repository{Account: Account{Identity: Identity{Name: "alice", UID: 1000}}, Work: t.TempDir()}
	tenant, err := openTenant(r)
	must(t, err)
	id := token()
	tenant.state.Points = []Point{{ID: id}}
	for _, action := range []string{"restoreDatabase", "downloadDatabase"} {
		q := Request{Action: action, ID: id, Path: "mysql/alice_store.sql.gz"}
		if tenant.request(q, 1000, "Account", time.Now()) != denied {
			t.Fatal("disabled access")
		}
		tenant.state.DatabaseRecovery = true
		if tenant.request(q, 1001, "Reseller", time.Now()) != denied {
			t.Fatal("reseller access inherited")
		}
		must(t, tenant.request(q, 1000, "Account", time.Now()))
		j := tenant.view().Jobs[0]
		if j.Path != q.Path || j.Point != id {
			t.Fatal("queued payload changed")
		}
		must(t, tenant.request(Request{Action: "cancel", ID: j.ID}, 1000, "Account", time.Now()))
		tenant.state.DatabaseRecovery = false
	}
	if !tenant.allowsExport(0, State{}, "restoreDatabase", "mysql/old_store.sql") {
		t.Fatal("admin refused")
	}
	tenant.repo.Directory = "/srv/reports"
	if tenant.allowsExport(0, State{}, "restoreDatabase", "mysql/old_store.sql") {
		t.Fatal("directory treated as a cPanel account")
	}
}

func TestDatabaseNaming(t *testing.T) {
	for _, rule := range []mysqlLimits{{"alice_", 32, 64}, {"verylong_", 16, 64}, {"", 32, 64}} {
		account := "alice"
		if rule.Prefix == "verylong_" {
			account = "verylongname"
		}
		db, user, err := rule.names(account)
		must(t, err)
		if !strings.HasPrefix(db, rule.Prefix) || !strings.HasPrefix(user, rule.Prefix) || len(user) > rule.User || len(db) > rule.Database || user == db {
			t.Fatal("unsafe name")
		}
	}
	for _, rule := range []mysqlLimits{{"bob_", 32, 64}, {"../", 32, 64}, {"alice_", 4, 64}, {"alice_", 32, 12}} {
		if _, _, err := rule.names("alice"); err == nil {
			t.Fatalf("accepted invalid naming restrictions %+v", rule)
		}
	}
}

func TestDatabaseDownloadRevocation(t *testing.T) {
	r := Repository{Account: Account{Identity: Identity{Name: "alice", UID: 1000}}, Work: t.TempDir()}
	tenant, err := openTenant(r)
	must(t, err)
	now := time.Now()
	id := token()
	tenant.state.DatabaseRecovery = true
	tenant.state.Jobs = []Job{{ID: id, Action: "downloadDatabase", Path: "mysql/alice_store.sql", UID: 1000, Finished: now, State: "Completed"}}
	must(t, os.WriteFile(filepath.Join(r.Work, "download-"+id), []byte("SQL"), 0600))
	f, _, err := tenant.download(id, 1000, now)
	must(t, err)
	f.Close()
	must(t, tenant.request(Request{Action: "policy"}, 0, "Administrator", now))
	if f, _, err := tenant.download(id, 1000, now); err == nil {
		f.Close()
		t.Fatal("revoked access still returned a database dump")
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
	c := importer{"alice_test", password, "alice_sandbox", 65534, 65534}
	f, err := os.Open("/tmp/original.sql")
	must(t, err)
	count, err := c.restore(t.Context(), f, false)
	f.Close()
	must(t, err)
	if count != 2 {
		t.Fatalf("expected 2 tables, got %d", count)
	}
	var output bytes.Buffer
	must(t, c.client(t.Context(), strings.NewReader("SELECT name FROM inventory ORDER BY id;\n"), &output))
	if strings.TrimSpace(output.String()) != "desk\nchair" {
		t.Fatal("unexpected restored rows")
	}
	if _, err = c.restore(t.Context(), strings.NewReader("CREATE TABLE bob_live.changed(id int);\n"), false); err == nil {
		t.Fatal("wrote to another database")
	}
	if _, err = c.restore(t.Context(), strings.NewReader("INVALID SQL;\n"), false); err == nil {
		t.Fatal("invalid import accepted")
	}
	if _, err = c.restore(t.Context(), strings.NewReader("invalid gzip"), true); err == nil {
		t.Fatal("invalid gzip accepted")
	}
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	_, err = z.Write([]byte("CREATE TABLE extra(id int);\n"))
	must(t, err)
	must(t, z.Close())
	count, err = c.restore(t.Context(), &buf, true)
	must(t, err)
	if count != 3 {
		t.Fatal("gzip restore failed")
	}
}
