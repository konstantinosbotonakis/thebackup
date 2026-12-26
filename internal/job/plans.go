package job

import (
	"cmp"
	"slices"
	"time"

	"thebackup/internal/plan"
	"thebackup/internal/refuse"
)

func (s State) Plan(id string) (plan.BackupPlan, error) {
	if id == "" {
		return plan.BackupPlan{LockDays: s.LockDays, Scope: plan.CaptureScope{Format: s.Format}, Retention: s.Retention, Monitor: s.Monitor, MonitorSince: s.MonitorSince}, nil
	}
	for _, p := range s.Plans {
		if p.ID == id {
			return p, nil
		}
	}
	return plan.BackupPlan{}, refuse.Missing
}

// slot is the run that a schedule still owes, or empty. A last run in the
// future comes from a clock that ran ahead. It must not stop the schedule until
// then.
func (s *State) slot(c plan.Calendar, now time.Time, clock, last string) string {
	slot := cmp.Or(c.Slot(now, clock), c.Missed(s.Seen, now, clock))
	if last == slot || last > slot && !c.Ahead(last, now) {
		return ""
	}
	return slot
}

// Owe gives back the run times of a job that was in the queue and could not
// start. The next look at the schedules finds the newest of them again.
func (s *State) Owe(id string) {
	if id == "" {
		s.LastScheduled = ""
		return
	}
	i := slices.IndexFunc(s.Plans, func(p plan.BackupPlan) bool { return p.ID == id })
	if i < 0 {
		return
	}
	s.Plans = slices.Clone(s.Plans)
	s.Plans[i].Times = slices.Clone(s.Plans[i].Times)
	for k := range s.Plans[i].Times {
		s.Plans[i].Times[k].Last = ""
	}
}

// Coalesce overlapping schedules within a plan. The next worker pass
// picks up any other plans due at the same time. Only save slot markers
// in the same durable state update as the queued job.
func (s *State) Due(now time.Time) (string, bool) {
	if s.Off {
		return "", false
	}
	taken := map[string]bool{}
	for i := range s.Jobs {
		// A job is large and most are history. Do not copy them.
		j := &s.Jobs[i]
		switch j.State {
		case "Queued", "Retrying", "Running":
			if j.Capture() {
				taken[j.PlanID] = true
			}
		}
	}
	// Rotate after admission so an hourly job that runs for over an hour
	// cannot monopolise an account with several due schedules.
	start := slices.IndexFunc(s.Plans, func(p plan.BackupPlan) bool { return p.ID == s.NextSchedule }) + 1
	for step := 0; step <= len(s.Plans); step++ {
		pos := (start + step) % (len(s.Plans) + 1)
		id := ""
		if pos > 0 {
			id = s.Plans[pos-1].ID
		}
		if taken[id] {
			continue
		}
		if pos == 0 {
			slot := s.slot(s.Calendar, now, s.Schedule, s.LastScheduled)
			if slot == "" {
				continue
			}
			s.LastScheduled = slot
		} else {
			p := s.Plans[pos-1]
			if p.Disabled {
				continue
			}
			due := false
			for k, tr := range p.Times {
				slot := s.slot(tr.Calendar, now, tr.At, tr.Last)
				if slot == "" {
					continue
				}
				if !due {
					p.Times = slices.Clone(p.Times)
					due = true
				}
				p.Times[k].Last = slot
			}
			if !due {
				continue
			}
			s.Plans = slices.Clone(s.Plans)
			s.Plans[pos-1] = p
		}
		s.NextSchedule = ""
		if pos < len(s.Plans) {
			s.NextSchedule = s.Plans[pos].ID
		}
		return id, true
	}
	return "", false
}
