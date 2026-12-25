package main

import (
	"errors"
	"strings"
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

// A live website keeps writing. Only what the exchange depends on may count.
func TestLiveDatabaseProof(t *testing.T) {
	image := func(tables, content string) dbImage {
		return dbImage{Names: []string{"cache", "items"}, Identity: tables, Content: content, Bytes: 9, tables: strings.Fields(tables)}
	}
	before := dbInspection{Live: image("cache:1 items:2", ""), Copy: image("cache:3 items:4", "backup"), Access: "grants"}
	mysql, postgres := dbPair{Engine: mysqlEngine}, dbPair{Engine: postgresEngine}
	busier := before
	busier.Live = image("cache:9 items:2", "")
	if reviewDigest(mysql.approved(before)) != reviewDigest(mysql.approved(busier)) || reviewDigest(postgres.approved(before)) == reviewDigest(postgres.approved(busier)) {
		t.Fatal("live writes and the review")
	}
	busier.Live.Names = []string{"cache", "items", "new"}
	if reviewDigest(mysql.approved(before)) == reviewDigest(mysql.approved(busier)) {
		t.Fatal("a new live table was not reviewed")
	}
	for name, c := range map[string]struct {
		after            dbInspection
		moved, untouched bool
	}{
		"moved":                    {dbInspection{Live: image("cache:3 items:4", ""), Copy: image("cache:1 items:2", "orders"), Access: "grants"}, true, false},
		"emptied before and after": {dbInspection{Live: image("cache:9 items:4", ""), Copy: image("cache:8 items:2", "orders"), Access: "grants"}, true, false},
		"number not visible":       {dbInspection{Live: image("items:4", ""), Copy: image("cache:8 items:2", "orders"), Access: "grants"}, true, false},
		"restored tables emptied":  {dbInspection{Live: image("cache:9 items:10", ""), Copy: image("cache:8 items:2", "orders"), Access: "grants"}, true, false},
		"nothing happened":         {dbInspection{Live: image("cache:9 items:2", ""), Copy: image("cache:3 items:4", "backup"), Access: "grants"}, false, true},
		"copy was edited":          {dbInspection{Live: image("cache:1 items:2", ""), Copy: image("cache:3 items:4", "edited"), Access: "grants"}, false, false},
		"one table moved by hand":  {dbInspection{Live: image("cache:3 items:2", ""), Copy: image("items:4", "backup"), Access: "grants"}, false, false},
		"no trace of either":       {dbInspection{Live: image("cache:9 items:10", ""), Copy: image("cache:11 items:12", "orders"), Access: "grants"}, false, false},
		"access changed":           {dbInspection{Live: image("cache:3 items:4", ""), Copy: image("cache:1 items:2", "orders"), Access: "other"}, false, false},
	} {
		if moved, untouched := mysql.exchanged(before, c.after); moved != c.moved || untouched != c.untouched {
			t.Errorf("%s: moved=%v untouched=%v", name, moved, untouched)
		}
	}
	// Undo looks at the previous data. New orders on the website do not matter.
	after := dbInspection{Live: image("saved", ""), Copy: image("live", "orders")}
	stamp := mysql.stamp(after, true)
	after.Live = image("later", "")
	if mysql.stamp(after, true) != stamp || postgres.stamp(after, true) == postgres.stamp(dbInspection{Live: image("saved", ""), Copy: after.Copy}, true) {
		t.Fatal("undo stamp")
	}
	after.Copy.Content = "edited"
	if mysql.stamp(after, true) == stamp {
		t.Fatal("edited previous data accepted")
	}
	if guard := mysqlSwitchGuard(Account{}, dbPair{Live: "alice_live", Copy: "alice_tb000000000000"}); strings.Contains(guard, "PROCESSLIST WHERE DB IN") || !strings.Contains(guard, "PROCESSLIST WHERE DB='alice_tb000000000000'") {
		t.Fatal("connection guard")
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
