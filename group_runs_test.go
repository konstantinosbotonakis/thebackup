package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWholeHookScope(t *testing.T) {
	h := sampleHook()
	h.Event, h.Fields, h.PlanID = "backupJob", []string{"definition", "timing"}, token()
	if !h.valid() || !h.matches(Repository{}, Job{Action: "backupJob", PlanID: h.PlanID}) {
		t.Fatal("valid event rejected")
	}
	for _, action := range []string{"backup", "scheduled", "clone", "cloneJob", "restore"} {
		if h.matches(Repository{}, Job{Action: action, PlanID: h.PlanID}) {
			t.Fatal("crossed event scope", action)
		}
	}
	for _, edit := range []func(*hookDefinition){
		func(h *hookDefinition) { h.Account, h.Binding = "alice", token() },
		func(h *hookDefinition) { h.PlanID = "default" },
		func(h *hookDefinition) { h.Fields = []string{"point"} },
		func(h *hookDefinition) { h.Event = "backup" },
	} {
		other := h
		edit(&other)
		if other.valid() {
			t.Fatal("unsafe combination accepted")
		}
	}
	s := Service{}
	g := sampleGroup()
	g.Plan.ID, g.Version = h.PlanID, token()
	g.Plan.Scope.Exclude = []string{"private/customer"}
	s.hooks.book.Items = []hookDefinition{h, sampleHook()}
	tenants := map[string]*Tenant{"private": {repo: Repository{Account: Account{Repo: "/private/location"}}}}
	r := s.newRun(g, groupPreview{Members: []groupMember{{Name: "private"}}}, tenants, true, time.Now())
	if !r.valid() || len(r.Hooks) != 1 || !r.Scheduled || len(r.Definition.Destinations) != 1 {
		t.Fatal("incorrect job definition")
	}
	data, err := json.Marshal(r)
	must(t, err)
	if strings.Contains(string(data), "private") || strings.Contains(string(data), h.Script) {
		t.Fatal("sensitive details in run record")
	}
}

func TestGroupRunOutcomes(t *testing.T) {
	for _, tc := range []struct {
		c    runCounts
		want string
	}{
		{runCounts{}, "Skipped"},
		{runCounts{Unavailable: 1}, "Failed"},
		{runCounts{Matched: 2, Queued: 2, Completed: 2, Attempts: 3}, "Completed"},
		{runCounts{Matched: 1, Queued: 1, Review: 1}, "Review"},
		{runCounts{Matched: 2, Queued: 1, Completed: 1}, "Partial"},
		{runCounts{Matched: 2, Queued: 2, Failed: 1, Completed: 1}, "Partial"},
		{runCounts{Matched: 1, Queued: 1, Review: 1, Unavailable: 1}, "Partial"},
		{runCounts{Matched: 1, Queued: 1, Partial: 1}, "Partial"},
		{runCounts{Matched: 1, Queued: 1, Cancelled: 1}, "Cancelled"},
		{runCounts{Matched: 1, Queued: 1, Interrupted: 1}, "Interrupted"},
	} {
		if got := tc.c.outcome(); got != tc.want {
			t.Fatalf("%+v: %s", tc, got)
		}
	}
}

func TestGroupRunAdmission(t *testing.T) {
	now := time.Now()
	g, err := changeGroup(nil, sampleGroup(), false)
	must(t, err)
	tenant := &Tenant{repo: Repository{Work: t.TempDir()}}
	s := Service{groups: groupStore{jobs: g}, tenants: map[string]*Tenant{"alice": tenant}}
	s.runs.file = filepath.Join(t.TempDir(), "history")
	r := s.newRun(g[0], groupPreview{Members: []groupMember{{Name: "alice"}}}, s.tenants, false, now)
	must(t, s.runs.save(r))
	must(t, tenant.queueGroup(g[0], groupMember{}, "", now, r))
	job := tenant.state.Jobs[0]
	if run, err := tenant.claim(t.Context(), job.ID, now); err != nil || run != nil || !job.pinnedRun() {
		t.Fatal("account started before durable admission")
	}
	if err = s.attachRuns(nil); err != invalid {
		t.Fatal("accepted orphaned pending work")
	}
	other := r
	other.Version = token()
	if err = s.attachRuns([]groupRun{other}); err != invalid {
		t.Fatal("accepted changed job version")
	}
	if err = s.attachRuns([]groupRun{r, r}); err != invalid {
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
	if j := tenant.state.Jobs[0]; j.active() || j.pinnedRun() {
		t.Fatal("account receipt still active")
	}
}

func TestGroupRunGateAndRetention(t *testing.T) {
	now := time.Now()
	gs, err := changeGroup(nil, sampleGroup(), false)
	must(t, err)
	tenant := &Tenant{repo: Repository{Work: t.TempDir()}}
	s := Service{tenants: map[string]*Tenant{"alice": tenant}}
	s.groups.jobs = gs
	file := filepath.Join(t.TempDir(), "history")
	s.runs.file = file
	r := s.newRun(gs[0], groupPreview{Members: []groupMember{{Name: "alice"}}}, s.tenants, false, now)
	must(t, s.runs.save(r))
	must(t, tenant.queueGroup(gs[0], groupMember{}, "", now, r))
	r.Counts.Queued, r.Phase = 1, "Waiting"
	must(t, s.runs.save(r))
	s.advanceRuns(t.Context(), now, "", true, true)
	j := tenant.state.Jobs[0]
	if j.released() || queueItems(s.tenants, now)[0].Job.Stage != "sharedStart" {
		t.Fatal("bypassed pause")
	}
	s.runs.file = filepath.Join(file, "not-a-directory")
	s.advanceRuns(t.Context(), now, "", true, false)
	if j.released() {
		t.Fatal("failed disk write opened gate")
	}
	s.runs.file = file
	s.advanceRuns(t.Context(), now, "", true, false)
	if !j.released() || !s.runs.snapshot()[0].valid() {
		t.Fatal("did not release")
	}
	j.State, j.Attempt, j.GroupBytes = "Completed", 2, 123
	j.Hooks = []hookReport{{When: "after", Status: "Running"}}
	tenant.state.Jobs[0] = j
	s.advanceRuns(t.Context(), now, "", true, false)
	if !j.pinnedRun() || s.runHistory()[0].Counts.Completed != 0 {
		t.Fatal("finished before account callback")
	}
	j.Hooks = nil
	tenant.state.Jobs[0] = j
	for range 100 {
		must(t, tenant.state.enqueue(Job{ID: token(), State: "Completed"}, true))
	}
	if tenant.state.jobIndex(j.ID) < 0 {
		t.Fatal("lost unrecorded outcome")
	}
	s.advanceRuns(t.Context(), now, "", true, false)
	row := s.runHistory()[0]
	if j.pinnedRun() || row.Status != "Completed" || row.Counts.Attempts != 2 || row.Bytes != 123 || !row.valid() {
		t.Fatal(row)
	}
	must(t, tenant.state.enqueue(Job{ID: token(), State: "Completed"}, true))
	if tenant.state.jobIndex(j.ID) >= 0 {
		t.Fatal("finished receipt still pinned")
	}
}

func TestGroupRunInterruptedBeforeHook(t *testing.T) {
	now := time.Now()
	g := sampleGroup()
	g.Plan.ID, g.Version = token(), token()
	s := Service{}
	s.runs.file = filepath.Join(t.TempDir(), "history")
	r := s.newRun(g, groupPreview{}, nil, true, now)
	r.Phase, r.Status, r.Started = "Before", "Running", now
	r.Hooks = []hookReport{{When: "before", Attempt: 1, Status: "Running", Version: token()}}
	must(t, s.attachRuns([]groupRun{r}))
	interrupted := s.runs.snapshot()[0]
	if !interrupted.Blocked || interrupted.Hooks[0].Status != "Interrupted" || !interrupted.valid() {
		t.Fatal(interrupted)
	}
	r.Phase = "Accounts"
	if r.valid() {
		t.Fatal("released despite unresolved program")
	}
}
