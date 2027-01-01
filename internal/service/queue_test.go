package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/recovery"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestQueueOrderAndWarnings(t *testing.T) {
	now := time.Now()
	task := func(id string, p plan.Priority, age time.Duration) job.Job {
		return job.Job{ID: id, Priority: p, Created: now.Add(-age), State: "Queued", UID: 12, Path: "private", Target: "private", CleanupUser: "private"}
	}
	tenant := &Tenant{state: job.State{QueuePolicy: plan.QueuePolicy{SlowMinutes: 10, StaleHours: 2}, Jobs: []job.Job{
		task("p", plan.High, time.Hour), task("f", plan.High, time.Hour), task("h", plan.High, time.Minute),
		task("l", plan.Low, 30*time.Minute), task("n", plan.Normal, 5*time.Minute), task("a", plan.Normal, 5*time.Minute),
		{ID: "r", State: "Running", Started: now.Add(-10 * time.Minute)}, {ID: "c", State: "Completed"},
	}, Points: []storage.Point{{Partial: true, Time: now}, {Time: now.Add(-2 * time.Hour)}}}}
	tenant.state.Jobs[0].Paused = true
	tenant.state.Jobs[1].State = "Retrying"
	tenant.state.Jobs[1].RetryAt = now.Add(time.Minute)
	tenants := map[string]*Tenant{"first": tenant, "empty": {state: job.State{QueuePolicy: plan.QueuePolicy{StaleHours: 1}}}, "off": {}}
	var order string
	for _, item := range queueItems(tenants, now) {
		j := item.Job
		order += j.ID
		if item.Slow != (j.ID == "r") || j.UID != 0 || j.Target+j.Path+j.CleanupUser != "" {
			t.Fatal("incorrect queue detail")
		}
	}
	if order != "rlhanfp" || tenant.state.Jobs[0].UID != 12 {
		t.Fatal(order)
	}
	w := queueWarnings(tenants, now)
	if len(w) != 2 || w[0].Account != "empty" || !w[0].LastFull.IsZero() || w[1].Account != "first" || !w[1].LastFull.Equal(now.Add(-2*time.Hour)) {
		t.Fatal(w)
	}
	if len(queueWarnings(tenants, now.Add(-time.Second))) != 1 {
		t.Fatal("premature warning")
	}
}

// Two clone jobs of one account go to the same server. Both have to run.
func TestSameWork(t *testing.T) {
	first, second := job.Job{Action: "clone", Target: "standby", PlanID: system.Token()}, job.Job{Action: "clone", Target: "standby", PlanID: system.Token()}
	if sameWork(first, second) || !sameWork(first, first) {
		t.Fatal("clone jobs are mixed up")
	}
}

func TestQueuePolicyAndRetries(t *testing.T) {
	for _, p := range []plan.QueuePolicy{{Restore: "urgent"}, {Retries: 4}, {Retries: -1}, {DelaySeconds: 1}, {StaleHours: 8761}, {SlowMinutes: -1}} {
		if p.Valid() {
			t.Fatal(p)
		}
	}
	for _, l := range []plan.QueueLimits{{}, {Workers: 17, BackupWorkers: 1}, {Workers: 1, BackupWorkers: 2}, {Workers: 1}} {
		if l.Valid() {
			t.Fatal(l)
		}
	}
	policy := plan.QueuePolicy{Backup: plan.Low, Download: plan.High, Retries: 3, DelaySeconds: 10, StaleHours: 24}
	if recovery.Resume(job.Portable(job.State{QueuePolicy: policy}), time.Now(), nil, system.Token()).QueuePolicy != policy {
		t.Fatal("queue policy lost")
	}
	j := job.Job{Action: "backup", Stage: "capture", Attempt: 1}
	configure(&j, policy, plan.BackupPlan{Priority: plan.High, NoRetry: true})
	if j.Priority != plan.High || j.RetryLimit != 0 {
		t.Fatal(j)
	}
	configure(&j, policy, plan.BackupPlan{})
	failure := fmt.Errorf("private detail: %w", exec.Command("sh", "-c", "exit 1").Run())
	now := time.Now()
	for attempt := 1; attempt <= 4; attempt++ {
		run := j
		run.Attempt = attempt
		outcome(&run, now, nil, failure)
		if strings.Contains(run.Problem, "private") {
			t.Fatal("private details exposed")
		}
		if attempt == 4 {
			if run.State != "Failed" {
				t.Fatal(run)
			}
		} else if run.State != "Retrying" || !run.Finished.IsZero() || run.RetryAt.Sub(now) != time.Duration(10<<(attempt-1))*time.Second {
			t.Fatal(run)
		}
	}
	for _, err := range []error{refuse.Denied, refuse.Invalid, refuse.Missing, refuse.LowSpace, context.DeadlineExceeded, errors.Join(failure, refuse.PublicationUnknown), errors.Join(failure, context.Canceled), exec.Command("sh", "-c", "exit 12").Run()} {
		if j.Retryable(err) {
			t.Fatal(err)
		}
	}
	for _, action := range []string{"applyFiles", "restoreDatabase", "restoreMail", "copy", "compact", "check", "index", "download"} {
		run := j
		run.Action = action
		if run.Retryable(failure) {
			t.Fatal(action)
		}
	}
	j.Stage = "retention"
	outcome(&j, now, nil, failure)
	if j.State != "Partial" {
		t.Fatal("retention failure retried")
	}
	j.Stage = "replicate"
	outcome(&j, now, context.Canceled, failure)
	if j.State != "Cancelled" {
		t.Fatal("cancelled copy retried")
	}
}

func TestQueuedAdmissionAndRestart(t *testing.T) {
	r := storage.Repository{Account: account.Account{Identity: account.Identity{UID: 10}}, Work: t.TempDir()}
	tenant, err := openTenant(r)
	testkit.Must(t, err)
	now := time.Now()
	running := job.Job{Action: "backup", ID: system.Token(), State: "Running"}
	retry := job.Job{Action: "sync", ID: system.Token(), State: "Retrying", UID: 10, RetryAt: now.Add(time.Hour)}
	s := job.State{Jobs: []job.Job{running}, Points: []storage.Point{{ID: system.Token()}}}
	if enqueue(&s, job.Job{Action: "scheduled"}, true) != refuse.Busy {
		t.Fatal("duplicate capture")
	}
	testkit.Must(t, enqueue(&s, retry, true))
	testkit.Must(t, tenant.save(s))
	running.Stage = "retention"
	testkit.Must(t, tenant.checkpoint(running))
	s = tenant.view()
	if s.Jobs[0].ID != retry.ID || s.Jobs[1].Stage != "retention" {
		t.Fatal("checkpoint overwrote queued job")
	}
	if enqueue(&s, job.Job{Action: "download", Point: system.Token()}, true) != refuse.Busy {
		t.Fatal("accepted source during expiry")
	}
	tenant, err = openTenant(r)
	testkit.Must(t, err)
	s = tenant.view()
	if !lastFailed(s) || s.Jobs[1].State != "Interrupted" || s.Jobs[0].State != "Retrying" {
		t.Fatal(s.Jobs)
	}
	for _, action := range []string{"pauseJob", "priority", "resumeJob", "retryNow", "cancel"} {
		if tenant.request(Request{ID: retry.ID, Action: action}, 11, "Account", now) != refuse.Denied {
			t.Fatal(action)
		}
	}
	testkit.Must(t, tenant.request(Request{ID: retry.ID, Action: "cancel"}, 10, "Account", now))
	if active(tenant.view()) {
		t.Fatal("retry not cancelled")
	}
	for i := range 4 {
		err := tenant.request(Request{Action: "download", ID: s.Points[0].ID, Path: fmt.Sprintf("homedir/%d", i), Enqueue: true}, 0, "Administrator", now)
		if i < 3 {
			testkit.Must(t, err)
		} else if err != exportLimit {
			t.Fatal("waiting exports did not count")
		}
	}
}

func TestQueueRetentionAndHistory(t *testing.T) {
	now := time.Now()
	s := job.State{Notes: map[string]plan.Annotation{"old": {Note: "preserve"}}, Jobs: []job.Job{
		{ID: "preview", Point: "old", State: "Completed", Action: "previewFiles", Finished: now},
		{ID: "pending", Point: "pending", State: "Queued", Paused: true},
	}}
	notes := s.RetentionNotes(now)
	if !notes["old"].Pinned || !notes["pending"].Pinned || s.Notes["old"].Pinned || s.RetentionNotes(now.Add(job.Lifetime))["old"].Pinned {
		t.Fatal(notes)
	}
	for i := range 98 {
		s.Jobs = append([]job.Job{{ID: fmt.Sprint(i), State: "Completed"}}, s.Jobs...)
	}
	testkit.Must(t, enqueue(&s, job.Job{ID: "apply", Parent: "preview", State: "Queued", Action: "applyFiles"}, true))
	if len(s.Jobs) != 100 || s.JobIndex("preview") < 0 || s.JobIndex("pending") < 0 || s.JobIndex("0") >= 0 {
		t.Fatal("lost reserved history")
	}
	for i := range s.Jobs {
		s.Jobs[i].State = "Running"
	}
	if enqueue(&s, job.Job{Action: "backup"}, true) != refuse.Busy {
		t.Fatal("evicted active work")
	}
}

func TestQueueBusyPlanAndUserLimit(t *testing.T) {
	now := time.Date(2026, 12, 24, 1, 0, 0, 0, time.UTC)
	s := job.State{Schedule: "00:00", Jobs: []job.Job{{ID: system.Token(), Action: "backup", State: "Retrying", UID: 10}},
		Plans: []plan.BackupPlan{{ID: "other", Times: []plan.Trigger{{At: "00:00"}}}}}
	if id, due := s.Due(now); !due || id != "other" || s.LastScheduled != "" {
		t.Fatal("busy backup hid an independent schedule")
	}
	if enqueue(&s, job.Job{ID: system.Token(), Action: "copy", UID: 10}, true) != refuse.Busy {
		t.Fatal("account user filled the waiting queue")
	}
	testkit.Must(t, enqueue(&s, job.Job{ID: system.Token(), Action: "copy", UID: 11}, true))
}

// The clock ran a year ahead and is right again. A customer must not wait a year
// for the next backup, nor the administrator for the next message.
func TestLimitsAfterWrongClock(t *testing.T) {
	now := time.Now()
	tenant, err := openTenant(storage.Repository{Work: t.TempDir()})
	testkit.Must(t, err)
	ask := func(at time.Time) error {
		return tenant.request(Request{Action: "backup"}, 22, "Account", at)
	}
	testkit.Must(t, tenant.save(job.State{OnDemand: true, AlertEmail: "ops@example.test", LastRequest: now.AddDate(1, 0, 0), LastAlert: now.AddDate(1, 0, 0)}))
	testkit.Must(t, ask(now))
	s := tenant.view()
	s.Jobs[0].State = "Running"
	testkit.Must(t, tenant.save(s))
	stopped, stop := context.WithCancel(t.Context())
	stop() // Nothing is sent.
	tenant.finish(stopped, t.Context(), s.Jobs[0], nil, refuse.LowSpace)
	if at := tenant.view().LastAlert; at.After(time.Now()) {
		t.Fatal("no message until", at)
	}
	if ask(now.Add(59*time.Minute)) != rateLimit || ask(now.Add(time.Hour)) != nil {
		t.Fatal("wrong limit after the clock was set right")
	}
	// Nor may a backup from that time hide that there was none since.
	tenant.state = job.State{QueuePolicy: plan.QueuePolicy{StaleHours: 24}, Points: []storage.Point{{Time: now.AddDate(1, 0, 0)}, {Time: now.AddDate(0, 0, -2)}}}
	if w := queueWarnings(map[string]*Tenant{"alice": tenant}, now); len(w) != 1 || !w[0].LastFull.Equal(now.AddDate(0, 0, -2)) {
		t.Fatal("no warning about an old backup", w)
	}
}

// Somebody starts the weekly job by hand ten minutes before its time. The run
// that falls into this backup follows when it has ended, also after midnight.
func TestRunTimeDuringSameJob(t *testing.T) {
	at := func(day, hour, minute int) time.Time {
		return time.Date(2026, 12, day, hour, minute, 0, 0, time.UTC)
	}
	for _, end := range []time.Time{at(27, 23, 40), at(28, 0, 20), at(29, 0, 20)} {
		id := system.Token()
		tenant := &Tenant{repo: storage.Repository{Work: t.TempDir()}}
		tenant.state = job.State{Seen: at(27, 22, 49), Plans: []plan.BackupPlan{{ID: id, Times: []plan.Trigger{{At: "23:00", Calendar: plan.Calendar{Weekdays: 1}, Last: "2026-12-20T23:00"}}}},
			Jobs: []job.Job{{ID: system.Token(), Action: "backup", PlanID: id, State: "Running"}}}
		for now := at(27, 22, 50); now.Before(end); now = now.Add(time.Minute) {
			if tenant.due(now) {
				t.Fatal("twice at the same time")
			}
		}
		tenant.state.Jobs[0].State, tenant.state.Jobs[0].Finished = "Failed", end
		if !tenant.due(end) {
			t.Fatal("the weekly backup is forgotten when the other one ends at", end)
		}
		if _, due := tenant.state.Due(end); !due || tenant.state.Plans[0].Times[0].Last != "2026-12-27T23:00" {
			t.Fatal("wrong run", tenant.state.Plans[0].Times)
		}
		if tenant.due(end.Add(time.Minute)) {
			t.Fatal("ran twice")
		}
	}
}

// The cleanup joins the queue in the same step that saves the finished backup.
// In between, the account would look idle for a moment.
func TestUpkeepFollowsScheduledBackup(t *testing.T) {
	for action, want := range map[string][]string{"scheduled": {"check", "compact", "scheduled"}, "backup": {"backup"}} {
		dir := t.TempDir()
		tenant := &Tenant{repo: storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice"}, Repo: filepath.Join(dir, "repo")}, Work: dir}}
		j := job.Job{ID: system.Token(), Action: action, State: "Running", Stage: "retention", Attempt: 1}
		tenant.state.Jobs = []job.Job{j}
		tenant.finish(t.Context(), t.Context(), j, nil, nil)
		data, err := os.ReadFile(filepath.Join(dir, "state.json"))
		testkit.Must(t, err)
		var saved job.State
		testkit.Must(t, json.Unmarshal(data, &saved))
		var got []string
		for _, j := range saved.Jobs {
			got = append(got, j.Action)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s is saved together with %v, expected %v", action, got, want)
		}
		if len(want) == 3 && !saved.Jobs[1].Created.Before(saved.Jobs[0].Created) {
			t.Error("the check does not wait for the cleanup")
		}
	}
}
