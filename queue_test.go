package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestQueueOrderAndWarnings(t *testing.T) {
	now := time.Now()
	job := func(id string, p Priority, age time.Duration) Job {
		return Job{ID: id, Priority: p, Created: now.Add(-age), State: "Queued", UID: 12, Path: "private", Target: "private", CleanupUser: "private"}
	}
	tenant := &Tenant{state: State{QueuePolicy: QueuePolicy{SlowMinutes: 10, StaleHours: 2}, Jobs: []Job{
		job("p", high, time.Hour), job("f", high, time.Hour), job("h", high, time.Minute),
		job("l", low, 30*time.Minute), job("n", normal, 5*time.Minute), job("a", normal, 5*time.Minute),
		{ID: "r", State: "Running", Started: now.Add(-10 * time.Minute)}, {ID: "c", State: "Completed"},
	}, Points: []Point{{Partial: true, Time: now}, {Time: now.Add(-2 * time.Hour)}}}}
	tenant.state.Jobs[0].Paused = true
	tenant.state.Jobs[1].State = "Retrying"
	tenant.state.Jobs[1].RetryAt = now.Add(time.Minute)
	tenants := map[string]*Tenant{"first": tenant, "empty": {state: State{QueuePolicy: QueuePolicy{StaleHours: 1}}}, "off": {}}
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

func TestQueuePolicyAndRetries(t *testing.T) {
	for _, p := range []QueuePolicy{{Restore: "urgent"}, {Retries: 4}, {Retries: -1}, {DelaySeconds: 1}, {StaleHours: 8761}, {SlowMinutes: -1}} {
		if p.valid() {
			t.Fatal(p)
		}
	}
	for _, l := range []QueueLimits{{}, {Workers: 17, BackupWorkers: 1}, {Workers: 1, BackupWorkers: 2}, {Workers: 1}} {
		if l.valid() {
			t.Fatal(l)
		}
	}
	policy := QueuePolicy{Backup: low, Download: high, Retries: 3, DelaySeconds: 10, StaleHours: 24}
	if portable(State{QueuePolicy: policy}).resume(time.Now(), nil, token()).QueuePolicy != policy {
		t.Fatal("queue policy lost")
	}
	j := Job{Action: "backup", Stage: "capture", Attempt: 1}
	j.configure(policy, BackupPlan{Priority: high, NoRetry: true})
	if j.Priority != high || j.RetryLimit != 0 {
		t.Fatal(j)
	}
	j.configure(policy, BackupPlan{})
	failure := fmt.Errorf("private detail: %w", exec.Command("sh", "-c", "exit 1").Run())
	now := time.Now()
	for attempt := 1; attempt <= 4; attempt++ {
		run := j
		run.Attempt = attempt
		run.outcome(now, nil, failure)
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
	for _, err := range []error{denied, invalid, missing, lowSpace, context.DeadlineExceeded, errors.Join(failure, publicationUnknown), errors.Join(failure, context.Canceled), exec.Command("sh", "-c", "exit 12").Run()} {
		if j.retryable(err) {
			t.Fatal(err)
		}
	}
	for _, action := range []string{"applyFiles", "restoreDatabase", "restoreMail", "copy", "compact", "check", "index", "download"} {
		run := j
		run.Action = action
		if run.retryable(failure) {
			t.Fatal(action)
		}
	}
	j.Stage = "retention"
	j.outcome(now, nil, failure)
	if j.State != "Partial" {
		t.Fatal("retention failure retried")
	}
	j.Stage = "replicate"
	j.outcome(now, context.Canceled, failure)
	if j.State != "Cancelled" {
		t.Fatal("cancelled copy retried")
	}
}

func TestQueuedAdmissionAndRestart(t *testing.T) {
	r := Repository{Account: Account{Identity: Identity{UID: 10}}, Work: t.TempDir()}
	tenant, err := openTenant(r)
	must(t, err)
	now := time.Now()
	running := Job{Action: "backup", ID: token(), State: "Running"}
	retry := Job{Action: "sync", ID: token(), State: "Retrying", UID: 10, RetryAt: now.Add(time.Hour)}
	s := State{Jobs: []Job{running}, Points: []Point{{ID: token()}}}
	if s.enqueue(Job{Action: "scheduled"}, true) != busy {
		t.Fatal("duplicate capture")
	}
	must(t, s.enqueue(retry, true))
	must(t, tenant.save(s))
	running.Stage = "retention"
	must(t, tenant.checkpoint(running))
	s = tenant.view()
	if s.Jobs[0].ID != retry.ID || s.Jobs[1].Stage != "retention" {
		t.Fatal("checkpoint overwrote queued job")
	}
	if s.enqueue(Job{Action: "download", Point: token()}, true) != busy {
		t.Fatal("accepted source during expiry")
	}
	tenant, err = openTenant(r)
	must(t, err)
	s = tenant.view()
	if !s.lastFailed() || s.Jobs[1].State != "Interrupted" || s.Jobs[0].State != "Retrying" {
		t.Fatal(s.Jobs)
	}
	for _, action := range []string{"pauseJob", "priority", "resumeJob", "retryNow", "cancel"} {
		if tenant.request(Request{ID: retry.ID, Action: action}, 11, "Account", now) != denied {
			t.Fatal(action)
		}
	}
	must(t, tenant.request(Request{ID: retry.ID, Action: "cancel"}, 10, "Account", now))
	if tenant.view().active() {
		t.Fatal("retry not cancelled")
	}
	for i := range 4 {
		err := tenant.request(Request{Action: "download", ID: s.Points[0].ID, Path: fmt.Sprintf("homedir/%d", i), Enqueue: true}, 0, "Administrator", now)
		if i < 3 {
			must(t, err)
		} else if err != exportLimit {
			t.Fatal("waiting exports did not count")
		}
	}
}

func TestQueueRetentionAndHistory(t *testing.T) {
	now := time.Now()
	s := State{Notes: map[string]Annotation{"old": {Note: "preserve"}}, Jobs: []Job{
		{ID: "preview", Point: "old", State: "Completed", Action: "previewFiles", Finished: now},
		{ID: "pending", Point: "pending", State: "Queued", Paused: true},
	}}
	notes := s.retentionNotes(now)
	if !notes["old"].Pinned || !notes["pending"].Pinned || s.Notes["old"].Pinned || s.retentionNotes(now.Add(lifetime))["old"].Pinned {
		t.Fatal(notes)
	}
	for i := range 98 {
		s.Jobs = append([]Job{{ID: fmt.Sprint(i), State: "Completed"}}, s.Jobs...)
	}
	must(t, s.enqueue(Job{ID: "apply", Parent: "preview", State: "Queued", Action: "applyFiles"}, true))
	if len(s.Jobs) != 100 || s.jobIndex("preview") < 0 || s.jobIndex("pending") < 0 || s.jobIndex("0") >= 0 {
		t.Fatal("lost reserved history")
	}
	for i := range s.Jobs {
		s.Jobs[i].State = "Running"
	}
	if s.enqueue(Job{Action: "backup"}, true) != busy {
		t.Fatal("evicted active work")
	}
}

func TestQueueBusyPlanAndUserLimit(t *testing.T) {
	now := time.Date(2026, 12, 24, 1, 0, 0, 0, time.UTC)
	s := State{Schedule: "00:00", Jobs: []Job{{ID: token(), Action: "backup", State: "Retrying", UID: 10}},
		Plans: []BackupPlan{{ID: "other", Times: []Trigger{{At: "00:00"}}}}}
	if id, due := s.due(now); !due || id != "other" || s.LastScheduled != "" {
		t.Fatal("busy backup hid an independent schedule")
	}
	if s.enqueue(Job{ID: token(), Action: "copy", UID: 10}, true) != busy {
		t.Fatal("account user filled the waiting queue")
	}
	must(t, s.enqueue(Job{ID: token(), Action: "copy", UID: 11}, true))
}
