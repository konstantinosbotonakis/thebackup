package groups

import (
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestProtection(t *testing.T) {
	at := func(s string) time.Time { v, err := time.Parse(time.RFC3339, s); testkit.Must(t, err); return v.UTC() }
	athens := plan.Calendar{Zone: "Europe/Athens"}
	now := at("2026-12-24T16:00:00Z")
	key := system.Token()
	r := storage.Repository{Account: account.Account{Copies: []account.Replica{{Label: "offsite", Repo: "sftp://u@box/a", KeyID: key}}}}
	for _, c := range []struct {
		name   string
		state  job.State
		groups []GroupJob
		next   string
		old    bool
		behind bool
	}{
		{"daily and current", job.State{Schedule: "02:00", Calendar: athens, Points: []storage.Point{{Time: at("2026-12-24T00:00:05Z")}}, Copied: map[string]time.Time{key: at("2026-12-24T00:09:00Z")}}, nil, "2026-12-25T00:00:00Z", false, false},
		{"one run missed", job.State{Schedule: "02:00", Calendar: athens, Points: []storage.Point{{Time: at("2026-12-23T00:00:05Z")}}}, nil, "2026-12-25T00:00:00Z", false, true},
		{"two runs missed", job.State{Schedule: "02:00", Calendar: athens, Points: []storage.Point{{Time: at("2026-12-22T00:00:05Z")}}}, nil, "2026-12-25T00:00:00Z", true, true},
		{"no schedule", job.State{Points: []storage.Point{{Time: at("2026-01-01T00:00:00Z")}}}, nil, "", false, true},
		{"nothing to copy", job.State{Schedule: "23:30"}, nil, "2026-12-24T23:30:00Z", false, false},
		{"paused job ignored", job.State{Plans: []plan.BackupPlan{{Disabled: true, Times: []plan.Trigger{{At: "17:00"}}}, {Times: []plan.Trigger{{At: "18:00", Calendar: plan.Calendar{MonthDay: 31}}}}}}, nil, "2026-12-31T18:00:00Z", false, false},
		{"weekdays", job.State{Schedule: "10:00", Calendar: plan.Calendar{Weekdays: 2}}, nil, "2026-12-28T10:00:00Z", false, false},
		{"several a day", job.State{Schedule: "02:00", Calendar: plan.Calendar{EveryHours: 6}}, nil, "2026-12-24T20:00:00Z", false, false},
		{"shared job that ran", job.State{Points: []storage.Point{{Time: now, PlanID: "g1"}}, Copied: map[string]time.Time{key: now}}, []GroupJob{{Plan: plan.BackupPlan{ID: "g1", Times: []plan.Trigger{{At: "19:00"}}}}}, "2026-12-24T19:00:00Z", false, false},
		{"shared job for others", job.State{Points: []storage.Point{{Time: now}}, Copied: map[string]time.Time{key: now}}, []GroupJob{{Plan: plan.BackupPlan{ID: "g1", Times: []plan.Trigger{{At: "19:00"}}}}}, "", false, false},
	} {
		p := Protection(r, c.state, c.groups, now)
		var next time.Time
		if c.next != "" {
			next = at(c.next)
		}
		if !p.Next.Equal(next) || p.Old != c.old || p.Copies[0].Behind != c.behind || p.Copies[0].Kind != "sftp" {
			t.Errorf("%s: %+v", c.name, p)
		}
		p.Redact("Reseller")
		if !p.Next.IsZero() || p.Copies[0].Label != "" || p.Copies[0].Kind != "" {
			t.Errorf("%s: reseller sees %+v", c.name, p)
		}
	}
}
