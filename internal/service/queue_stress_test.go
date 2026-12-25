package service

import (
	"context"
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
					_, err := s.queueAction(Request{Action: "queue"}, 0)
					if err != nil {
						t.Error(err)
					}
				case 5:
					s.accountStatus(tenant, 0, "Administrator", Result{})
					if _, err := s.recentJobs(Request{}, 0, time.Now()); err != nil {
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
	for starts := 0; !settled(s); starts++ {
		if starts > 200 {
			t.Fatal("jobs are stuck")
		}
		ctx, stop := context.WithCancel(t.Context())
		wait := s.runQueue(ctx)
		time.Sleep(100 * time.Millisecond)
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
	ends := map[string]int{}
	for _, tenant := range s.registry() {
		for _, j := range tenant.view().Jobs {
			if !slices.Contains(ids, j.ID) || j.Attempt != 1 {
				t.Fatal("job ran twice or without a request", j.Action, j.Attempt)
			}
			ends[j.State]++
		}
	}
	if ends["Completed"]+ends["Interrupted"]+ends["Failed"] != len(ids) || ends["Completed"] == 0 || ends["Interrupted"] == 0 {
		t.Fatal("wrong ends", ends)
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
		tenant.state.Schedule, tenant.state.LastScheduled = "02:00", "9999"
		tenant.state.Calendar.Zone = "Europe/Athens"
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
