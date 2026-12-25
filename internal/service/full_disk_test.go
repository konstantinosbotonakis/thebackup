package service

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"thebackup/internal/hooks"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// A full disk refuses every new state file. Once there is space again, the
// account must go on without a restart of the service.
func TestFullDiskWithAfterHook(t *testing.T) {
	h := sampleHook()
	h.When, h.Event = "after", "backup"
	work := t.TempDir()
	tenant, err := openTenant(storage.Repository{Work: work})
	testkit.Must(t, err)
	tenant.hooks = &hookStore{book: hooks.Book{Items: []hooks.Definition{h}}}
	now := time.Now()
	j := job.Job{ID: system.Token(), Action: "backup", State: "Running", Stage: "capture", Attempt: 1, Started: now, Created: now}
	if !tenant.hooks.snapshot().SelectHooks(tenant.repo, &j) {
		t.Fatal("no hook selected")
	}
	testkit.Must(t, tenant.save(job.State{Jobs: []job.Job{j}, Schedule: "00:00"}))
	tenant.repo.Work = filepath.Join(work, "full")
	tenant.finish(t.Context(), t.Context(), j, nil, errors.New("no space left on device"))
	got := tenant.view().Jobs[0]
	if got.State != "Failed" || hooks.AfterPending(got) {
		t.Fatal("the account stays busy", got.State, got.Hooks)
	}
	if items := queueItems(map[string]*Tenant{"alice": tenant}, now); len(items) != 0 {
		t.Fatal("the job still shows as running")
	}
	tenant.repo.Work = work
	if !tenant.due(now) {
		t.Fatal("the schedule stopped")
	}
}

func TestFullDiskWhileAdmittingSharedJob(t *testing.T) {
	g := sampleGroup()
	g.Plan.ID, g.Version = system.Token(), system.Token()
	s := Service{wake: make(chan struct{}, 1), tenants: map[string]*Tenant{}}
	s.groups.wake = make(chan struct{}, 1)
	s.runs.file = filepath.Join(t.TempDir(), "runs")
	now := time.Now()
	run := groupRun{ID: system.Token(), PlanID: g.Plan.ID, Version: g.Version, Event: "backupJob", Definition: definition(g), Created: now, Phase: "Admitting", Status: "Queued", gate: &atomic.Uint32{}}
	run.Counts.Matched = 2
	testkit.Must(t, s.runs.save(run))
	tenant, err := openTenant(storage.Repository{Work: t.TempDir()})
	testkit.Must(t, err)
	s.tenants["alice"] = tenant
	testkit.Must(t, tenant.save(job.State{Jobs: []job.Job{{ID: system.Token(), Action: "backup", State: "Queued", Created: now, GroupRun: run.ID, GroupGate: run.gate, PlanID: run.PlanID, GroupVersion: run.Version}}}))
	good := s.runs.file
	s.runs.file = filepath.Join(filepath.Dir(good), "full", "runs")
	s.abandonRun(run, 1)
	s.runs.file = good
	for range 5 {
		s.advanceRuns(t.Context(), now, "", true, false)
	}
	if r := s.runs.snapshot()[0]; r.Phase != "Done" || r.Status != "Interrupted" || active(tenant.view()) {
		t.Fatal("the shared job waits forever", r.Phase, r.Status, tenant.view().Jobs[0].State)
	}
}

// Without a saved note no program may start. Trying again at once would keep a
// processor busy and fill the log.
func TestFullDiskDoesNotSpin(t *testing.T) {
	h := sampleHook()
	h.When, h.Event = "after", "backupJob"
	s := Service{wake: make(chan struct{}, 1)}
	s.hooks.book.Items = []hooks.Definition{h}
	now := time.Now()
	run := groupRun{ID: system.Token(), PlanID: system.Token(), Version: system.Token(), Event: "backupJob", Phase: "After", Status: "Skipped", Created: now, Finished: now, gate: &atomic.Uint32{}}
	j := job.Job{Action: run.Event, PlanID: run.PlanID, Attempt: 1}
	s.hooks.book.SelectHooks(storage.Repository{}, &j)
	run.Hooks = j.Hooks
	s.runs.items = []groupRun{run}
	s.runs.file = filepath.Join(t.TempDir(), "full", "runs")
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, work := s.advanceRuns(ctx, now, "", true, false)
	if work == nil {
		t.Fatal("nothing to do")
	}
	work()
	if ctx.Err() == nil {
		t.Fatal("tries again without a pause")
	}
	if s.runs.snapshot()[0].Hooks[0].Status != "Waiting" {
		t.Fatal("the program started without a note")
	}
}

// An update or a reboot stops the service in the middle of a backup. Nobody
// cancelled it, so it must not look like that.
func TestServiceStopIsNotACancellation(t *testing.T) {
	run := func(stop func(service, own context.CancelFunc), stage string) job.Job {
		tenant, err := openTenant(storage.Repository{Work: t.TempDir()})
		testkit.Must(t, err)
		j := job.Job{ID: system.Token(), Action: "scheduled", State: "Running", Stage: stage, Attempt: 1, RetryLimit: 3, DelaySeconds: 60, DBEngine: plan.MySQLEngine}
		testkit.Must(t, tenant.save(job.State{Jobs: []job.Job{j}}))
		parent, stopService := context.WithCancel(t.Context())
		defer stopService()
		ctx, cancel := context.WithCancel(parent)
		defer cancel()
		stop(stopService, cancel)
		tenant.finish(parent, ctx, j, nil, ctx.Err())
		reopened, err := openTenant(tenant.repo)
		testkit.Must(t, err)
		return reopened.view().Jobs[0]
	}
	for _, stage := range []string{"capture", "replicate"} {
		stopped := run(func(service, _ context.CancelFunc) { service() }, stage)
		if stopped.State != "Interrupted" || !stopped.Unconfirmed || stopped.Problem == "" || !lastFailed(job.State{Jobs: []job.Job{stopped}}) {
			t.Fatal("a stopped service looks like a cancelled backup", stopped.State, stopped.Problem)
		}
	}
	if cancelled := run(func(_, own context.CancelFunc) { own() }, "capture"); cancelled.State != "Cancelled" || cancelled.Unconfirmed {
		t.Fatal("cancellation lost", cancelled.State)
	}
}
