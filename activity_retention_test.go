package main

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
)

func TestActivityBoundaries(t *testing.T) {
	s := Service{}
	for _, action := range []string{"activityRetention", "previewActivityRetention", "saveActivityRetention", "recentJobs"} {
		for _, uid := range []uint32{1000, 1001} {
			res, err := s.dispatch(t.Context(), Request{Action: action}, uid)
			if err != denied || res.Activity != nil || res.RecentJobs != nil {
				t.Fatalf("%s escaped WHM", action)
			}
		}
	}
	for _, p := range []activityPolicy{{LogDays: -1}, {AlertDays: -1}, {QueueHours: -1}, {LogDays: 36501}, {AlertDays: 36501}, {QueueHours: 8761}} {
		if _, err := s.dispatch(t.Context(), Request{Action: "previewActivityRetention", Activity: &p}, 0); err != activityInvalid {
			t.Fatal(p, err)
		}
	}
	if _, err := s.dispatch(t.Context(), Request{Action: "saveActivityRetention", Activity: &activityPolicy{}}, 0); err != activityChanged {
		t.Fatal("unreviewed cleanup")
	}
	if _, err := s.dispatch(t.Context(), Request{Action: "previewActivityRetention", Activity: &activityPolicy{Revision: token()}}, 0); err != activityChanged {
		t.Fatal("stale policy")
	}
	settings, err := loadActivity(t.TempDir())
	must(t, err)
	if settings != (activityPolicy{QueueHours: 48}) {
		t.Fatal(settings)
	}
}

func TestActivityExpirySafeguards(t *testing.T) {
	now := time.Now().UTC()
	old := now.Add(-24 * time.Hour)
	base := Job{ID: token(), Action: "backup", State: "Completed", Finished: old}
	changes := []func(*Job){
		func(j *Job) { j.Finished = old.Add(time.Nanosecond) },
		func(j *Job) { j.Finished = time.Time{} },
		func(j *Job) { j.State = "Running" },
		func(j *Job) { j.State = "Retrying" },
		func(j *Job) { j.State = "Queued"; j.Paused = true },
		func(j *Job) { j.Unconfirmed = true },
		func(j *Job) { j.CleanupUser = "pending" },
		func(j *Job) { j.Hooks = []hookReport{{When: "after", Status: "Running"}} },
		func(j *Job) { j.groupGate = &atomic.Uint32{} },
		func(j *Job) { j.Action = "applyFiles"; j.Finished = now.Add(-undoLifetime + time.Nanosecond) },
		func(j *Job) { j.State = "Unknown" },
	}
	jobs := []Job{base}
	for _, edit := range changes {
		j := base
		j.ID = token()
		edit(&j)
		jobs = append(jobs, j)
	}
	parent := Job{ID: token(), State: "Completed", Action: "previewFiles", Finished: old}
	jobs = append(jobs, parent, Job{ID: token(), Action: "applyFiles", Parent: parent.ID, State: "Queued"})
	drop, protected := removableJobs(jobs, now, old)
	if len(drop) != 1 || !drop[base.ID] || protected != len(changes)-1 {
		t.Fatal(drop, protected)
	}
	if dup, _ := removableJobs([]Job{base, {ID: base.ID, State: "Queued"}}, now, old); len(dup) != 0 {
		t.Fatal("removed an ambiguous receipt")
	}
	applied := Job{ID: token(), Action: "applyFiles", Finished: now.Add(-undoLifetime), State: "Completed"}
	drop, _ = removableJobs([]Job{applied}, now, old)
	if !drop[applied.ID] {
		t.Fatal("expired file undo still reserved")
	}
}

func TestActivitySweep(t *testing.T) {
	now := time.Now().UTC()
	p := activityPolicy{LogDays: 7, AlertDays: 30}
	old := now.AddDate(0, 0, -10)
	completed := Job{ID: token(), State: "Completed", Action: "backup", Finished: old}
	recent := Job{ID: token(), State: "Failed", Finished: now}
	tenant := &Tenant{repo: Repository{Account: Account{ID: token()}, Work: t.TempDir()}, state: State{Jobs: []Job{recent, completed}, Points: []Point{{ID: token()}}, LastAlert: old}}
	held := &Tenant{repo: Repository{Account: Account{Held: &recoveryHold{Snapshot: token()}}}, state: tenant.state}
	prior := tenant.state
	svc := Service{tenants: map[string]*Tenant{"alice": tenant, "bob": held}}
	svc.runs.file = filepath.Join(t.TempDir(), "history")
	retired := groupRun{ID: token(), Phase: "Done", Finished: old}
	pending := groupRun{ID: token(), Phase: "Done", Finished: old, Next: []scheduledJob{{Status: "Scheduled"}}}
	active := groupRun{ID: token(), Phase: "Accounts", Created: old}
	svc.runs.items = []groupRun{active, pending, retired}
	svc.monitors.journal = monitorJournal{Recent: []monitorIncident{{Closed: old}, {Closed: now.AddDate(0, 0, -30)}}}
	preview := svc.activityPass(t.Context(), p, now, false)
	c := preview.Counts
	if c.Jobs != 1 || c.Runs != 1 || c.Protected != 1 || c.Alerts != 1 || c.Accounts != 1 || len(tenant.state.Jobs) != 2 || len(svc.runs.items) != 3 || len(svc.monitors.journal.Recent) != 2 {
		t.Fatal(c)
	}
	if preview.Approval != svc.activityPass(t.Context(), p, now.Add(time.Hour), false).Approval {
		t.Fatal("unchanged review invalidated")
	}
	oldID := tenant.state.Jobs[1].ID
	tenant.state.Jobs[1].ID = token()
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
	must(t, err)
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
	j := Job{ID: token(), State: "Completed", Finished: now.Add(-48 * time.Hour)}
	tnt := &Tenant{repo: Repository{Work: filepath.Join(t.TempDir(), "absent")}, state: State{Jobs: []Job{j}}}
	svc := Service{tenants: map[string]*Tenant{"alice": tnt}}
	svc.runs.items = []groupRun{{ID: token(), Phase: "Done", Finished: j.Finished}}
	svc.runs.file = filepath.Join(tnt.repo.Work, "shared-runs")
	got := svc.activityPass(t.Context(), activityPolicy{LogDays: 1}, now, true)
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
		j := Job{ID: fmt.Sprintf("%064x", i), State: "Completed", Action: "backup", PlanName: "Nightly", Finished: now.Add(-time.Hour), Target: "private", Path: "private", Problem: "private", CleanupUser: "private"}
		if i == 0 {
			j.Hooks = []hookReport{{Name: "private", Status: "Failed"}}
		}
		if i%2 == 0 {
			a.state.Jobs = append(a.state.Jobs, j)
		} else {
			b.state.Jobs = append(b.state.Jobs, j)
		}
	}
	b.state.Jobs = append(b.state.Jobs, Job{ID: token(), State: "Cancelled", Finished: now.Add(-12 * time.Hour)}, Job{State: "Running"}, Job{State: "Completed", Finished: now, Hooks: []hookReport{{When: "after", Status: "Waiting"}}})
	get := func(q Request) *recentPage { r, err := svc.recentJobs(q, 0, now); must(t, err); return r.RecentJobs }
	first := get(Request{})
	second := get(Request{Cursor: first.Next})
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
	must(t, err)
	if strings.Contains(string(data), "private") || get(Request{Target: "attention"}).Total != 1 || get(Request{Search: "BOB"}).Total != 37 || get(Request{Search: "night"}).Total != 75 {
		t.Fatal("filter or output")
	}
	b.state.Jobs[0].PlanName = strings.Repeat("α", 80)
	if get(Request{Search: strings.Repeat("Α", 80)}).Total != 1 {
		t.Fatal("valid non-ASCII job name was rejected")
	}
	svc.activity.policy.QueueHours = 0
	if get(Request{Target: "cancelled"}).Total != 1 {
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
		jobs := make([]Job, 100)
		for n := range jobs {
			jobs[n] = Job{ID: fmt.Sprintf("%064x", 100*i+n), Action: "backup", State: "Completed", Finished: now.Add(-time.Duration(n) * 24 * time.Hour)}
		}
		s.tenants[name] = &Tenant{repo: Repository{Account: Account{ID: token()}}, state: State{Jobs: jobs}}
	}
	for run := 1; run <= 3; run++ {
		start := time.Now()
		page, err := s.recentJobs(Request{}, 0, now)
		must(t, err)
		read := time.Since(start)
		if page.RecentJobs.Total != 100000 || len(page.RecentJobs.Rows) != 50 {
			t.Fatal("missing history")
		}
		start = time.Now()
		plan := s.activityPass(t.Context(), activityPolicy{LogDays: 30}, now, false)
		if plan.Counts.Jobs != 70000 || plan.Counts.Accounts != 1000 || plan.Approval == "" {
			t.Fatal(plan.Counts)
		}
		t.Logf("%d | 1,000 accounts and 100,000 jobs, first page %v, preview 70,000 expirations %v", run, read, time.Since(start))
	}
}
