package service

import (
	"cmp"
	"slices"
	"time"

	"thebackup/internal/groups"
	"thebackup/internal/job"
	"thebackup/internal/monitor"
	"thebackup/internal/plan"
)

// A group monitor follows the last evaluated membership. It never needs
// to call panel APIs or re-run expensive quota filters to render the queue.
func monitorMembers(g groups.GroupJob, tenants map[string]*Tenant, preview groups.Preview, now time.Time) []groups.MonitoredMember {
	if !monitor.Enabled(g.Plan.Monitor) {
		return nil
	}
	previous := map[string]groups.MonitoredMember{}
	if g.Report != nil {
		for _, m := range g.Report.Members {
			previous[m.Account] = m
		}
	}
	var out []groups.MonitoredMember
	for _, member := range preview.Members {
		binding := ""
		if t := tenants[member.Name]; t != nil {
			binding = t.repo.ID
		}
		m, ok := previous[member.Name]
		if !ok || m.Binding != binding {
			m = groups.MonitoredMember{Account: member.Name, Binding: binding, Since: now.UTC()}
		}
		out = append(out, m)
	}
	// cPanel did not answer for these, so their backup did not run. That is no
	// reason to stop watching them.
	for _, name := range preview.Unavailable {
		if m, ok := previous[name]; ok {
			out = append(out, m)
		}
	}
	return out
}

func monitorJobs(tenants map[string]*Tenant, groups []groups.GroupJob, now time.Time) monitor.View {
	v := monitor.View{Checked: now.UTC(), Active: map[string]monitor.Incident{}}
	shared := map[string][]monitor.Target{}
	for _, g := range groups {
		if g.Plan.Disabled || !monitor.Enabled(g.Plan.Monitor) {
			continue
		}
		target := monitor.Target{Clone: g.Clone != nil, Version: g.Version, Plan: g.Plan, Shared: true, Since: g.Plan.MonitorSince}
		if g.Report == nil || len(g.Report.Members) == 0 {
			v.Check(target, "", time.Time{}, job.Job{})
			if g.Report == nil {
				v.Rows[len(v.Rows)-1].Status = "Awaiting first run"
			}
			continue
		}
		for _, m := range g.Report.Members {
			target.Binding, target.Since = m.Binding, m.Since
			if t := tenants[m.Account]; t != nil && t.repo.ID == m.Binding {
				shared[m.Account] = append(shared[m.Account], target)
			} else if t != nil || m.Binding == "" || configured(m.Account) {
				// An enrolment failure or changed identity cannot borrow a new
				// account's backup history. An account that was removed together
				// with its backups is nothing to warn about.
				v.Check(target, m.Account, time.Time{}, job.Job{})
			}
		}
	}
	for name, t := range tenants {
		if t.repo.Held != nil || t.repo.MissingAccount() {
			continue
		}
		state := t.view()
		if state.Off {
			continue
		}
		var own []monitor.Target
		if monitor.Enabled(state.Monitor) {
			own = append(own, monitor.Target{Plan: plan.BackupPlan{Monitor: state.Monitor, Times: []plan.Trigger{{Calendar: state.Calendar}}}, Binding: t.repo.ID, Since: state.MonitorSince})
		}
		for _, plan := range state.Plans {
			if !plan.Disabled && monitor.Enabled(plan.Monitor) {
				own = append(own, monitor.Target{Plan: plan, Binding: t.repo.ID, Since: plan.MonitorSince})
			}
		}
		if len(own) > 0 && t.suspended(now) {
			own = nil
		}
		for i := range own {
			own[i].Resumed = t.resumedAt()
		}
		targets := append(shared[name], own...)
		if len(targets) == 0 {
			continue
		}
		latest := make(map[string]time.Time, len(targets))
		for _, pt := range state.Points {
			if pt.Archive != nil && pt.Archive.Snapshot == "" || pt.PlanID == "" && pt.Partial || pt.Time.After(now) {
				continue
			}
			if pt.Time.After(latest[pt.PlanID]) {
				latest[pt.PlanID] = pt.Time
			}
		}
		active := make(map[string]job.Job)
		for i := range state.Jobs {
			if j := &state.Jobs[i]; busy(j) && j.Active() && j.UsesBackupWorker() {
				active[j.PlanID] = *j
			}
		}
		for _, target := range targets {
			last := latest[target.Plan.ID]
			if target.Clone {
				last = time.Time{}
				if stamp := state.LastClone[target.Plan.ID]; stamp.Version == target.Version && !stamp.Time.After(now) {
					last = stamp.Time
				}
			}
			v.Check(target, name, last, active[target.Plan.ID])
		}
	}
	slices.SortFunc(v.Rows, func(a, b monitor.Row) int {
		return cmp.Or(cmp.Compare(len(b.Alerts), len(a.Alerts)), cmp.Compare(a.Account, b.Account), cmp.Compare(a.Name, b.Name), cmp.Compare(a.PlanID, b.PlanID))
	})
	return v
}

func (s *Service) monitorView(now time.Time) monitor.View {
	return monitorJobs(s.registry(), s.groups.snapshot(), now)
}
