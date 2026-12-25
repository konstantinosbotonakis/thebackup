package groups

import (
	"slices"
	"time"

	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/storage"
)

// A shared job counts when it has already backed this account up. That
// avoids running its account filter to draw a page.
func Schedules(s job.State, shared []GroupJob) []plan.Trigger {
	var all []plan.Trigger
	if s.Off {
		return nil
	}
	if s.Schedule != "" {
		all = append(all, plan.Trigger{At: s.Schedule, Calendar: s.Calendar})
	}
	plans := slices.Clone(s.Plans)
	for _, g := range shared {
		if g.Clone == nil && slices.ContainsFunc(s.Points, func(p storage.Point) bool { return p.PlanID == g.Plan.ID }) {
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

func Protection(r storage.Repository, s job.State, shared []GroupJob, now time.Time) *storage.Protection {
	p := &storage.Protection{}
	var newest time.Time
	if len(s.Points) > 0 {
		newest = s.Points[0].Time
	}
	var times []time.Time
	for _, tr := range Schedules(s, shared) {
		times = append(times, storage.Runs(tr.Calendar, now, tr.At)...)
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
		p.Copies = append(p.Copies, storage.CopyAge{Label: cp.Label, Kind: storage.Backend(cp.Repo), Time: at, Behind: newest.After(at)})
	}
	return p
}
