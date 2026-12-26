// Package groups describes jobs that are shared by many accounts, and the
// filters that choose them.
package groups

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

type CloneSpec struct {
	Peer, Version    string
	Refresh, Suspend bool
	Owner, Package   string
	Skip             []string
}

var clonePackageName = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$")

func ValidCloneDefaults(owner, pkg string) bool {
	return (owner == "" || system.Username.MatchString(owner)) && (pkg == "" || clonePackageName.MatchString(pkg))
}
func (c CloneSpec) SkipArgs(item string) bool { return slices.Contains(c.Skip, item) }
func (g GroupJob) ValidClone() bool {
	c := g.Clone
	if c == nil {
		return true
	}
	p := g.Plan
	if !CloneLabel.MatchString(c.Peer) || !system.Digest.MatchString(c.Version) || !ValidCloneDefaults(c.Owner, c.Package) ||
		p.Retention != (plan.Retention{}) || p.LockDays != 0 || p.Scope.Format != "" || p.Scope.ExcludeJunk ||
		!slices.Equal(p.Scope.Parts, []string{"account"}) || len(p.Scope.Include) > 0 || p.Scope.FilteredDB() || len(p.Scope.Exclude) > 256 {
		return false
	}
	for _, rule := range p.Scope.Exclude {
		if strings.Contains(strings.TrimPrefix(rule, "**/"), "**") {
			return false
		}
	}
	for i, s := range c.Skip {
		if !slices.Contains([]string{"home", "mysql", "postgres", "mail", "mailconfig", "ftp", "cron", "dns", "ssl"}, s) || slices.Contains(c.Skip[:i], s) {
			return false
		}
	}
	return !c.SkipArgs("mailconfig") || c.SkipArgs("mail")
}

var CloneLabel = regexp.MustCompile("^[a-z][a-z0-9_-]{0,31}$")

var (
	CloneChanged = refuse.New(http.StatusConflict, "The clone destination or account identity changed. Review the pairing and account selection.")
	CloneInvalid = refuse.New(http.StatusBadRequest, "Select a paired server and check the clone contents, account filters and destination options.")
)

type RunCounts struct {
	Matched, Queued, Unavailable                               int
	Completed, Review, Partial, Failed, Cancelled, Interrupted int
	Attempts                                                   int
}

type RunDefinition struct {
	Name         string
	Parts        []string
	Format       string
	Destinations []string `json:",omitempty"`
}

// A job may combine calendar times with one completion trigger. Version
// checks bind each pending invocation to the two definitions reviewed in WHM.
type AfterJob struct {
	PlanID  string
	Minutes int
}

var ScheduleInvalid = refuse.New(http.StatusBadRequest, "Choose an existing preceding job and a delay of up to 366 days. Jobs cannot depend on themselves, even indirectly.")

func validLinks(jobs []GroupJob) bool {
	parents := make(map[string]string, len(jobs))
	for _, g := range jobs {
		if g.After != nil {
			if !system.Digest.MatchString(g.After.PlanID) || g.After.Minutes < 0 || g.After.Minutes > plan.MaxMonitorMinutes {
				return false
			}
			parents[g.Plan.ID] = g.After.PlanID
		} else {
			parents[g.Plan.ID] = ""
		}
	}
	// Visiting a node twice in one walk means a cycle. Finished paths
	// already reached a job with no predecessor.
	visited := map[string]string{}
	for id := range parents {
		for next := id; next != ""; next = parents[next] {
			if _, exists := parents[next]; !exists || visited[next] == id {
				return false
			}
			if visited[next] != "" {
				break
			}
			visited[next] = id
		}
	}
	return true
}

const groupsFile = "account-groups"

type GroupJob struct {
	After          *AfterJob  `json:",omitempty"`
	Clone          *CloneSpec `json:",omitempty"`
	Enrol, Profile string     `json:",omitempty"`
	Version        string
	Plan           plan.BackupPlan
	Filter         GroupFilter
	Report         *GroupReport `json:",omitempty"`
}

type GroupReport struct {
	RunID             string            `json:",omitempty"`
	Members           []MonitoredMember `json:",omitempty"`
	Enrolled          []string          `json:",omitempty"`
	Time              time.Time
	Matched, Queued   int
	Unavailable, Busy []string
}

type Preview struct {
	NewAccounts map[string]account.Identity `json:"-"`
	Members     []Member
	Unavailable []string
	Approval    string
}

func FindGroup(jobs []GroupJob, id string) (GroupJob, error) {
	for _, g := range jobs {
		if g.Plan.ID == id {
			return g, nil
		}
	}
	return GroupJob{}, refuse.Missing
}

func ChangeGroup(jobs []GroupJob, g GroupJob, remove bool, library ...SavedFilter) ([]GroupJob, error) {
	var plans []plan.BackupPlan
	for _, item := range jobs {
		plans = append(plans, item.Plan)
	}
	idx := slices.IndexFunc(jobs, func(item GroupJob) bool { return item.Plan.ID == g.Plan.ID })
	if g.Plan.ID != "" && (idx < 0 || jobs[idx].Version != g.Version) {
		return nil, refuse.GroupChanged
	}
	if remove {
		if idx < 0 {
			return nil, refuse.Invalid
		}
		for _, item := range jobs {
			if item.After != nil && item.After.PlanID == g.Plan.ID {
				return nil, plan.ScheduleInUse
			}
		}
		return slices.Delete(slices.Clone(jobs), idx, idx+1), nil
	}
	if !g.ValidClone() || idx >= 0 && (g.Clone == nil) != (jobs[idx].Clone == nil) {
		return nil, CloneInvalid
	}
	if err := g.Filter.Bind(library); err != nil {
		return nil, err
	}
	plans, err := plan.ChangePlan(plans, g.Plan, false)
	if err != nil {
		return nil, err
	}
	g.Version, g.Report = system.Token(), nil
	jobs = slices.Clone(jobs)
	if idx < 0 {
		g.Plan = plans[len(plans)-1]
		jobs = append(jobs, g)
	} else {
		g.Plan = plans[idx]
		if !g.Plan.Disabled {
			// The accounts of the last run went with its report. Until the next
			// run the clock counts from here, or all of them would look late.
			g.Plan.MonitorSince = plan.MonitorStart(plan.BackupMonitor{}, g.Plan.Monitor, time.Time{}, time.Now())
		}
		jobs[idx] = g
	}
	if !validLinks(jobs) {
		return nil, ScheduleInvalid
	}
	return jobs, nil
}

type MatchState uint8

const (
	noMatch MatchState = iota
	Matched
	Unknown
)

type AccountCheck struct {
	Member  Member
	Results []MatchState
}

// Database names on group jobs are suffixes. Resolve them against the
// current target's own prefix, then use the normal account ownership check.
func BindGroupDatabases(ctx context.Context, a account.Account, p plan.BackupPlan) (plan.BackupPlan, error) {
	p.Scope.MySQL, p.Scope.Postgres = p.Scope.MySQL.Normalized(), p.Scope.Postgres.Normalized()
	for _, e := range plan.DatabaseEngines {
		f := p.Scope.Filter(e)
		if f == nil || len(f.Names) == 0 {
			continue
		}
		prefix, err := a.DatabasePrefix(ctx, e)
		if err != nil {
			return p, err
		}
		for i, v := range f.Names {
			f.Names[i] = prefix + v
		}
	}
	return p, nil
}

type MonitoredMember struct {
	Account, Binding string
	Since            time.Time
}
