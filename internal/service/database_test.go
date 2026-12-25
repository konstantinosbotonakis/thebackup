package service

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/database"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestDatabaseScope(t *testing.T) {
	for _, p := range []string{"mysql/../x.sql", "mysql/db.sql/other", "mysql/system.MYI", "mysql/privileges.json", "mysql/mysql.sql", "mysql/sys.sql", "homedir/db.sql", "mysql/x.sql.gz.gz", "mysql/.sql", "mysql/../mysql/test.sql", "mysql/db;test.sql"} {
		if database.Name(p) != "" {
			t.Fatalf("invalid dump accepted %s", p)
		}
	}
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice", UID: 1000}}, Work: t.TempDir()}
	tenant, err := openTenant(r)
	testkit.Must(t, err)
	id := system.Token()
	tenant.state.Points = []storage.Point{{ID: id}}
	for _, action := range []string{"restoreDatabase", "downloadDatabase"} {
		q := Request{Action: action, ID: id, Path: "mysql/alice_store.sql.gz"}
		if tenant.request(q, 1000, "Account", time.Now()) != refuse.Denied {
			t.Fatal("disabled access")
		}
		tenant.state.DatabaseRecovery = true
		if tenant.request(q, 1001, "Reseller", time.Now()) != refuse.Denied {
			t.Fatal("reseller access inherited")
		}
		testkit.Must(t, tenant.request(q, 1000, "Account", time.Now()))
		j := tenant.view().Jobs[0]
		if j.Path != q.Path || j.Point != id {
			t.Fatal("queued payload changed")
		}
		testkit.Must(t, tenant.request(Request{Action: "cancel", ID: j.ID}, 1000, "Account", time.Now()))
		tenant.state.DatabaseRecovery = false
	}
	if !tenant.allowsExport(0, job.State{}, "restoreDatabase", "mysql/old_store.sql") {
		t.Fatal("admin refused")
	}
	tenant.repo.Directory = "/srv/reports"
	if tenant.allowsExport(0, job.State{}, "restoreDatabase", "mysql/old_store.sql") {
		t.Fatal("directory treated as a cPanel account")
	}
}

func TestDatabaseDownloadRevocation(t *testing.T) {
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice", UID: 1000}}, Work: t.TempDir()}
	tenant, err := openTenant(r)
	testkit.Must(t, err)
	now := time.Now()
	id := system.Token()
	tenant.state.DatabaseRecovery = true
	tenant.state.Jobs = []job.Job{{ID: id, Action: "downloadDatabase", Path: "mysql/alice_store.sql", UID: 1000, Finished: now, State: "Completed"}}
	testkit.Must(t, os.WriteFile(filepath.Join(r.Work, "download-"+id), []byte("SQL"), 0600))
	f, _, err := tenant.download(id, 1000, now)
	testkit.Must(t, err)
	f.Close()
	testkit.Must(t, tenant.request(Request{Action: "policy"}, 0, "Administrator", now))
	if f, _, err := tenant.download(id, 1000, now); err == nil {
		f.Close()
		t.Fatal("revoked access still returned a database dump")
	}
}
