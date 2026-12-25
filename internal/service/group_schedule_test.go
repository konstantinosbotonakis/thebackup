package service

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"thebackup/internal/groups"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func linkPair(t *testing.T) []groups.GroupJob {
	t.Helper()
	jobs, err := groups.ChangeGroup(nil, sampleGroup(), false)
	testkit.Must(t, err)
	child := sampleGroup()
	child.Plan.Name = "Follow up"
	child.Plan.Times = nil
	child.After = &groups.AfterJob{PlanID: jobs[0].Plan.ID, Minutes: 60}
	jobs, err = groups.ChangeGroup(jobs, child, false)
	testkit.Must(t, err)
	return jobs
}

func TestLinkedJobGraph(t *testing.T) {
	jobs := linkPair(t)
	data, err := json.Marshal(jobs)
	testkit.Must(t, err)
	book, err := groups.ParseGroupBook(data)
	testkit.Must(t, err)
	if *book.Jobs[1].After != *jobs[1].After {
		t.Fatal("lost schedule")
	}
	parent, child := jobs[0], jobs[1]
	if _, err = groups.ChangeGroup(jobs, parent, true); err != plan.ScheduleInUse {
		t.Fatal("allowed deletion")
	}
	for _, bad := range []groups.AfterJob{{PlanID: parent.Plan.ID, Minutes: 0}, {PlanID: child.Plan.ID, Minutes: 0}, {PlanID: system.Token(), Minutes: 0}, {PlanID: "", Minutes: 0}} {
		parent.After = &bad
		if _, err = groups.ChangeGroup(jobs, parent, false); err != groups.ScheduleInvalid {
			t.Fatal("accepted invalid link", bad)
		}
		raw, e := json.Marshal([]groups.GroupJob{parent, child})
		testkit.Must(t, e)
		if _, e = groups.ParseGroupBook(raw); e == nil {
			t.Fatal("imported invalid link", bad)
		}
	}
	for _, n := range []int{-1, plan.MaxMonitorMinutes + 1} {
		child.After = &groups.AfterJob{PlanID: parent.Plan.ID, Minutes: n}
		if _, err = groups.ChangeGroup(jobs, child, false); err != groups.ScheduleInvalid {
			t.Fatal("invalid delay")
		}
	}
	if _, err = groups.ChangeGroup(jobs, child, true); err != nil {
		t.Fatal(err)
	}
}

func TestLinkedJobOutcomes(t *testing.T) {
	// Away from the start of a minute, when the schedules are looked at anyway.
	now := time.Now().Truncate(time.Minute).Add(30 * time.Second)
	jobs := linkPair(t)
	s := Service{}
	preview := groups.Preview{Members: []groups.Member{{Name: "alice"}}}
	manual := s.newRun(jobs[0], preview, nil, false, now)
	manual.linkJobs(jobs)
	if len(manual.Next) != 0 {
		t.Fatal("manual run triggered linked job")
	}
	r := s.newRun(jobs[0], preview, nil, true, now)
	r.linkJobs(jobs)
	r.Started, r.Finished, r.Phase, r.Status = now, now, "Done", "Completed"
	r.Counts.Queued, r.Counts.Completed = 1, 1
	for _, change := range []func(*groupRun){
		func(g *groupRun) { g.Status = "Partial" },
		func(g *groupRun) { g.Blocked = true },
		func(g *groupRun) { g.Status = "Review" },
		func(g *groupRun) { g.Counts.Unavailable = 1 },
		func(g *groupRun) { g.Counts.Matched = 2 },
		func(g *groupRun) { g.Hooks = []job.HookReport{{Status: "Interrupted", When: "after"}} },
	} {
		other := r
		change(&other)
		other.finishLinks(now)
		if other.Next[0].Status != "Skipped" || other.hasSchedule() {
			t.Fatal("scheduled after incomplete run")
		}
	}
	clone := r
	clone.Event, clone.Status, clone.Counts.Completed, clone.Counts.Review = "cloneJob", "Review", 0, 1
	clone.finishLinks(now)
	if !clone.valid() || !clone.hasSchedule() {
		t.Fatal("verified clone handoff not accepted")
	}
	r.finishLinks(now)
	if !r.valid() || r.Next[0].Due.Sub(now) != time.Hour || !r.hasSchedule() {
		t.Fatal("wrong due time")
	}
	s.runs.items = []groupRun{r}
	s.runs.file = filepath.Join(t.TempDir(), "history")
	s.groups.jobs = jobs
	if next := s.followJobs(t.Context(), now.Add(time.Hour-time.Second)); !next.Equal(r.Next[0].Due) {
		t.Fatal(next)
	}
	jobs[0].Version = system.Token()
	s.followJobs(t.Context(), now.Add(time.Hour))
	changed := s.runs.snapshot()[0]
	if changed.Next[0].Status != "Changed" || !changed.valid() || r.Next[0].Status != "Scheduled" {
		t.Fatal("version change or immutable receipt")
	}
}

func TestLinkedJobAtomicReceipt(t *testing.T) {
	jobs := linkPair(t)
	now := time.Now()
	s := Service{}
	s.runs.file = filepath.Join(t.TempDir(), "history")
	parent := s.newRun(jobs[0], groups.Preview{}, nil, true, now)
	parent.linkJobs(jobs)
	parent.Phase, parent.Status, parent.Finished, parent.Started = "Done", "Completed", now, now
	parent.Counts = groups.RunCounts{Matched: 1, Queued: 1, Completed: 1}
	parent.finishLinks(now)
	s.runs.items = []groupRun{parent}
	child := s.newRun(jobs[1], groups.Preview{}, nil, true, now.Add(time.Hour))
	child.ParentRun = parent.ID
	file := s.runs.file
	s.runs.file = filepath.Join(file, "missing")
	if s.runs.save(child) == nil || !s.runs.snapshot()[0].hasSchedule() {
		t.Fatal("lost scheduled run on failed write")
	}
	s.runs.file = file
	testkit.Must(t, s.runs.save(child))
	rows := s.runs.snapshot()
	if len(rows) != 2 || rows[1].Next[0].RunID != child.ID || !rows[1].valid() || !rows[0].valid() {
		t.Fatal("missing admission receipt")
	}
	duplicate := child
	duplicate.ID = system.Token()
	if err := s.runs.save(duplicate); err != refuse.GroupChanged {
		t.Fatal("permitted replay")
	}
	// Reload the exact persisted write between admission and the first account.
	data, err := json.Marshal(rows)
	testkit.Must(t, err)
	var reopened []groupRun
	testkit.Must(t, json.Unmarshal(data, &reopened))
	testkit.Must(t, s.attachRuns(reopened))
	if s.runs.snapshot()[0].Phase != "Blocked" || s.runs.snapshot()[1].hasSchedule() {
		t.Fatal("ambiguous admission did not fail closed")
	}
}

func TestLinkedJobLongDelay(t *testing.T) {
	jobs := linkPair(t)
	now := time.Now()
	s := Service{}
	s.runs.file = filepath.Join(t.TempDir(), "history")
	r := s.newRun(jobs[0], groups.Preview{}, nil, true, now)
	r.linkJobs(jobs)
	r.Status, r.Phase, r.Started, r.Finished = "Completed", "Done", now, now
	r.Counts = groups.RunCounts{Matched: 1, Queued: 1, Completed: 1}
	r.finishLinks(now)
	s.runs.items = []groupRun{r}
	for range runHistory + 2 {
		newer := r
		newer.ID, newer.Next = system.Token(), nil
		s.runs.items = append([]groupRun{newer}, s.runs.items...)
	}
	testkit.Must(t, s.runs.save(r))
	rows := s.runs.snapshot()
	if len(rows) != runHistory+1 || !rows[runHistory].hasSchedule() {
		t.Fatal("evicted pending schedule")
	}
	testkit.Must(t, s.runs.stopLink(r.ID, r.Next[0], "Changed"))
	if len(s.runs.snapshot()) != runHistory {
		t.Fatal("retained stale schedule")
	}
}

func TestLinkedJobLostHookReceipt(t *testing.T) {
	jobs := linkPair(t)
	now := time.Now()
	s := Service{}
	s.runs.file = filepath.Join(t.TempDir(), "history")
	r := s.newRun(jobs[0], groups.Preview{}, nil, true, now)
	r.linkJobs(jobs)
	r.Status, r.Phase, r.Started, r.Finished = "Completed", "After", now, now
	r.Counts = groups.RunCounts{Matched: 1, Queued: 1, Completed: 1}
	r.Hooks = []job.HookReport{{Status: "Running", When: "after", Version: system.Token(), Attempt: 1}}
	s.runs.items = []groupRun{r}
	s.advanceRuns(t.Context(), now, r.ID, true, false)
	if s.runs.snapshot()[0].Hooks[0].Status != "Running" {
		t.Fatal("interrupted a live worker")
	}
	for range 2 {
		s.advanceRuns(t.Context(), now, "", true, false)
	}
	row := s.runs.snapshot()[0]
	if !row.valid() || row.Hooks[0].Status != "Interrupted" || row.Next[0].Status != "Skipped" || r.Hooks[0].Status != "Running" {
		t.Fatal("lost completion receipt released a linked job")
	}
}
