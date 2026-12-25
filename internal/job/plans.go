package job

import (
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

// Coalesce overlapping schedules within a plan. The next worker pass
// picks up any other plans due at the same time. Only save slot markers
// in the same durable state update as the queued job.
func (s *State) Due(now time.Time) (string, bool) {
	if s.Off {
		return "", false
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
		if slices.ContainsFunc(s.Jobs, func(j Job) bool { return j.Active() && j.Capture() && j.PlanID == id }) {
			continue
		}
		if pos == 0 {
			slot := s.Calendar.Slot(now, s.Schedule)
			if slot == "" || s.LastScheduled >= slot {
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
				slot := tr.Calendar.Slot(now, tr.At)
				if slot == "" || tr.Last >= slot {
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
