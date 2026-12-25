package service

import (
	"errors"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/database"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestSeparatePostgresAccess(t *testing.T) {
	for _, name := range []string{"psql/1psql_users.sql", "psql/psql_grants.sql", "psql/postgres.tar", "psql/template0.tar", "psql/../bob.tar", "psql/unsafe;name.tar", "mysql/foreign.tar", "pgsql/a.tar.gz.gz"} {
		if database.DumpEngine(name) != "" {
			t.Fatal("unsafe payload", name)
		}
	}
	r := storage.Repository{Account: account.Account{Identity: account.Identity{UID: 20}}, Work: t.TempDir()}
	tenant, err := openTenant(r)
	testkit.Must(t, err)
	pt := storage.Point{ID: system.Token(), Partial: true, Parts: []string{"postgres"}}
	tenant.state = job.State{Points: []storage.Point{pt}, DatabaseRecovery: true}
	q := Request{Action: "downloadDatabase", Path: "psql/alice_data.tar", ID: pt.ID}
	if len(tenant.visiblePoints(20, tenant.state)) != 0 || tenant.request(q, 20, "Account", time.Now()) != refuse.Denied {
		t.Fatal("MySQL grant exposed PostgreSQL")
	}
	tenant.state.PostgresRecovery = true
	if len(tenant.visiblePoints(20, tenant.state)) != 1 || len(tenant.visiblePoints(21, tenant.state)) != 0 {
		t.Fatal("visibility mismatch")
	}
	if err = tenant.request(Request{ID: q.ID, Path: "mysql/alice_data.sql", Action: q.Action}, 20, "Account", time.Now()); !errors.Is(err, refuse.Invalid) {
		t.Fatal("wrong engine")
	}
	if tenant.request(q, 21, "Reseller", time.Now()) != refuse.Denied {
		t.Fatal("reseller")
	}
	testkit.Must(t, tenant.request(q, 20, "Account", time.Now()))
}

func TestDatabaseProblemDoesNotExposeCommandOutput(t *testing.T) {
	for _, issue := range []error{database.PostgresUnavailable, database.PostgresImportFailed, plan.DatabaseEmpty, plan.DatabaseUnavailable, plan.DatabaseChanged, plan.DatabaseDumpMissing} {
		if got := problem(job.Job{}, errors.Join(issue, errors.New("private output"))); got != issue.Error() {
			t.Fatalf("unexpected panel message %q", got)
		}
	}
}
