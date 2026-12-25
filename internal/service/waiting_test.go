package service

import (
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"thebackup/internal/groups"
	"thebackup/internal/job"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// Starting a shared job or cleaning up old records writes a file for each
// account. Pages of customers must not wait for all of them.
func TestPagesDoNotWaitForLongChanges(t *testing.T) {
	s := &Service{tenants: map[string]*Tenant{}}
	s.groups.jobs = []groups.GroupJob{sampleGroup()}
	s.activity.policy.QueueHours = 48
	tenant := &Tenant{groups: &s.groups, resellers: &s.resellers}
	s.groups.mu.Lock()
	defer s.groups.mu.Unlock()
	s.activity.mu.Lock()
	defer s.activity.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		s.accountStatus(tenant, 0, "Administrator", Result{})
		s.monitorView(time.Now())
		s.groupAction(t.Context(), Request{Action: "groupJobs"}, 0)
		_, err := s.recentJobs(Request{}, 0, time.Now())
		done <- err
	}()
	select {
	case err := <-done:
		testkit.Must(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("a page waits")
	}
}

func TestLargeRunStopsInSteps(t *testing.T) {
	s := &Service{tenants: map[string]*Tenant{}, wake: make(chan struct{}, 1)}
	s.groups.wake = make(chan struct{}, 1)
	s.runs.file = filepath.Join(t.TempDir(), "runs")
	now := time.Now()
	r := groupRun{ID: system.Token(), PlanID: system.Token(), Version: system.Token(), Event: "backupJob", Definition: groups.RunDefinition{Name: "Nightly"}, Created: now, Phase: "Blocked", Status: "Cancelled", Blocked: true, gate: &atomic.Uint32{}}
	r.Counts.Matched, r.Counts.Queued = 120, 120
	s.runs.items = []groupRun{r}
	for i := range 120 {
		tenant := &Tenant{repo: storage.Repository{Work: t.TempDir()}}
		tenant.state.Jobs = []job.Job{{ID: system.Token(), Action: "backup", State: "Queued", GroupRun: r.ID, GroupGate: r.gate}}
		s.tenants[fmt.Sprintf("user%d", i)] = tenant
	}
	waiting := func() (n int) {
		for _, tenant := range s.tenants {
			if active(tenant.view()) {
				n++
			}
		}
		return n
	}
	for _, left := range []int{70, 20, 0} {
		s.advanceRuns(t.Context(), now, "", true, false)
		if n := waiting(); n != left {
			t.Fatal("wrong number still waiting", n)
		}
		select {
		case <-s.wake:
		default:
			t.Fatal("nobody continues")
		}
	}
	s.advanceRuns(t.Context(), now, "", true, false)
	if got := s.runs.snapshot()[0]; got.Phase != "Done" || got.Counts.Cancelled != 120 {
		t.Fatal("run did not end", got.Phase, got.Counts)
	}
}
