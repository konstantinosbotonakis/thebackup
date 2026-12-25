package service

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// The queue looks at the schedules once a minute. A look must fall into every
// minute of the clock, or a run at 23:59 is left out for the whole day.
func TestEveryMinuteIsSeen(t *testing.T) {
	at := time.Date(2026, 12, 24, 23, 58, 59, 995e6, time.UTC)
	for range 3 {
		next := nextMinute(at)
		if !next.After(at) || next.Sub(at) > time.Minute || next.Second() != 0 {
			t.Fatal("wrong next look", at, next)
		}
		if at.Minute() == 58 && (plan.Calendar{}).Slot(next, "23:59") == "" {
			t.Fatal("the last minute of the day is left out")
		}
		at = next.Add(20 * time.Millisecond)
	}
}

// A clock that is set back by hours must not stop the queue for hours. Only a
// time with a monotonic reading, printed as m=, is safe from that.
func TestNextLookSurvivesClockChange(t *testing.T) {
	if next := nextMinute(time.Now()); !strings.Contains(next.String(), " m=") {
		t.Fatal("the next look depends on the clock of the server", next)
	}
}

func TestMissedWhileServiceWasOff(t *testing.T) {
	file := filepath.Join(t.TempDir(), "seen")
	if !lastSeen(file).IsZero() {
		t.Fatal("a first start looks back")
	}
	stopped := time.Date(2026, 12, 24, 21, 0, 0, 0, time.UTC)
	markSeen(file, stopped)
	markSeen(file, stopped)
	if !lastSeen(file).Equal(stopped) {
		t.Fatal("last look not kept")
	}

	r := storage.Repository{Work: t.TempDir()}
	tenant, err := openTenant(r)
	testkit.Must(t, err)
	other := system.Token()
	testkit.Must(t, tenant.save(job.State{Schedule: "23:30", LastScheduled: "2026-12-23T23:30",
		Plans: []plan.BackupPlan{{ID: other, Scope: plan.CaptureScope{Parts: []string{"mysql"}}, Times: []plan.Trigger{{At: "23:00"}}}}}))
	tenant, err = openTenant(r)
	testkit.Must(t, err)
	tenant.state.Seen = lastSeen(file)

	// The disk is full at first. Nothing owed may get lost.
	back := stopped.Add(4 * time.Hour)
	schedule := Request{Action: "scheduled", Enqueue: true}
	work := tenant.repo.Work
	tenant.repo.Work = filepath.Join(work, "missing")
	if !tenant.due(back) || tenant.request(schedule, 0, "Administrator", back) == nil {
		t.Fatal("run recorded without being saved")
	}
	tenant.repo.Work = work
	for i := range 2 {
		now := back.Add(time.Duration(i) * time.Minute)
		if !tenant.due(now) {
			t.Fatal("missed run forgotten")
		}
		testkit.Must(t, tenant.request(schedule, 0, "Administrator", now))
	}
	if tenant.due(back.Add(2*time.Minute)) || len(tenant.view().Jobs) != 2 {
		t.Fatal("wrong number of runs", len(tenant.view().Jobs))
	}
	data, err := os.ReadFile(filepath.Join(work, "state.json"))
	testkit.Must(t, err)
	var saved map[string]any
	testkit.Must(t, system.ReadJSON(bytes.NewReader(data), &saved))
	if _, ok := saved["Seen"]; ok {
		t.Fatal("the last look belongs to the service, not to the account")
	}
	if tenant.request(schedule, 1050, "Account", back) != refuse.Denied {
		t.Fatal("a customer can start the schedule")
	}
}
