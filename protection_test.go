package main

import (
	"testing"
	"time"
)

func TestProtection(t *testing.T) {
	at := func(s string) time.Time { v, err := time.Parse(time.RFC3339, s); must(t, err); return v.UTC() }
	athens := Calendar{Zone: "Europe/Athens"}
	now := at("2026-12-24T16:00:00Z")
	key := token()
	r := Repository{Account: Account{Copies: []Replica{{Label: "offsite", Repo: "sftp://u@box/a", KeyID: key}}}}
	for _, c := range []struct {
		name   string
		state  State
		groups []GroupJob
		next   string
		old    bool
		behind bool
	}{
		{"daily and current", State{Schedule: "02:00", Calendar: athens, Points: []Point{{Time: at("2026-12-24T00:00:05Z")}}, Copied: map[string]time.Time{key: at("2026-12-24T00:09:00Z")}}, nil, "2026-12-25T00:00:00Z", false, false},
		{"one run missed", State{Schedule: "02:00", Calendar: athens, Points: []Point{{Time: at("2026-12-23T00:00:05Z")}}}, nil, "2026-12-25T00:00:00Z", false, true},
		{"two runs missed", State{Schedule: "02:00", Calendar: athens, Points: []Point{{Time: at("2026-12-22T00:00:05Z")}}}, nil, "2026-12-25T00:00:00Z", true, true},
		{"no schedule", State{Points: []Point{{Time: at("2026-01-01T00:00:00Z")}}}, nil, "", false, true},
		{"nothing to copy", State{Schedule: "23:30"}, nil, "2026-12-24T23:30:00Z", false, false},
		{"paused job ignored", State{Plans: []BackupPlan{{Disabled: true, Times: []Trigger{{At: "17:00"}}}, {Times: []Trigger{{At: "18:00", Calendar: Calendar{MonthDay: 31}}}}}}, nil, "2026-12-31T18:00:00Z", false, false},
		{"weekdays", State{Schedule: "10:00", Calendar: Calendar{Weekdays: 2}}, nil, "2026-12-28T10:00:00Z", false, false},
		{"several a day", State{Schedule: "02:00", Calendar: Calendar{EveryHours: 6}}, nil, "2026-12-24T20:00:00Z", false, false},
		{"shared job that ran", State{Points: []Point{{Time: now, PlanID: "g1"}}, Copied: map[string]time.Time{key: now}}, []GroupJob{{Plan: BackupPlan{ID: "g1", Times: []Trigger{{At: "19:00"}}}}}, "2026-12-24T19:00:00Z", false, false},
		{"shared job for others", State{Points: []Point{{Time: now}}, Copied: map[string]time.Time{key: now}}, []GroupJob{{Plan: BackupPlan{ID: "g1", Times: []Trigger{{At: "19:00"}}}}}, "", false, false},
	} {
		p := r.protection(c.state, c.groups, now)
		var next time.Time
		if c.next != "" {
			next = at(c.next)
		}
		if !p.Next.Equal(next) || p.Old != c.old || p.Copies[0].Behind != c.behind || p.Copies[0].Kind != "sftp" {
			t.Errorf("%s: %+v", c.name, p)
		}
		p.redact("Reseller")
		if !p.Next.IsZero() || p.Copies[0].Label != "" || p.Copies[0].Kind != "" {
			t.Errorf("%s: reseller sees %+v", c.name, p)
		}
	}
}
