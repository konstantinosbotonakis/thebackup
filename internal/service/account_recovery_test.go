package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func TestAccountRecoveryAdmission(t *testing.T) {
	a := account.Account{ID: system.Token(), Identity: account.Identity{Name: "alice", UID: 1001}, Held: &account.RecoveryHold{Snapshot: system.Token()}}
	r := storage.Repository{Account: a, Work: t.TempDir()}
	pt := storage.Point{ID: system.Token(), Account: true, Tree: system.Token(), Bytes: 1}
	if !fullPackage(pt) {
		t.Fatal("missing full package")
	}
	partial := pt
	partial.Partial = true
	if fullPackage(partial) || fullPackage(storage.Point{ID: pt.ID}) {
		t.Fatal("incomplete point")
	}
	pt.Archive = &storage.ArchiveInfo{Format: plan.PlainTar}
	if fullPackage(pt) {
		t.Fatal("missing archive")
	}
	j := job.Job{ID: system.Token(), Point: pt.ID, Action: "restoreMissing", State: "Running", Stage: "applyAccount", Attempt: 1}
	offline := job.Job{Action: "restoreMissing", State: "Running", Attempt: 1}
	outcome(&offline, time.Now(), nil, nil)
	if offline.State != "Completed" {
		t.Fatalf("offline hook status: %s", offline.State)
	}
	if !committing(j) {
		t.Fatal("unsafe cancellation")
	}
	tenant := &Tenant{repo: r, state: job.State{Jobs: []job.Job{j}}}
	if tenant.changeJob(tenant.state, Request{ID: j.ID, Action: "cancel"}, 0, time.Now()) != refuse.Busy {
		t.Fatal("cancelled handoff")
	}
	outcome(&j, time.Now(), context.Canceled, context.Canceled)
	if !j.Unconfirmed || j.State != "Partial" || j.Retryable(context.Canceled) {
		t.Fatal("unsafe retry", j)
	}
	outcome(&j, time.Now(), nil, nil)
	if j.State != "Review" {
		t.Fatal("claimed complete recovery")
	}
	if _, err := os.Stat(filepath.Join(r.Work, "state.json")); !os.IsNotExist(err) {
		t.Fatal("live state written")
	}
}
