package storage

import (
	"time"

	"thebackup/internal/plan"
)

// Protection answers the first question on the main page. It holds recorded
// results only. Addresses and job names stay out.
type Protection struct {
	Next   time.Time `json:",omitzero"`
	Old    bool      `json:",omitempty"`
	Copies []CopyAge `json:",omitempty"`
}
type CopyAge struct {
	Label  string    `json:",omitempty"`
	Kind   string    `json:",omitempty"`
	Time   time.Time `json:",omitzero"`
	Behind bool      `json:",omitempty"`
}

// Runs lists the start times around now. The window reaches back far enough
// to hold the last two monthly runs.
func Runs(c plan.Calendar, now time.Time, clock string) []time.Time {
	start, err := time.Parse("15:04", clock)
	if err != nil {
		return nil
	}
	loc, err := c.Location()
	if err != nil {
		return nil
	}
	now = now.In(loc)
	step := 24 * 60
	if c.EveryHours > 0 {
		step = 60 * c.EveryHours
	}
	var out []time.Time
	for off := -63; off <= 32; off++ {
		day := time.Date(now.Year(), now.Month(), now.Day()+off, 12, 0, 0, 0, loc)
		if c.Weekdays != 0 && c.Weekdays&(1<<day.Weekday()) == 0 {
			continue
		}
		last := time.Date(day.Year(), day.Month()+1, 0, 12, 0, 0, 0, loc).Day()
		if c.MonthDay != 0 && day.Day() != min(last, c.MonthDay) {
			continue
		}
		for at := 60*start.Hour() + start.Minute(); at < 24*60; at += step {
			out = append(out, time.Date(day.Year(), day.Month(), day.Day(), at/60, at%60, 0, 0, loc))
		}
	}
	return out
}

// Customers see that further copies exist and how recent they are. The
// provider's labels and storage types stay with the administrator.
func (p *Protection) Redact(role string) {
	for i := range p.Copies {
		p.Copies[i].Label, p.Copies[i].Kind = "", ""
	}
	if role == "Reseller" {
		p.Next, p.Old = time.Time{}, false
	}
}
