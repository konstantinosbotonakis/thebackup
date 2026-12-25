package main

import (
	"log"
	"maps"
	"slices"
	"time"
)

// protection answers the first question on the main page. It holds recorded
// results only. Addresses and job names stay out.
type protection struct {
	Next   time.Time `json:",omitzero"`
	Old    bool      `json:",omitempty"`
	Copies []copyAge `json:",omitempty"`
}
type copyAge struct {
	Label  string    `json:",omitempty"`
	Kind   string    `json:",omitempty"`
	Time   time.Time `json:",omitzero"`
	Behind bool      `json:",omitempty"`
}

// runs lists the start times around now. The window reaches back far enough
// to hold the last two monthly runs.
func (c Calendar) runs(now time.Time, clock string) []time.Time {
	start, err := time.Parse("15:04", clock)
	if err != nil {
		return nil
	}
	loc, err := c.location()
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

// A shared job counts when it has already backed this account up. That
// avoids running its account filter to draw a page.
func (s State) schedules(shared []GroupJob) []Trigger {
	var all []Trigger
	if s.Off {
		return nil
	}
	if s.Schedule != "" {
		all = append(all, Trigger{At: s.Schedule, Calendar: s.Calendar})
	}
	plans := slices.Clone(s.Plans)
	for _, g := range shared {
		if g.Clone == nil && slices.ContainsFunc(s.Points, func(p Point) bool { return p.PlanID == g.Plan.ID }) {
			plans = append(plans, g.Plan)
		}
	}
	for _, p := range plans {
		if !p.Disabled {
			all = append(all, p.Times...)
		}
	}
	return all
}

func (r Repository) protection(s State, shared []GroupJob, now time.Time) *protection {
	p := &protection{}
	var newest time.Time
	if len(s.Points) > 0 {
		newest = s.Points[0].Time
	}
	var times []time.Time
	for _, tr := range s.schedules(shared) {
		times = append(times, tr.Calendar.runs(now, tr.At)...)
	}
	slices.SortFunc(times, time.Time.Compare)
	times = slices.CompactFunc(times, time.Time.Equal)
	next, _ := slices.BinarySearchFunc(times, now, func(a, b time.Time) int {
		if a.After(b) {
			return 1
		}
		return -1
	})
	if next < len(times) {
		p.Next = times[next]
	}
	// One missed run can still be in progress. Two in a row need attention.
	p.Old = next >= 2 && !newest.IsZero() && newest.Before(times[next-2])
	for _, cp := range r.Copies {
		at := s.Copied[cp.KeyID]
		p.Copies = append(p.Copies, copyAge{Label: cp.Label, Kind: backend(cp.Repo), Time: at, Behind: newest.After(at)})
	}
	return p
}

// Customers see that further copies exist and how recent they are. The
// provider's labels and storage types stay with the administrator.
func (p *protection) redact(role string) {
	for i := range p.Copies {
		p.Copies[i].Label, p.Copies[i].Kind = "", ""
	}
	if role == "Reseller" {
		p.Next, p.Old = time.Time{}, false
	}
}

func (t *Tenant) markCopied(keyID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.state
	s.Copied = maps.Clone(s.Copied)
	if s.Copied == nil {
		s.Copied = map[string]time.Time{}
	}
	s.Copied[keyID] = time.Now().UTC()
	if err := t.save(s); err != nil {
		log.Printf("cannot record the copy time: %v", err)
	}
}
