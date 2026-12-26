package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/groups"
	"thebackup/internal/job"
	"thebackup/internal/mfa"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// queueLab is a service with many accounts. Their storage engine is a small
// script, so only the queue itself is under test.
func queueLab(t *testing.T, accounts int, script string) *Service {
	t.Helper()
	dir := t.TempDir()
	engine := filepath.Join(dir, "engine")
	testkit.Must(t, os.WriteFile(engine, []byte("#!/bin/sh\n"+script), 0700))
	s := &Service{limits: plan.QueueLimits{Workers: 8, BackupWorkers: 4}, factors: newMFAStore(mfa.Policy{}), tenants: map[string]*Tenant{}, wake: make(chan struct{}, 1), reads: make(chan struct{}, 3)}
	s.activity.policy = job.ActivityPolicy{QueueHours: 48}
	for i := range accounts {
		name := fmt.Sprintf("user%d", i)
		work := filepath.Join(dir, name)
		testkit.Must(t, os.Mkdir(work, 0700))
		s.tenants[name] = s.reopen(t, storage.Repository{Account: account.Account{Directory: "/srv/" + name, Identity: account.Identity{Name: name}, ID: system.Token(), Repo: work + "/repo"}, Work: work, Restic: engine})
	}
	return s
}

func (s *Service) reopen(t *testing.T, r storage.Repository) *Tenant {
	t.Helper()
	tenant, err := s.managedTenant(r)
	testkit.Must(t, err)
	return tenant
}

func (s *Service) runQueue(ctx context.Context) (wait func()) {
	done := make(chan struct{})
	go func() { s.work(ctx); close(done) }()
	return func() { <-done }
}

func settled(s *Service) bool {
	for _, t := range s.registry() {
		if active(t.view()) {
			return false
		}
	}
	return true
}

// Several administrators work on the queue of many accounts at once. Every job
// ends, none is lost or runs twice, and no limit is exceeded.
func TestQueueUnderLoad(t *testing.T) {
	s := queueLab(t, 60, "exit 0\n")
	ctx, stop := context.WithCancel(t.Context())
	wait := s.runQueue(ctx)
	watch, watched := make(chan struct{}), make(chan struct{})
	var tooMany atomic.Int32
	go func() {
		defer close(watched)
		for {
			running := 0
			for _, tenant := range s.registry() {
				own := 0
				for _, j := range tenant.view().Jobs {
					if j.State == "Running" {
						own++
					}
				}
				if own > 1 {
					tooMany.Store(100)
				}
				running += own
			}
			// The view of one account can be older than that of the next.
			if running > 2*s.limits.Workers {
				tooMany.Store(int32(running))
			}
			select {
			case <-watch:
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
	var mu sync.Mutex
	queued := map[string]string{}
	var callers sync.WaitGroup
	for n := range 6 {
		callers.Go(func() {
			rng := rand.New(rand.NewPCG(uint64(n), 7))
			for range 60 {
				name := fmt.Sprintf("user%d", rng.IntN(60))
				tenant := s.registry()[name]
				switch rng.IntN(6) {
				case 0, 1, 2:
					action := []string{"check", "index"}[rng.IntN(2)]
					err := tenant.request(Request{Action: action, Enqueue: true}, 0, "Administrator", time.Now())
					if err != nil && err != refuse.Busy {
						t.Error(err)
					}
					if err == nil {
						for _, j := range tenant.view().Jobs {
							mu.Lock()
							queued[j.ID] = name
							mu.Unlock()
						}
					}
					s.signal()
				case 3:
					if jobs := tenant.view().Jobs; len(jobs) > 0 {
						action := []string{"cancel", "pauseJob", "resumeJob", "priority"}[rng.IntN(4)]
						_ = tenant.request(Request{Action: action, ID: jobs[rng.IntN(len(jobs))].ID, Priority: plan.High}, 0, "Administrator", time.Now())
						s.signal()
					}
				case 4:
					_, err := s.showQueue(t.Context(), nil, noInput{})
					if err != nil {
						t.Error(err)
					}
				case 5:
					s.accountStatus(tenant, 0, "Administrator", Result{})
					if _, err := s.recentJobs(t.Context(), new(call), jobSearch{}); err != nil {
						t.Error(err)
					}
				}
			}
		})
	}
	callers.Wait()
	for _, tenant := range s.registry() {
		for _, j := range tenant.view().Jobs {
			if j.Paused {
				_ = tenant.request(Request{Action: "resumeJob", ID: j.ID}, 0, "Administrator", time.Now())
			}
		}
	}
	s.signal()
	for deadline := time.Now().Add(time.Minute); !settled(s); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("jobs are stuck")
		}
	}
	close(watch)
	<-watched
	stop()
	wait()
	if n := tooMany.Load(); n > 0 {
		t.Fatal("too many jobs at once", n)
	}
	if len(queued) < 60 {
		t.Fatal("too few jobs for this test", len(queued))
	}
	for id, name := range queued {
		tenant := s.reopen(t, s.registry()[name].repo)
		i := tenant.view().JobIndex(id)
		if i < 0 {
			t.Fatal("lost job")
		}
		if j := tenant.view().Jobs[i]; j.State != "Cancelled" && j.State != "Completed" && j.State != "Failed" || j.Attempt > 1 || j.State == "Completed" && j.Attempt != 1 {
			t.Fatal("wrong end", j.State, j.Attempt)
		}
	}
}

// The service stops and starts while jobs run and wait, as in an update.
func TestQueueAcrossRestarts(t *testing.T) {
	s := queueLab(t, 40, "sleep 0.02\n")
	var ids []string
	for _, tenant := range s.registry() {
		for _, action := range []string{"check", "compact"} {
			testkit.Must(t, tenant.request(Request{Action: action, Enqueue: true}, 0, "Administrator", time.Now()))
			ids = append(ids, tenant.view().Jobs[0].ID)
		}
	}
	count := func(state string) (n int) {
		for _, tenant := range s.registry() {
			for _, j := range tenant.view().Jobs {
				if j.State == state {
					n++
				}
			}
		}
		return n
	}
	for !settled(s) {
		done := count("Completed")
		ctx, stop := context.WithCancel(t.Context())
		wait := s.runQueue(ctx)
		// Stop as soon as one more job is done, however long that takes on this
		// computer. The other workers are in the middle of theirs.
		for deadline := time.Now().Add(time.Minute); count("Completed") == done && !settled(s); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("jobs are stuck")
			}
		}
		stop()
		wait()
		tenants := map[string]*Tenant{}
		for name, tenant := range s.registry() {
			before := tenant.view().Jobs
			tenants[name] = s.reopen(t, tenant.repo)
			after := tenants[name].view().Jobs
			for i := range before {
				if before[i].State != after[i].State || after[i].State == "Running" {
					t.Fatal("saved state differs", before[i].State, after[i].State)
				}
			}
		}
		s.tenants = tenants
	}
	for _, tenant := range s.registry() {
		for _, j := range tenant.view().Jobs {
			if !slices.Contains(ids, j.ID) || j.Attempt != 1 {
				t.Fatal("job ran twice or without a request", j.Action, j.Attempt)
			}
		}
	}
	completed, interrupted, failed := count("Completed"), count("Interrupted"), count("Failed")
	if completed+interrupted+failed != len(ids) || completed == 0 || interrupted == 0 {
		t.Fatal("wrong ends", completed, interrupted, failed)
	}
}

// One look at everything, as after each job and once a minute.
func TestQueueScale(t *testing.T) {
	if os.Getenv("TEST_PERFORMANCE") != "1" {
		t.Skip("set TEST_PERFORMANCE=1")
	}
	now := time.Now()
	s := &Service{tenants: map[string]*Tenant{}}
	for i := range 1000 {
		tenant := &Tenant{}
		tenant.state.Schedule, tenant.state.Calendar.Zone = "02:00", "Europe/Athens"
		tenant.state.LastScheduled = tenant.state.Calendar.Slot(now, "02:00")
		tenant.state.Monitor.GapMinutes, tenant.state.MonitorSince = 3000, now
		for range 100 {
			tenant.state.Jobs = append(tenant.state.Jobs, job.Job{ID: system.Token(), Action: "scheduled", State: "Completed", Finished: now})
		}
		tenant.state.Points = make([]storage.Point, 60)
		s.tenants[fmt.Sprintf("user%d", i)] = tenant
	}
	const rounds = 20
	for name, look := range map[string]func(){
		"schedules": func() {
			for _, tenant := range s.tenants {
				if tenant.due(now) {
					t.Fatal("nothing is due")
				}
			}
		},
		"waiting jobs": func() {
			if len(queueItems(s.tenants, now)) != 0 {
				t.Fatal("nothing waits")
			}
		},
		"monitors": func() { s.monitorView(now) },
	} {
		start := time.Now()
		for range rounds {
			look()
		}
		t.Logf("%s of 1,000 accounts with 100 jobs each: %s", name, time.Since(start)/rounds)
	}
}

// One account hangs, for example on a dead storage place. The others go on,
// and cancelling the job frees the account at once.
func TestHangingAccount(t *testing.T) {
	s := queueLab(t, 2, "exit 0\n")
	slow, other := s.tenants["user0"], s.tenants["user1"]
	engine := filepath.Join(t.TempDir(), "engine")
	testkit.Must(t, os.WriteFile(engine, []byte("#!/bin/sh\nexec sleep 60\n"), 0700))
	slow.repo.Restic = engine
	s.limits = plan.QueueLimits{Workers: 2, BackupWorkers: 1}
	ctx, stop := context.WithCancel(t.Context())
	wait := s.runQueue(ctx)
	defer func() { stop(); wait() }()
	ask := func(tenant *Tenant, q Request) error {
		defer s.signal()
		return tenant.request(q, 0, "Administrator", time.Now())
	}
	until := func(what string, done func() bool) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(2 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal(what)
			}
		}
	}
	testkit.Must(t, ask(slow, Request{Action: "check"}))
	until("not started", func() bool { return slow.view().Jobs[0].State == "Running" })
	for range 5 {
		testkit.Must(t, ask(other, Request{Action: "check"}))
		until("the other account waits", func() bool { return other.view().Jobs[0].State == "Completed" })
	}
	testkit.Must(t, ask(slow, Request{Action: "compact", Enqueue: true}))
	hanging := slow.view().Jobs[1].ID
	testkit.Must(t, ask(slow, Request{Action: "cancel", ID: hanging}))
	until("the next job does not start", func() bool {
		jobs := slow.view().Jobs
		return jobs[1].State == "Cancelled" && jobs[0].State == "Running"
	})
	if !slow.view().Jobs[1].Finished.After(slow.view().Jobs[1].Started) || slow.view().Jobs[1].Unconfirmed {
		t.Fatal("wrong record of the cancelled job")
	}
}

// Nobody may stop a change to the live account halfway.
func TestNoCancelWhileApplying(t *testing.T) {
	for _, stage := range []string{"applyRouting", "applyClone", "applyDatabase", "applyDBUser", "applyAccount", "applyDNS", "applyCron", "applySSL", "applyFTP", "applyMailbox", "applyForwarders"} {
		stopped := false
		tenant := &Tenant{repo: storage.Repository{Work: t.TempDir()}, cancel: func() { stopped = true }}
		tenant.state.Jobs = []job.Job{{ID: system.Token(), Action: "restoreCron", State: "Running", Stage: stage}}
		if err := tenant.request(Request{Action: "cancel", ID: tenant.state.Jobs[0].ID}, 0, "Administrator", time.Now()); err != refuse.Busy || stopped {
			t.Fatal(stage, err)
		}
		if stage != "applyAccount" && stopProblems[stage] == "" {
			t.Error("a stopped service says nothing about", stage)
		}
	}
}

// A shared job for many accounts ends by itself, while pages read its progress
// and one of the accounts leaves. No account counts twice.
func TestSharedJobUnderLoad(t *testing.T) {
	s := queueLab(t, 60, "exit 0\n")
	s.groups.wake = make(chan struct{}, 1)
	s.runs.file = filepath.Join(t.TempDir(), "runs")
	g := sampleGroup()
	g.Plan.ID, g.Version = system.Token(), system.Token()
	s.groups.jobs = []groups.GroupJob{g}
	var preview groups.Preview
	for name, tenant := range s.tenants {
		tenant.repo.Directory = ""
		preview.Members = append(preview.Members, groups.Member{Name: name})
	}
	ctx, stop := context.WithCancel(t.Context())
	wait := s.runQueue(ctx)
	defer func() { stop(); wait() }()
	now := time.Now()
	run := s.newRun(g, preview, s.tenants, false, now)
	testkit.Must(t, s.runs.save(run))
	for i, m := range preview.Members {
		testkit.Must(t, s.tenants[m.Name].queueGroup(g, m, "", now, run))
		if i%10 == 0 {
			s.signal()
		}
	}
	for _, tenant := range s.tenants {
		if j := tenant.view().Jobs[0]; j.State != "Queued" {
			t.Fatal("started before everybody was in the queue")
		}
	}
	left := s.tenants["user7"]
	testkit.Must(t, left.request(Request{Action: "cancel", ID: left.view().Jobs[0].ID}, 0, "Administrator", now))
	run.Phase, run.Counts.Queued = "Waiting", len(preview.Members)
	testkit.Must(t, s.runs.save(run))
	s.signal()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(time.Millisecond) {
		r := s.runHistory()[0]
		if finished(r.Counts) > r.Counts.Queued {
			t.Fatal("counted twice", r.Counts)
		}
		if r.Phase == "Done" {
			// There is no cPanel here, so every backup fails before it starts.
			if r.Status != "Failed" || r.Counts.Failed != 59 || r.Counts.Cancelled != 1 || r.Counts.Attempts != 59 {
				t.Fatal("wrong result", r.Status, r.Counts)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the shared job never ends", r.Phase, r.Counts)
		}
	}
	saved := Service{tenants: map[string]*Tenant{}}
	for name, tenant := range s.tenants {
		saved.tenants[name] = s.reopen(t, tenant.repo)
	}
	data, err := os.ReadFile(s.runs.file)
	testkit.Must(t, err)
	var rows []groupRun
	testkit.Must(t, json.Unmarshal(data, &rows))
	testkit.Must(t, saved.attachRuns(rows))
	if r := saved.runs.snapshot()[0]; r.Phase != "Done" || !settled(&saved) {
		t.Fatal("saved run differs", r.Phase)
	}
}

// A backup is saved before the second copy and the cleanup. Whoever stops the
// job there still has to see it in the list, and nothing that is gone.
func TestStoppedAfterPublication(t *testing.T) {
	for stage, want := range map[string]int{"replicate": 3, "retention": 2} {
		s := queueLab(t, 1, `case $1 in
snapshots) cat ../points;;
cat) : >../reached; exec sleep 60;;
forget) mv ../left ../points; : >../reached; exec sleep 60;;
esac
`)
		tenant := s.tenants["user0"]
		if stage == "replicate" {
			tenant.repo.Copies = []account.Replica{{Label: "second", KeyID: system.Token()}}
		}
		dir, id, now := filepath.Dir(tenant.repo.Work), system.Token(), time.Now()
		var points []any
		for i, run := range []string{id, system.Token(), system.Token()} {
			points = append(points, map[string]any{"id": system.Token(), "tree": system.Token(), "hostname": tenant.repo.ID, "time": now.Add(-time.Duration(i+1) * time.Hour), "tags": []string{"ready", "directory", "tb-run:" + run}})
		}
		for file, list := range map[string][]any{"points": points, "left": points[:2]} {
			data, err := json.Marshal(list)
			testkit.Must(t, err)
			testkit.Must(t, os.WriteFile(filepath.Join(dir, file), data, 0600))
		}
		// The second attempt finds the backup of the first one and goes on from there.
		testkit.Must(t, tenant.save(job.State{Retention: plan.Retention{Last: 2}, Jobs: []job.Job{{ID: id, Action: "backup", State: "Retrying", Stage: "replicate", Attempt: 1, RetryLimit: 1, DelaySeconds: 5, Created: now}}}))
		ctx, end := context.WithCancel(t.Context())
		wait := s.runQueue(ctx)
		until := func(what string, done func() bool) {
			t.Helper()
			for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(2 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal(stage, what, tenant.view().Jobs[0])
				}
			}
		}
		until("not reached", func() bool { _, err := os.Stat(filepath.Join(dir, "reached")); return err == nil })
		testkit.Must(t, tenant.request(Request{Action: "cancel", ID: id}, 0, "Administrator", time.Now()))
		until("still running", func() bool { return !active(tenant.view()) })
		end()
		wait()
		if state := tenant.view(); state.Jobs[0].State != "Cancelled" || state.Jobs[0].Stage != stage || len(state.Points) != want || state.Points[0].RunID != id {
			t.Errorf("%s: %s with %d backups in the list", stage, state.Jobs[0].State, len(state.Points))
		}
	}
}
