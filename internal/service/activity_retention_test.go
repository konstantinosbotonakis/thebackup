package service

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/files"
	"thebackup/internal/job"
	"thebackup/internal/monitor"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestActivityBoundaries(t *testing.T) {
	s := Service{}
	for _, action := range []string{"activityRetention", "previewActivityRetention", "saveActivityRetention", "recentJobs"} {
		for _, uid := range []uint32{1000, 1001} {
			res, err := s.dispatch(t.Context(), Request{Action: action}, uid)
			if err != refuse.Denied || res.Activity != nil || res.RecentJobs != nil {
				t.Fatalf("%s escaped WHM", action)
			}
		}
	}
	for _, p := range []job.ActivityPolicy{{LogDays: -1}, {AlertDays: -1}, {QueueHours: -1}, {LogDays: 36501}, {AlertDays: 36501}, {QueueHours: 8761}} {
		if _, err := s.dispatch(t.Context(), Request{Action: "previewActivityRetention", Activity: &p}, 0); err != refuse.ActivityInvalid {
			t.Fatal(p, err)
		}
	}
	if _, err := s.dispatch(t.Context(), Request{Action: "saveActivityRetention", Activity: &job.ActivityPolicy{}}, 0); err != activityChanged {
		t.Fatal("unreviewed cleanup")
	}
	if _, err := s.dispatch(t.Context(), Request{Action: "previewActivityRetention", Activity: &job.ActivityPolicy{Revision: system.Token()}}, 0); err != activityChanged {
		t.Fatal("stale policy")
	}
	settings, err := job.LoadActivity(t.TempDir())
	testkit.Must(t, err)
	if settings != (job.ActivityPolicy{QueueHours: 48}) {
		t.Fatal(settings)
	}
}

func TestActivityExpirySafeguards(t *testing.T) {
	now := time.Now().UTC()
	old := now.Add(-24 * time.Hour)
	base := job.Job{ID: system.Token(), Action: "backup", State: "Completed", Finished: old}
	changes := []func(*job.Job){
		func(j *job.Job) { j.Finished = old.Add(time.Nanosecond) },
		func(j *job.Job) { j.Finished = time.Time{} },
		func(j *job.Job) { j.State = "Running" },
		func(j *job.Job) { j.State = "Retrying" },
		func(j *job.Job) { j.State = "Queued"; j.Paused = true },
		func(j *job.Job) { j.Unconfirmed = true },
		func(j *job.Job) { j.CleanupUser = "pending" },
		func(j *job.Job) { j.Hooks = []job.HookReport{{When: "after", Status: "Running"}} },
		func(j *job.Job) { j.GroupGate = &atomic.Uint32{} },
		func(j *job.Job) { j.Action = "applyFiles"; j.Finished = now.Add(-files.UndoLifetime + time.Nanosecond) },
		func(j *job.Job) { j.State = "Unknown" },
	}
	jobs := []job.Job{base}
	for _, edit := range changes {
		j := base
		j.ID = system.Token()
		edit(&j)
		jobs = append(jobs, j)
	}
	parent := job.Job{ID: system.Token(), State: "Completed", Action: "previewFiles", Finished: old}
	jobs = append(jobs, parent, job.Job{ID: system.Token(), Action: "applyFiles", Parent: parent.ID, State: "Queued"})
	drop, protected := removableJobs(jobs, now, old)
	if len(drop) != 1 || !drop[base.ID] || protected != len(changes)-1 {
		t.Fatal(drop, protected)
	}
	if dup, _ := removableJobs([]job.Job{base, {ID: base.ID, State: "Queued"}}, now, old); len(dup) != 0 {
		t.Fatal("removed an ambiguous receipt")
	}
	applied := job.Job{ID: system.Token(), Action: "applyFiles", Finished: now.Add(-files.UndoLifetime), State: "Completed"}
	drop, _ = removableJobs([]job.Job{applied}, now, old)
	if !drop[applied.ID] {
		t.Fatal("expired file undo still reserved")
	}
}

func TestActivitySweep(t *testing.T) {
	now := time.Now().UTC()
	p := job.ActivityPolicy{LogDays: 7, AlertDays: 30}
	old := now.AddDate(0, 0, -10)
	completed := job.Job{ID: system.Token(), State: "Completed", Action: "backup", Finished: old}
	recent := job.Job{ID: system.Token(), State: "Failed", Finished: now}
	tenant := &Tenant{repo: storage.Repository{Account: account.Account{ID: system.Token()}, Work: t.TempDir()}, state: job.State{Jobs: []job.Job{recent, completed}, Points: []storage.Point{{ID: system.Token()}}, LastAlert: old}}
	held := &Tenant{repo: storage.Repository{Account: account.Account{Held: &account.RecoveryHold{Snapshot: system.Token()}}}, state: tenant.state}
	prior := tenant.state
	svc := Service{tenants: map[string]*Tenant{"alice": tenant, "bob": held}}
	svc.runs.file = filepath.Join(t.TempDir(), "history")
	retired := groupRun{ID: system.Token(), Phase: "Done", Finished: old}
	pending := groupRun{ID: system.Token(), Phase: "Done", Finished: old, Next: []scheduledJob{{Status: "Scheduled"}}}
	active := groupRun{ID: system.Token(), Phase: "Accounts", Created: old}
	svc.runs.items = []groupRun{active, pending, retired}
	svc.monitors.journal = monitor.Journal{Recent: []monitor.Incident{{Closed: old}, {Closed: now.AddDate(0, 0, -30)}}}
	preview := svc.activityPass(t.Context(), p, now, false)
	c := preview.Counts
	if c.Jobs != 1 || c.Runs != 1 || c.Protected != 1 || c.Alerts != 1 || c.Accounts != 1 || len(tenant.state.Jobs) != 2 || len(svc.runs.items) != 3 || len(svc.monitors.journal.Recent) != 2 {
		t.Fatal(c)
	}
	if preview.Approval != svc.activityPass(t.Context(), p, now.Add(time.Hour), false).Approval {
		t.Fatal("unchanged review invalidated")
	}
	oldID := tenant.state.Jobs[1].ID
	tenant.state.Jobs[1].ID = system.Token()
	if preview.Approval == svc.activityPass(t.Context(), p, now, false).Approval {
		t.Fatal("different job with same count authorized")
	}
	tenant.state.Jobs[1].ID = oldID
	p.Paused = true
	svc.activityPass(t.Context(), p, now, true)
	if len(tenant.state.Jobs) != 2 {
		t.Fatal("paused policy mutated log")
	}
	p.Paused = false
	svc.monitors.sending = true
	res := svc.activityPass(t.Context(), p, now, true)
	if res.Counts.Failed != 0 || res.Counts.Deferred != 1 || len(svc.monitors.journal.Recent) != 2 {
		t.Fatal(res)
	}
	if len(tenant.state.Jobs) != 1 || len(prior.Jobs) != 2 || prior.Jobs[1].ID != completed.ID || len(held.state.Jobs) != 2 {
		t.Fatal("mutation or held history affected")
	}
	if len(svc.runs.items) != 2 || svc.runs.items[1].ID != pending.ID {
		t.Fatal("pending schedule removed")
	}
	reopened, err := openTenant(tenant.repo)
	testkit.Must(t, err)
	after := reopened.view()
	if len(after.Jobs) != 1 || after.Jobs[0].ID != recent.ID || after.Points[0].ID != prior.Points[0].ID || !after.LastAlert.Equal(old) {
		t.Fatal("wrong durable state")
	}
	if again := svc.activityPass(t.Context(), p, now, true); again.Counts.Jobs+again.Counts.Runs != 0 {
		t.Fatal("repeated removal")
	}
}

func TestActivityFailure(t *testing.T) {
	now := time.Now()
	j := job.Job{ID: system.Token(), State: "Completed", Finished: now.Add(-48 * time.Hour)}
	tnt := &Tenant{repo: storage.Repository{Work: filepath.Join(t.TempDir(), "absent")}, state: job.State{Jobs: []job.Job{j}}}
	svc := Service{tenants: map[string]*Tenant{"alice": tnt}}
	svc.runs.items = []groupRun{{ID: system.Token(), Phase: "Done", Finished: j.Finished}}
	svc.runs.file = filepath.Join(tnt.repo.Work, "shared-runs")
	got := svc.activityPass(t.Context(), job.ActivityPolicy{LogDays: 1}, now, true)
	if got.Counts.Failed != 2 || got.Counts.Jobs+got.Counts.Runs != 0 || len(svc.runs.items) != 1 || len(tnt.view().Jobs) != 1 {
		t.Fatal("reported success before durable write", got)
	}
}

func TestRecentJobs(t *testing.T) {
	now := time.Now()
	a, b := &Tenant{}, &Tenant{}
	svc := Service{tenants: map[string]*Tenant{"alice": a, "bob": b}}
	svc.activity.policy.QueueHours = 12
	for i := range 75 {
		j := job.Job{ID: fmt.Sprintf("%064x", i), State: "Completed", Action: "backup", PlanName: "Nightly", Finished: now.Add(-time.Hour), Target: "private", Path: "private", Problem: "private", CleanupUser: "private"}
		if i == 0 {
			j.Hooks = []job.HookReport{{Name: "private", Status: "Failed"}}
		}
		if i%2 == 0 {
			a.state.Jobs = append(a.state.Jobs, j)
		} else {
			b.state.Jobs = append(b.state.Jobs, j)
		}
	}
	b.state.Jobs = append(b.state.Jobs, job.Job{ID: system.Token(), State: "Cancelled", Finished: now.Add(-12 * time.Hour)}, job.Job{State: "Running"}, job.Job{State: "Completed", Finished: now, Hooks: []job.HookReport{{When: "after", Status: "Waiting"}}})
	get := func(q jobSearch) *recentPage {
		r, err := svc.recentJobs(t.Context(), &call{at: now}, q)
		testkit.Must(t, err)
		return r.RecentJobs
	}
	first := get(jobSearch{})
	second := get(jobSearch{Cursor: first.Next})
	if first.Total != 75 || first.Next != 50 || len(second.Rows) != 25 || second.Next != 0 || first.Rows[0].Account != "alice" {
		t.Fatal("bad pages")
	}
	var ids []string
	for _, j := range slices.Concat(first.Rows, second.Rows) {
		if slices.Contains(ids, j.ID) {
			t.Fatal("overlap")
		}
		ids = append(ids, j.ID)
	}
	data, err := json.Marshal(first)
	testkit.Must(t, err)
	if strings.Contains(string(data), "private") || get(jobSearch{Target: "attention"}).Total != 1 || get(jobSearch{Search: "BOB"}).Total != 37 || get(jobSearch{Search: "night"}).Total != 75 {
		t.Fatal("filter or output")
	}
	b.state.Jobs[0].PlanName = strings.Repeat("α", 80)
	if get(jobSearch{Search: strings.Repeat("Α", 80)}).Total != 1 {
		t.Fatal("valid non-ASCII job name was rejected")
	}
	svc.activity.policy.QueueHours = 0
	if get(jobSearch{Target: "cancelled"}).Total != 1 {
		t.Fatal("zero hour filter hid history")
	}
}

func TestActivityScale(t *testing.T) {
	if os.Getenv("TEST_PERFORMANCE") != "1" {
		t.Skip("set TEST_PERFORMANCE=1")
	}
	s := Service{tenants: map[string]*Tenant{}}
	now := time.Now().UTC()
	for i := range 1000 {
		name := fmt.Sprintf("site%d", i)
		jobs := make([]job.Job, 100)
		for n := range jobs {
			jobs[n] = job.Job{ID: fmt.Sprintf("%064x", 100*i+n), Action: "backup", State: "Completed", Finished: now.Add(-time.Duration(n) * 24 * time.Hour)}
		}
		s.tenants[name] = &Tenant{repo: storage.Repository{Account: account.Account{ID: system.Token()}}, state: job.State{Jobs: jobs}}
	}
	for run := 1; run <= 3; run++ {
		start := time.Now()
		page, err := s.recentJobs(t.Context(), &call{at: now}, jobSearch{})
		testkit.Must(t, err)
		read := time.Since(start)
		if page.RecentJobs.Total != 100000 || len(page.RecentJobs.Rows) != 50 {
			t.Fatal("missing history")
		}
		start = time.Now()
		plan := s.activityPass(t.Context(), job.ActivityPolicy{LogDays: 30}, now, false)
		if plan.Counts.Jobs != 70000 || plan.Counts.Accounts != 1000 || plan.Approval == "" {
			t.Fatal(plan.Counts)
		}
		t.Logf("%d | 1,000 accounts and 100,000 jobs, first page %v, preview 70,000 expirations %v", run, read, time.Since(start))
	}
}
