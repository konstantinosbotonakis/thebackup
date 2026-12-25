package monitor

import (
	"fmt"
	"testing"
	"time"

	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestMonitorDaily(t *testing.T) {
	at := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	d := Delivery{Revision: system.Token(), Changed: at.Add(-time.Hour), Frequency: "daily", Email: "operator@example.invalid", HourUTC: 9}
	j := Journal{}
	j, n := j.Reserve(d, at)
	if n.Count() != 0 {
		t.Fatal("empty daily message")
	}
	j.Open = map[string]Incident{"job": {Reason: "missing", Since: at.Add(time.Minute)}}
	j, n = j.Reserve(d, at.Add(2*time.Minute))
	if n.Count() != 0 {
		t.Fatal("an empty digest did not consume its slot")
	}
	j, n = j.Reserve(d, at.Add(24*time.Hour))
	if n.Missing != 1 {
		t.Fatal("daily digest missed")
	}
	j, n = j.Reserve(d, at.Add(25*time.Hour))
	if n.Count() != 0 {
		t.Fatal("duplicate digest")
	}
	j, _ = j.Reconcile(View{Checked: at.Add(26 * time.Hour), Active: map[string]Incident{}})
	_, n = j.Reserve(d, at.Add(48*time.Hour))
	if n.Cleared != 1 || n.Count() != 0 {
		t.Fatal("missing recovery summary")
	}
}

func TestMonitorDayBoundaryAndHistoryLimit(t *testing.T) {
	now := time.Date(2026, 12, 24, 17, 0, 0, 0, time.UTC)
	cfg := Delivery{Revision: system.Token(), Changed: now.Add(-time.Hour), Frequency: "daily", Email: "ops@example.invalid", HourUTC: 17}
	j := Journal{Open: map[string]Incident{}}
	for n := range 137 {
		j.Open[fmt.Sprint(n)] = Incident{Reason: "missing", Since: now.Add(-time.Minute)}
	}
	j, first := j.Reserve(cfg, now.Add(-time.Second))
	if first.Count() != 0 {
		t.Fatal("early digest")
	}
	j, _ = j.Reconcile(View{Checked: now, Active: map[string]Incident{}})
	if len(j.Recent) != monitorHistoryLimit {
		t.Fatal("history limit lost")
	}
	j, n := j.Reserve(cfg, now.Add(time.Hour))
	if n.Cleared != 137 || n.Count() != 0 {
		t.Fatal("summary truncated to recent history", n)
	}
	_, n = j.Reserve(cfg, now.Add(8*time.Hour))
	if n.Cleared != 0 || n.Count() != 0 {
		t.Fatal("digest replayed after UTC midnight")
	}
	for _, invalid := range []Delivery{{Frequency: "daily"}, {Frequency: "immediate", Email: "malformed"}, {HourUTC: 24}, {HourUTC: -1}, {Frequency: "unsupported", Email: "ops@example.invalid"}} {
		if invalid.Valid() {
			t.Fatal("invalid notification configuration accepted")
		}
	}
}

func TestMonitorDaylightSaving(t *testing.T) {
	athens, err := time.LoadLocation("Europe/Athens")
	testkit.Must(t, err)
	at := func(month time.Month, day, hour, minute int) time.Time {
		return time.Date(2026, month, day, hour, minute, 0, 0, athens)
	}
	nightly := plan.BackupPlan{Monitor: plan.BackupMonitor{GapMinutes: 24*60 + 30}, Times: []plan.Trigger{{At: "02:00", Calendar: plan.Calendar{Zone: "Europe/Athens"}}}}
	for _, tc := range []struct {
		name        string
		last, check time.Time
		late        bool
	}{
		{"an ordinary day", at(10, 20, 2, 0), at(10, 21, 2, 29), false},
		{"an ordinary late day", at(10, 20, 2, 0), at(10, 21, 2, 30), true},
		{"the day with 25 hours", at(10, 25, 2, 0), at(10, 26, 2, 29), false},
		{"late after 25 hours", at(10, 25, 2, 0), at(10, 26, 2, 30), true},
		{"the day with 23 hours", at(3, 29, 2, 0), at(3, 30, 3, 29), false},
		{"late after 23 hours", at(3, 29, 2, 0), at(3, 30, 3, 30), true},
	} {
		v := View{Checked: tc.check, Active: map[string]Incident{}}
		v.Check(Target{Plan: nightly}, "alice", tc.last, job.Job{})
		if (v.Critical == 1) != tc.late {
			t.Errorf("%s: %+v", tc.name, v.Rows)
		}
	}
}

func TestMonitorAfterWrongClock(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	wrong := now.AddDate(4, 0, 0)
	open := map[string]Incident{"job": {Reason: "missing", Since: now}}
	daily := Delivery{Revision: system.Token(), Changed: wrong, Frequency: "daily", Email: "ops@example.invalid", HourUTC: 9}
	j, n := Journal{Open: open, Daily: monitorDay{Revision: daily.Revision, Slot: wrong}}.Reserve(daily, now)
	if n.Missing != 1 {
		t.Fatal("no daily email until the wrong date")
	}
	if _, n = j.Reserve(daily, now.Add(time.Hour)); n.Count() != 0 {
		t.Fatal("second daily email")
	}
	direct := Delivery{Revision: system.Token(), Frequency: "immediate", Email: "ops@example.invalid"}
	if _, n = (Journal{Open: open, Last: Receipt{Time: wrong, Revision: direct.Revision, Status: "Failed"}}).Reserve(direct, now); n.Missing != 1 {
		t.Fatal("a failed email waits for the wrong date")
	}
}
