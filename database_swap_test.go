package main

import (
	"errors"
	"testing"
	"time"
)

func TestDatabaseSwitchGuards(t *testing.T) {
	repo := ftpTestRepo(t)
	repo.UID = 1001
	tnt := &Tenant{repo: repo}
	now := time.Now()
	staged := Job{Action: "restoreDatabase", UID: 1001, ID: token(), Point: token(), State: "Completed", Path: "mysql/alice_live.sql.gz", Result: "alice_tb123456789abc", Finished: now, Tables: 1, PrepareSwap: true, DBStamp: token()}
	state := State{Jobs: []Job{staged}, DatabaseRecovery: true}
	if tnt.swapAccess(1001, state, mysqlEngine) {
		t.Fatal("ordinary copy grant inherited replacement")
	}
	state.MySQLReplace = true
	if !tnt.swapAccess(1001, state, mysqlEngine) || tnt.swapAccess(1001, state, postgresEngine) {
		t.Fatal("engine grants")
	}
	if _, err := tnt.swapSource(state, staged.ID, 1001, false, now); err != nil {
		t.Fatal(err)
	}
	for _, uid := range []uint32{0, 1002, 1003} {
		if _, err := tnt.swapSource(state, staged.ID, uid, false, now); err == nil {
			t.Fatal("changed actor", uid)
		}
	}
	if _, err := tnt.swapSource(state, staged.ID, 1001, false, now.Add(dbUndoLifetime)); err == nil {
		t.Fatal("expired review")
	}
	for _, edit := range []func(*Job){
		func(j *Job) { j.Result = "alice_live" }, func(j *Job) { j.Result = "alice_other" }, func(j *Job) { j.DBStamp = "" },
		func(j *Job) { j.PrepareSwap = false }, func(j *Job) { j.State = "Partial" }, func(j *Job) { j.CleanupUser = "pending" },
		func(j *Job) { j.Path = "mysql/../fake.sql" }, func(j *Job) { j.Tables = 0 },
	} {
		j := staged
		edit(&j)
		state.Jobs = []Job{j}
		if _, err := tnt.swapSource(state, j.ID, 1001, false, now); err == nil {
			t.Fatalf("invalid source %s", j.Result)
		}
	}
	state.Jobs = []Job{{Parent: staged.ID, Action: "restoreDatabaseInPlace", Stage: "applyDatabase", State: "Interrupted"}, staged}
	if _, err := tnt.swapSource(state, staged.ID, 1001, false, now); err == nil {
		t.Fatal("replayed unconfirmed switch")
	}
	if !(Job{Stage: "applyDatabase"}).committing() {
		t.Fatal("commit was cancellable")
	}
	for _, action := range []string{"restoreDatabaseInPlace", "undoDatabase"} {
		j := Job{Action: action}
		if !j.restore() {
			t.Fatal("conditions skipped")
		}
		j.outcome(now, nil, dbSwapConflict)
		if j.State != "Conflict" {
			t.Fatal("stale review did not conflict")
		}
		j.outcome(now, nil, errors.Join(dbSwapUnknown))
		if j.State != "Partial" || !j.Unconfirmed {
			t.Fatal("uncertain switch reported as complete")
		}
	}
}
func TestMySQLRenameOrdering(t *testing.T) {
	pair := dbPair{Engine: mysqlEngine, Live: "alice_live", Copy: "alice_tb000000000000"}
	before := dbInspection{Live: dbImage{Names: []string{"items", "old"}}, Copy: dbImage{Names: []string{"items", "new"}}}
	if _, err := mysqlRename(pair, before); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"a.b", "x\x60y", "/other", "~", "mysql;x", "\nfoo"} {
		before.Copy.Names[0] = bad
		if _, err := mysqlRename(pair, before); err == nil {
			t.Fatal("unsafe name", bad)
		}
	}
}

func TestDatabaseSwitchInterruption(t *testing.T) {
	for _, action := range []string{"restoreDatabaseInPlace", "undoDatabase"} {
		t.Run(action, func(t *testing.T) {
			r := ftpTestRepo(t)
			r.UID = 1001
			staged := Job{ID: token(), UID: r.UID, Path: "psql/alice_shop.tar", Result: "alice_tb123456789abc", Target: "alice_shop", State: "Completed", Action: "restoreDatabase", PrepareSwap: true, Tables: 2, Finished: time.Now(), DBStamp: token()}
			if action == "undoDatabase" {
				staged.Action = "restoreDatabaseInPlace"
				staged.PrepareSwap = false
			}
			running := Job{ID: token(), UID: r.UID, Parent: staged.ID, State: "Running", Action: action, Stage: "applyDatabase", Attempt: 1, RetryLimit: 3}
			tenant, err := openTenant(r)
			must(t, err)
			must(t, tenant.save(State{Jobs: []Job{running, staged}, PostgresRecovery: true, PostgresReplace: true}))
			tenant.cancel = func() { t.Fatal("cancelled a committing exchange") }
			if err = tenant.request(Request{ID: running.ID, Action: "cancel"}, r.UID, "Account", time.Now()); err != busy {
				t.Fatal(err)
			}
			for range 2 {
				tenant, err = openTenant(r)
				must(t, err)
				s := tenant.view()
				j := s.Jobs[0]
				if j.State != "Interrupted" || !j.Unconfirmed || j.Problem != dbSwapUnknown.Error() || s.active() {
					t.Fatal("interrupted exchange treated as safe")
				}
				if _, err = tenant.swapSource(s, staged.ID, r.UID, action == "undoDatabase", time.Now()); err == nil {
					t.Fatal("allowed replay")
				}
				if err = tenant.request(Request{ID: j.ID, Action: "retryNow"}, 0, "Administrator", time.Now()); err != missing {
					t.Fatal("retry allowed", err)
				}
			}
		})
	}
}
func TestDatabaseSwitchVersions(t *testing.T) {
	for version, want := range map[string]string{"5.7.44": "", "8.0.45": "INNODB_TABLES", "10.6.1-MariaDB": "", "10.6.2-MariaDB": "INNODB_SYS_TABLES", "10.11.16-MariaDB": "INNODB_SYS_TABLES", "unknown": ""} {
		catalog, err := mysqlCatalog(version)
		if catalog != want || (err != nil) != (want == "") {
			t.Fatal(version, catalog, err)
		}
	}
}
