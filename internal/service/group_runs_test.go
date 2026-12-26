package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/groups"
	"thebackup/internal/hooks"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestWholeHookScope(t *testing.T) {
	h := sampleHook()
	h.Event, h.Fields, h.PlanID = "backupJob", []string{"definition", "timing"}, system.Token()
	if !h.Valid() || !h.Matches(storage.Repository{}, job.Job{Action: "backupJob", PlanID: h.PlanID}) {
		t.Fatal("valid event rejected")
	}
	for _, action := range []string{"backup", "scheduled", "clone", "cloneJob", "restore"} {
		if h.Matches(storage.Repository{}, job.Job{Action: action, PlanID: h.PlanID}) {
			t.Fatal("crossed event scope", action)
		}
	}
	for _, edit := range []func(*hooks.Definition){
		func(h *hooks.Definition) { h.Account, h.Binding = "alice", system.Token() },
		func(h *hooks.Definition) { h.PlanID = "default" },
		func(h *hooks.Definition) { h.Fields = []string{"point"} },
		func(h *hooks.Definition) { h.Event = "backup" },
	} {
		other := h
		edit(&other)
		if other.Valid() {
			t.Fatal("unsafe combination accepted")
		}
	}
	s := Service{}
	g := sampleGroup()
	g.Plan.ID, g.Version = h.PlanID, system.Token()
	g.Plan.Scope.Exclude = []string{"private/customer"}
	s.hooks.book.Items = []hooks.Definition{h, sampleHook()}
	tenants := map[string]*Tenant{"private": {repo: storage.Repository{Account: account.Account{Repo: "/private/location"}}}}
	r := s.newRun(g, groups.Preview{Members: []groups.Member{{Name: "private"}}}, tenants, true, time.Now())
	if !r.valid() || len(r.Hooks) != 1 || !r.Scheduled || len(r.Definition.Destinations) != 1 {
		t.Fatal("incorrect job definition")
	}
	data, err := json.Marshal(r)
	testkit.Must(t, err)
	if strings.Contains(string(data), "private") || strings.Contains(string(data), h.Script) {
		t.Fatal("sensitive details in run record")
	}
}

func TestGroupRunOutcomes(t *testing.T) {
	for _, tc := range []struct {
		c    groups.RunCounts
		want string
	}{
		{groups.RunCounts{}, "Skipped"},
		{groups.RunCounts{Unavailable: 1}, "Failed"},
		{groups.RunCounts{Matched: 2, Queued: 2, Completed: 2, Attempts: 3}, "Completed"},
		{groups.RunCounts{Matched: 1, Queued: 1, Review: 1}, "Review"},
		{groups.RunCounts{Matched: 2, Queued: 1, Completed: 1}, "Partial"},
		{groups.RunCounts{Matched: 2, Queued: 2, Failed: 1, Completed: 1}, "Partial"},
		{groups.RunCounts{Matched: 1, Queued: 1, Review: 1, Unavailable: 1}, "Partial"},
		{groups.RunCounts{Matched: 1, Queued: 1, Partial: 1}, "Partial"},
		{groups.RunCounts{Matched: 1, Queued: 1, Cancelled: 1}, "Cancelled"},
		{groups.RunCounts{Matched: 1, Queued: 1, Interrupted: 1}, "Interrupted"},
	} {
		if got := runCountsOutcome(tc.c); got != tc.want {
			t.Fatalf("%+v: %s", tc, got)
		}
	}
}

func TestGroupRunAdmission(t *testing.T) {
	now := time.Now()
	g, err := groups.ChangeGroup(nil, sampleGroup(), false)
	testkit.Must(t, err)
	tenant := &Tenant{repo: storage.Repository{Work: t.TempDir()}}
	s := Service{groups: groupStore{jobs: g}, tenants: map[string]*Tenant{"alice": tenant}}
	s.runs.file = filepath.Join(t.TempDir(), "history")
	r := s.newRun(g[0], groups.Preview{Members: []groups.Member{{Name: "alice"}}}, s.tenants, false, now)
	testkit.Must(t, s.runs.save(r))
	testkit.Must(t, tenant.queueGroup(g[0], groups.Member{}, "", now, r))
	job := tenant.state.Jobs[0]
	if run, err := tenant.claim(t.Context(), job.ID, now); err != nil || run != nil || !job.PinnedRun() {
		t.Fatal("account started before durable admission")
	}
	// Work without its run never starts, and never keeps the service from starting.
	other := r
	other.Version = system.Token()
	waiting := tenant.view()
	for name, rows := range map[string][]groupRun{"no run": nil, "changed job": {other}} {
		testkit.Must(t, tenant.save(waiting))
		testkit.Must(t, s.attachRuns(rows))
		if j := tenant.view().Jobs[0]; j.State != "Cancelled" || released(j) || j.PinnedRun() {
			t.Fatal("orphaned work still waits", name, j.State)
		}
		reopened, err := openTenant(tenant.repo)
		testkit.Must(t, err)
		if active(reopened.view()) {
			t.Fatal("not saved", name)
		}
	}
	testkit.Must(t, tenant.save(waiting))
	if err = s.attachRuns([]groupRun{r, r}); err != refuse.Invalid {
		t.Fatal("accepted duplicate run")
	}
	if err = s.attachRuns([]groupRun{r}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s.advanceRuns(t.Context(), now, "", true, true)
	}
	recovered := s.runs.snapshot()[0]
	if recovered.Phase != "Done" || recovered.Status != "Interrupted" || recovered.Counts.Cancelled != 1 || !recovered.valid() {
		t.Fatal("unfinished admission was replayed", recovered)
	}
	if j := tenant.state.Jobs[0]; j.Active() || j.PinnedRun() {
		t.Fatal("account receipt still active")
	}
}

func TestGroupRunGateAndRetention(t *testing.T) {
	now := time.Now()
	gs, err := groups.ChangeGroup(nil, sampleGroup(), false)
	testkit.Must(t, err)
	tenant := &Tenant{repo: storage.Repository{Work: t.TempDir()}}
	s := Service{tenants: map[string]*Tenant{"alice": tenant}}
	s.groups.jobs = gs
	file := filepath.Join(t.TempDir(), "history")
	s.runs.file = file
	r := s.newRun(gs[0], groups.Preview{Members: []groups.Member{{Name: "alice"}}}, s.tenants, false, now)
	testkit.Must(t, s.runs.save(r))
	testkit.Must(t, tenant.queueGroup(gs[0], groups.Member{}, "", now, r))
	r.Counts.Queued, r.Phase = 1, "Waiting"
	testkit.Must(t, s.runs.save(r))
	s.advanceRuns(t.Context(), now, "", true, true)
	j := tenant.state.Jobs[0]
	if released(j) || queueItems(s.tenants, now)[0].Job.Stage != "sharedStart" {
		t.Fatal("bypassed pause")
	}
	s.runs.file = filepath.Join(file, "not-a-directory")
	s.advanceRuns(t.Context(), now, "", true, false)
	if released(j) {
		t.Fatal("failed disk write opened gate")
	}
	s.runs.file = file
	s.advanceRuns(t.Context(), now, "", true, false)
	if !released(j) || !s.runs.snapshot()[0].valid() {
		t.Fatal("did not release")
	}
	j.State, j.Attempt, j.GroupBytes = "Completed", 2, 123
	j.Hooks = []job.HookReport{{When: "after", Status: "Running"}}
	tenant.state.Jobs[0] = j
	s.advanceRuns(t.Context(), now, "", true, false)
	if !j.PinnedRun() || s.runHistory()[0].Counts.Completed != 0 {
		t.Fatal("finished before account callback")
	}
	j.Hooks = nil
	tenant.state.Jobs[0] = j
	for range 100 {
		testkit.Must(t, enqueue(&tenant.state, job.Job{ID: system.Token(), State: "Completed"}, true))
	}
	if tenant.state.JobIndex(j.ID) < 0 {
		t.Fatal("lost unrecorded outcome")
	}
	s.advanceRuns(t.Context(), now, "", true, false)
	row := s.runHistory()[0]
	if j.PinnedRun() || row.Status != "Completed" || row.Counts.Attempts != 2 || row.Bytes != 123 || !row.valid() {
		t.Fatal(row)
	}
	testkit.Must(t, enqueue(&tenant.state, job.Job{ID: system.Token(), State: "Completed"}, true))
	if tenant.state.JobIndex(j.ID) >= 0 {
		t.Fatal("finished receipt still pinned")
	}
}

func TestGroupRunInterruptedBeforeHook(t *testing.T) {
	now := time.Now()
	g := sampleGroup()
	g.Plan.ID, g.Version = system.Token(), system.Token()
	s := Service{}
	s.runs.file = filepath.Join(t.TempDir(), "history")
	r := s.newRun(g, groups.Preview{}, nil, true, now)
	r.Phase, r.Status, r.Started = "Before", "Running", now
	r.Hooks = []job.HookReport{{When: "before", Attempt: 1, Status: "Running", Version: system.Token()}}
	testkit.Must(t, s.attachRuns([]groupRun{r}))
	interrupted := s.runs.snapshot()[0]
	if !interrupted.Blocked || interrupted.Hooks[0].Status != "Interrupted" || !interrupted.valid() {
		t.Fatal(interrupted)
	}
	r.Phase = "Accounts"
	if r.valid() {
		t.Fatal("released despite unresolved program")
	}
}

// The service stops while the first of two notifications runs. The second one
// did not start, so it still goes out after the restart.
func TestWaitingAfterHookSurvivesStop(t *testing.T) {
	now := time.Now()
	s := Service{wake: make(chan struct{}, 1)}
	s.runs.file = filepath.Join(t.TempDir(), "history")
	r := groupRun{ID: system.Token(), PlanID: system.Token(), Version: system.Token(), Event: "backupJob", Phase: "After", Status: "Skipped", Created: now, Finished: now, gate: &atomic.Uint32{}}
	r.Definition.Name = "Nightly"
	r.Hooks = []job.HookReport{{Name: "First", When: "after", Attempt: 1, Status: "Waiting", Version: system.Token()}, {Name: "Second", When: "after", Attempt: 1, Status: "Waiting", Version: system.Token()}}
	s.runs.items = []groupRun{r}
	ctx, stop := context.WithCancel(t.Context())
	run := func(hooks.Definition, job.Job) string { stop(); return "Cancelled" }
	first := sampleHook()
	r.Hooks[0].Version = system.ReviewDigest(first)
	j := job.Job{Attempt: 1, State: r.Status, Hooks: r.Hooks}
	load := func() (hooks.Book, error) { return hooks.Book{Items: []hooks.Definition{first}}, nil }
	record := func(j job.Job) error { r.Hooks = j.Hooks; return s.runs.save(r) }
	if hooks.ExecuteHooks(ctx, &j, "after", load, record, run) == nil {
		t.Fatal("a stopped notification counts as sent")
	}
	data, err := os.ReadFile(s.runs.file)
	testkit.Must(t, err)
	var saved []groupRun
	testkit.Must(t, json.Unmarshal(data, &saved))
	restarted := Service{wake: make(chan struct{}, 1)}
	restarted.runs.file = s.runs.file
	testkit.Must(t, restarted.attachRuns(saved))
	if got := restarted.runs.snapshot()[0].Hooks; got[0].Status != "Cancelled" || got[1].Status != "Waiting" {
		t.Fatal("wrong notifications after the restart", got)
	}
	if id, next := restarted.advanceRuns(t.Context(), now, "", true, false); id != r.ID || next == nil {
		t.Fatal("nobody sends the second notification")
	}
}
