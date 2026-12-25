// Package monitor notices late or stuck backups and writes the emails about
// them.
package monitor

import (
	"time"

	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/system"
)

func Enabled(m plan.BackupMonitor) bool {
	return m.GapMinutes > 0 || m.RunMinutes > 0 || m.WaitMinutes > 0
}

type Row struct {
	Clone                                    bool `json:",omitempty"`
	Account, PlanID, Name                    string
	Shared                                   bool
	Monitor                                  plan.BackupMonitor
	LastBackup, Since, Started, Queued, Next time.Time `json:",omitzero"`
	Status                                   string
	Alerts                                   []string `json:",omitempty"`
}
type Incident struct {
	Account, PlanID, Name, Reason string
	Shared                        bool
	Minutes                       int
	Since                         time.Time
	Closed                        time.Time `json:",omitzero"`
	Notified                      string    `json:",omitempty"`
}

type View struct {
	Rows     []Row
	Active   map[string]Incident `json:"-"`
	Critical int
	Checked  time.Time
}

type Target struct {
	Clone   bool
	Version string
	Plan    plan.BackupPlan
	Shared  bool
	Binding string
	Since   time.Time
	Resumed time.Time // The account was suspended in WHM until then.
}

// Schedules follow the local clock. When it goes back an hour, a day has 25
// hours and the backup after it is not late.
func longerDay(p plan.BackupPlan, start, due time.Time) time.Duration {
	extra := 0
	for _, tr := range p.Times {
		if zone, err := tr.Calendar.Location(); err == nil {
			_, before := start.In(zone).Zone()
			_, after := due.In(zone).Zone()
			extra = max(extra, before-after)
		}
	}
	return time.Duration(extra) * time.Second
}

func (v *View) Check(target Target, name string, last time.Time, j job.Job) {
	p := target.Plan
	m := p.Monitor
	row := Row{Clone: target.Clone, Account: name, PlanID: p.ID, Name: p.Name, Shared: target.Shared, Monitor: m, LastBackup: last, Since: target.Since, Status: "Idle"}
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
		if jobID == "" && !v.Checked.Before(due) {
			due = due.Add(longerDay(p, start, due))
		}
		if !v.Checked.Before(due) {
			id := system.ReviewDigest([]any{target.Binding, p.ID, name, reason, jobID, due.UTC()})
			v.Active[id] = Incident{Account: name, PlanID: p.ID, Name: row.Name, Shared: target.Shared, Reason: reason, Minutes: minutes, Since: due}
			row.Alerts = append(row.Alerts, reason)
		} else if row.Next.IsZero() || row.Next.After(due) {
			row.Next = due
		}
	}
	base := last
	if base.IsZero() {
		base = target.Since
	}
	if target.Resumed.After(base) {
		base = target.Resumed
	}
	reason := "missing"
	if target.Clone {
		reason = "missingClone"
	}
	evaluate(reason, base, m.GapMinutes, "")
	if j.Active() {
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
