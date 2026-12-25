package service

import (
	"errors"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// Weeks of suspension, with a restart in the middle, end in one backup.
func TestScheduleAfterSuspension(t *testing.T) {
	day := func(d, hour int) time.Time { return time.Date(2026, 12, d, hour, 0, 0, 0, time.UTC) }
	r := storage.Repository{Work: t.TempDir()}
	tenant, err := openTenant(r)
	testkit.Must(t, err)
	weekly := system.Token()
	testkit.Must(t, tenant.save(job.State{Schedule: "23:30", LastScheduled: "2026-12-01T23:30", Plans: []plan.BackupPlan{{ID: weekly, Scope: plan.CaptureScope{Parts: []string{"home"}}, Times: []plan.Trigger{{At: "02:00", Calendar: plan.Calendar{Weekdays: 1}, Last: "2026-11-29T02:00"}}}}}))
	suspended := day(2, 12)
	tenant.state.Seen = day(2, 11)
	tenant.note(true, suspended, day(2, 12))
	if tenant.due(day(2, 13)) || !tenant.due(day(3, 0)) {
		t.Fatal("wrong look on the first day")
	}
	// The service starts again on the tenth day, after the weekly run time.
	tenant, err = openTenant(r)
	testkit.Must(t, err)
	tenant.state.Seen = day(10, 8)
	tenant.note(true, suspended, day(10, 8))
	active := day(16, 9)
	tenant.note(false, time.Time{}, active)
	if !tenant.resumedAt().Equal(active) {
		t.Fatal("return not noticed")
	}
	for range 2 {
		if !tenant.due(active) {
			t.Fatal("missed run forgotten")
		}
		testkit.Must(t, tenant.request(Request{Action: "scheduled", Enqueue: true}, 0, "Administrator", active))
	}
	if s := tenant.view(); tenant.due(active) || len(s.Jobs) != 2 || s.LastScheduled != "2026-12-15T23:30" || s.Plans[0].Times[0].Last != "2026-12-13T02:00" {
		t.Fatal("not exactly one run for each job", len(s.Jobs), s.LastScheduled)
	}
}

// WHM suspends an account while its nightly backup waits or runs.
func TestSuspendedInTheQueue(t *testing.T) {
	now := time.Date(2026, 12, 24, 2, 10, 0, 0, time.UTC)
	for _, id := range []string{"", system.Token()} {
		tenant, err := openTenant(storage.Repository{Work: t.TempDir()})
		testkit.Must(t, err)
		s := job.State{AlertEmail: "ops@example.test"}
		if id == "" {
			s.Schedule = "02:00"
		} else {
			s.Plans = []plan.BackupPlan{{ID: id, Scope: plan.CaptureScope{Parts: []string{"home"}}, Times: []plan.Trigger{{At: "02:00"}, {At: "14:00"}}}}
		}
		testkit.Must(t, tenant.save(s))
		testkit.Must(t, tenant.request(Request{Action: "scheduled", Enqueue: true}, 0, "Administrator", now))
		run, err := tenant.claim(t.Context(), tenant.view().Jobs[0].ID, now)
		testkit.Must(t, err)
		if run == nil || tenant.due(now) {
			t.Fatal("not started")
		}
		j := tenant.view().Jobs[0]
		tenant.finish(t.Context(), t.Context(), j, nil, errors.Join(account.Suspended))
		s = tenant.view()
		if got := s.Jobs[0]; got.State != "Cancelled" || got.Problem != account.Suspended.Error() || lastFailed(s) || !s.LastAlert.IsZero() {
			t.Fatal("a suspended account raises an alarm", got.State, got.Problem)
		}
		if !tenant.due(now) {
			t.Fatal("this run is not made up")
		}
	}
	// Somebody who starts a backup by hand gets the reason.
	j := job.Job{Action: "backup", State: "Running", Stage: "capture", Attempt: 1, RetryLimit: 3, DelaySeconds: 60}
	outcome(&j, now, nil, account.Suspended)
	if j.State != "Failed" || j.Problem != account.Suspended.Error() {
		t.Fatal(j.State, j.Problem)
	}
}

// The age of the last backup counts from the day the account is active again.
func TestAlarmsAfterSuspension(t *testing.T) {
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	tenant := &Tenant{repo: storage.Repository{Account: account.Account{Directory: "/srv/reports", ID: system.Token()}}}
	tenant.state = job.State{Monitor: plan.BackupMonitor{GapMinutes: 60}, MonitorSince: now.AddDate(0, 0, -90), QueuePolicy: plan.QueuePolicy{StaleHours: 1}, Points: []storage.Point{{Time: now.AddDate(0, 0, -30)}}}
	tenants := map[string]*Tenant{"reports": tenant}
	alarms := func(now time.Time) (int, int) {
		return monitorJobs(tenants, nil, now).Critical, len(queueWarnings(tenants, now))
	}
	if a, b := alarms(now); a != 1 || b != 1 {
		t.Fatal("no alarm for an old backup", a, b)
	}
	tenant.note(true, time.Time{}, now)
	tenant.note(false, time.Time{}, now)
	if a, b := alarms(now.Add(time.Minute)); a != 0 || b != 0 {
		t.Fatal("alarm before the missed backup could run", a, b)
	}
	if a, b := alarms(now.Add(2 * time.Hour)); a != 1 || b != 1 {
		t.Fatal("no alarm although backups stay away", a, b)
	}
}
