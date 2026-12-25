package main

import (
	"cmp"
	"net/http"
	"slices"
	"time"
)

const defaultAttemptMinutes = 12 * 60
const maxMonitorMinutes = 366 * 24 * 60

var invalidMonitor = refuse(http.StatusBadRequest, "Use whole minutes up to 366 days. The running alert must be earlier than the backup time limit.")

type backupMonitor struct {
	GapMinutes, RunMinutes, WaitMinutes, LimitMinutes int
}

func (m backupMonitor) limit() int {
	if m.LimitMinutes > 0 {
		return m.LimitMinutes
	}
	return defaultAttemptMinutes
}
func (m backupMonitor) enabled() bool {
	return m.GapMinutes > 0 || m.RunMinutes > 0 || m.WaitMinutes > 0
}
func (m backupMonitor) valid() bool {
	for _, v := range []int{m.GapMinutes, m.RunMinutes, m.WaitMinutes, m.LimitMinutes} {
		if v < 0 || v > maxMonitorMinutes {
			return false
		}
	}
	return m.RunMinutes < m.limit()
}

func monitorStart(old, current backupMonitor, since, now time.Time) time.Time {
	if current.GapMinutes == 0 {
		return time.Time{}
	}
	if old.GapMinutes > 0 && !since.IsZero() {
		return since
	}
	return now.UTC()
}

type monitoredMember struct {
	Account, Binding string
	Since            time.Time
}

// A group monitor follows the last evaluated membership. It never needs
// to call panel APIs or re-run expensive quota filters to render the queue.
func monitorMembers(g GroupJob, tenants map[string]*Tenant, preview groupPreview, now time.Time) []monitoredMember {
	if !g.Plan.Monitor.enabled() {
		return nil
	}
	previous := map[string]monitoredMember{}
	if g.Report != nil {
		for _, m := range g.Report.Members {
			previous[m.Account] = m
		}
	}
	var out []monitoredMember
	for _, member := range preview.Members {
		binding := ""
		if t := tenants[member.Name]; t != nil {
			binding = t.repo.ID
		}
		m, ok := previous[member.Name]
		if !ok || m.Binding != binding {
			m = monitoredMember{member.Name, binding, now.UTC()}
		}
		out = append(out, m)
	}
	return out
}

type monitorRow struct {
	Clone                                    bool `json:",omitempty"`
	Account, PlanID, Name                    string
	Shared                                   bool
	Monitor                                  backupMonitor
	LastBackup, Since, Started, Queued, Next time.Time `json:",omitzero"`
	Status                                   string
	Alerts                                   []string `json:",omitempty"`
}
type monitorIncident struct {
	Account, PlanID, Name, Reason string
	Shared                        bool
	Minutes                       int
	Since                         time.Time
	Closed                        time.Time `json:",omitzero"`
	Notified                      string    `json:",omitempty"`
}

type monitorView struct {
	Rows     []monitorRow
	active   map[string]monitorIncident
	Critical int
	Checked  time.Time
}

type monitorTarget struct {
	clone   bool
	version string
	plan    BackupPlan
	shared  bool
	binding string
	since   time.Time
}

func (v *monitorView) check(target monitorTarget, name string, last time.Time, j Job) {
	p := target.plan
	m := p.Monitor
	row := monitorRow{Clone: target.clone, Account: name, PlanID: p.ID, Name: p.Name, Shared: target.shared, Monitor: m, LastBackup: last, Since: target.since, Status: "Idle"}
	if row.Name == "" {
		row.Name = "Default backup"
	}
	if name == "" {
		row.Status = "No matching accounts"
	}
	// An attempt, another plan, or an archive with a missing payload
	// cannot reset the clock. A usable matching primary point can.
	evaluate := func(reason string, start time.Time, minutes int, jobID string) {
		if minutes == 0 || start.IsZero() {
			return
		}
		due := start.Add(time.Duration(minutes) * time.Minute)
		if !v.Checked.Before(due) {
			id := reviewDigest([]any{target.binding, p.ID, name, reason, jobID, due.UTC()})
			v.active[id] = monitorIncident{Account: name, PlanID: p.ID, Name: row.Name, Shared: target.shared, Reason: reason, Minutes: minutes, Since: due}
			row.Alerts = append(row.Alerts, reason)
		} else if row.Next.IsZero() || row.Next.After(due) {
			row.Next = due
		}
	}
	base := last
	if base.IsZero() {
		base = target.since
	}
	reason := "missing"
	if target.clone {
		reason = "missingClone"
	}
	evaluate(reason, base, m.GapMinutes, "")
	if j.active() {
		row.Status = j.State
		if j.State == "Running" {
			row.Started = j.Started
			evaluate("running", j.Started, m.RunMinutes, j.ID)
		} else if j.State == "Queued" || j.State == "Retrying" && !v.Checked.Before(j.RetryAt) {
			row.Queued = j.Created
			if j.State == "Retrying" {
				row.Queued = j.RetryAt
			}
			if j.Paused {
				row.Status = "Paused"
			}
			evaluate("waiting", row.Queued, m.WaitMinutes, j.ID)
		}
	}
	if len(row.Alerts) > 0 {
		v.Critical++
	}
	v.Rows = append(v.Rows, row)
}

func monitorJobs(tenants map[string]*Tenant, groups []GroupJob, now time.Time) monitorView {
	v := monitorView{Checked: now.UTC(), active: map[string]monitorIncident{}}
	shared := map[string][]monitorTarget{}
	for _, g := range groups {
		if g.Plan.Disabled || !g.Plan.Monitor.enabled() {
			continue
		}
		target := monitorTarget{clone: g.Clone != nil, version: g.Version, plan: g.Plan, shared: true, since: g.Plan.MonitorSince}
		if g.Report == nil || len(g.Report.Members) == 0 {
			v.check(target, "", time.Time{}, Job{})
			if g.Report == nil {
				v.Rows[len(v.Rows)-1].Status = "Awaiting first run"
			}
			continue
		}
		for _, m := range g.Report.Members {
			target.binding, target.since = m.Binding, m.Since
			if t := tenants[m.Account]; t != nil && t.repo.ID == m.Binding {
				shared[m.Account] = append(shared[m.Account], target)
			} else {
				// An enrolment failure or changed identity cannot borrow a new
				// account's backup history.
				v.check(target, m.Account, time.Time{}, Job{})
			}
		}
	}
	for name, t := range tenants {
		if t.repo.Held != nil || t.repo.missingAccount() {
			continue
		}
		state := t.view()
		if state.Off {
			continue
		}
		targets := shared[name]
		if state.Monitor.enabled() {
			targets = append(targets, monitorTarget{plan: BackupPlan{Monitor: state.Monitor}, binding: t.repo.ID, since: state.MonitorSince})
		}
		for _, plan := range state.Plans {
			if !plan.Disabled && plan.Monitor.enabled() {
				targets = append(targets, monitorTarget{plan: plan, binding: t.repo.ID, since: plan.MonitorSince})
			}
		}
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
		active := make(map[string]Job)
		for _, j := range state.Jobs {
			if j.usesBackupWorker() && j.active() {
				active[j.PlanID] = j
			}
		}
		for _, target := range targets {
			last := latest[target.plan.ID]
			if target.clone {
				last = time.Time{}
				if stamp := state.LastClone[target.plan.ID]; stamp.Version == target.version && !stamp.Time.After(now) {
					last = stamp.Time
				}
			}
			v.check(target, name, last, active[target.plan.ID])
		}
	}
	slices.SortFunc(v.Rows, func(a, b monitorRow) int {
		return cmp.Or(cmp.Compare(len(b.Alerts), len(a.Alerts)), cmp.Compare(a.Account, b.Account), cmp.Compare(a.Name, b.Name), cmp.Compare(a.PlanID, b.PlanID))
	})
	return v
}

func (s *Service) monitorView(now time.Time) monitorView {
	return monitorJobs(s.registry(), s.groups.snapshot(), now)
}
