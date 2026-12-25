package service

import (
	"errors"
	"testing"
	"time"

	"thebackup/internal/access"
	"thebackup/internal/database"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestDatabaseSwitchGuards(t *testing.T) {
	repo := ftpTestRepo(t)
	repo.UID = 1001
	tnt := &Tenant{repo: repo}
	now := time.Now()
	staged := job.Job{Action: "restoreDatabase", UID: 1001, ID: system.Token(), Point: system.Token(), State: "Completed", Path: "mysql/alice_live.sql.gz", Result: "alice_tb123456789abc", Finished: now, Tables: 1, PrepareSwap: true, DBStamp: system.Token()}
	state := job.State{Jobs: []job.Job{staged}, DatabaseRecovery: true}
	if tnt.swapAccess(1001, state, plan.MySQLEngine) {
		t.Fatal("ordinary copy grant inherited replacement")
	}
	state.MySQLReplace = true
	if !tnt.swapAccess(1001, state, plan.MySQLEngine) || tnt.swapAccess(1001, state, plan.PostgresEngine) {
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
	if _, err := tnt.swapSource(state, staged.ID, 1001, false, now.Add(database.UndoLifetime)); err == nil {
		t.Fatal("expired review")
	}
	for _, edit := range []func(*job.Job){
		func(j *job.Job) { j.Result = "alice_live" }, func(j *job.Job) { j.Result = "alice_other" }, func(j *job.Job) { j.DBStamp = "" },
		func(j *job.Job) { j.PrepareSwap = false }, func(j *job.Job) { j.State = "Partial" }, func(j *job.Job) { j.CleanupUser = "pending" },
		func(j *job.Job) { j.Path = "mysql/../fake.sql" }, func(j *job.Job) { j.Tables = 0 },
	} {
		j := staged
		edit(&j)
		state.Jobs = []job.Job{j}
		if _, err := tnt.swapSource(state, j.ID, 1001, false, now); err == nil {
			t.Fatalf("invalid source %s", j.Result)
		}
	}
	state.Jobs = []job.Job{{Parent: staged.ID, Action: "restoreDatabaseInPlace", Stage: "applyDatabase", State: "Interrupted"}, staged}
	if _, err := tnt.swapSource(state, staged.ID, 1001, false, now); err == nil {
		t.Fatal("replayed unconfirmed switch")
	}
	if !committing((job.Job{Stage: "applyDatabase"})) {
		t.Fatal("commit was cancellable")
	}
	for _, action := range []string{"restoreDatabaseInPlace", "undoDatabase"} {
		j := job.Job{Action: action}
		if !access.Restore(j) {
			t.Fatal("conditions skipped")
		}
		outcome(&j, now, nil, database.SwapConflict)
		if j.State != "Conflict" {
			t.Fatal("stale review did not conflict")
		}
		outcome(&j, now, nil, errors.Join(database.SwapUnknown))
		if j.State != "Partial" || !j.Unconfirmed {
			t.Fatal("uncertain switch reported as complete")
		}
	}
}

func TestDatabaseSwitchInterruption(t *testing.T) {
	for _, action := range []string{"restoreDatabaseInPlace", "undoDatabase"} {
		t.Run(action, func(t *testing.T) {
			r := ftpTestRepo(t)
			r.UID = 1001
			staged := job.Job{ID: system.Token(), UID: r.UID, Path: "psql/alice_shop.tar", Result: "alice_tb123456789abc", Target: "alice_shop", State: "Completed", Action: "restoreDatabase", PrepareSwap: true, Tables: 2, Finished: time.Now(), DBStamp: system.Token()}
			if action == "undoDatabase" {
				staged.Action = "restoreDatabaseInPlace"
				staged.PrepareSwap = false
			}
			running := job.Job{ID: system.Token(), UID: r.UID, Parent: staged.ID, State: "Running", Action: action, Stage: "applyDatabase", Attempt: 1, RetryLimit: 3}
			tenant, err := openTenant(r)
			testkit.Must(t, err)
			testkit.Must(t, tenant.save(job.State{Jobs: []job.Job{running, staged}, PostgresRecovery: true, PostgresReplace: true}))
			tenant.cancel = func() { t.Fatal("cancelled a committing exchange") }
			if err = tenant.request(Request{ID: running.ID, Action: "cancel"}, r.UID, "Account", time.Now()); err != refuse.Busy {
				t.Fatal(err)
			}
			for range 2 {
				tenant, err = openTenant(r)
				testkit.Must(t, err)
				s := tenant.view()
				j := s.Jobs[0]
				if j.State != "Interrupted" || !j.Unconfirmed || j.Problem != database.SwapUnknown.Error() || active(s) {
					t.Fatal("interrupted exchange treated as safe")
				}
				if _, err = tenant.swapSource(s, staged.ID, r.UID, action == "undoDatabase", time.Now()); err == nil {
					t.Fatal("allowed replay")
				}
				if err = tenant.request(Request{ID: j.ID, Action: "retryNow"}, 0, "Administrator", time.Now()); err != refuse.Missing {
					t.Fatal("retry allowed", err)
				}
			}
		})
	}
}
