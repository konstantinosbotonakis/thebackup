package service

import (
	"cmp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"thebackup/internal/hooks"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
)

// Queue history exposes a summary only. Load the account through its usual
// access checks to see any paths, problems, restore details or actions.
type recentJob struct {
	Account, ID, Action, State          string
	PlanName                            string `json:",omitempty"`
	PrepareSwap, Unconfirmed, HookIssue bool   `json:",omitempty"`
	Attempt                             int
	Finished                            time.Time
}
type recentPage struct {
	Hours, Total int
	Next         uint32 `json:",omitempty"`
	Rows         []recentJob
}

func (s *Service) recentJobs(q Request, uid uint32, now time.Time) (Result, error) {
	if uid != 0 {
		return Result{}, refuse.Denied
	}
	if utf8.RuneCountInString(q.Search) > 80 || !slices.Contains([]string{"", "attention", "completed", "cancelled"}, q.Target) {
		return Result{}, refuse.Invalid
	}
	s.activity.mu.Lock()
	hours := s.activity.policy.QueueHours
	s.activity.mu.Unlock()
	cutoff := now.Add(-time.Duration(hours) * time.Hour)
	term := strings.ToLower(strings.TrimSpace(q.Search))
	out := recentPage{Hours: hours}
	type ref struct {
		name  string
		job   *job.Job
		issue bool
	}
	var rows []ref
	for name, t := range s.registry() {
		state := t.view()
		for i := range state.Jobs {
			j := &state.Jobs[i]
			if j.Active() || hooks.AfterPending(*j) || j.Finished.IsZero() || j.Finished.After(now) || hours != 0 && !j.Finished.After(cutoff) {
				continue
			}
			if term != "" && !strings.Contains(name, term) && !strings.Contains(j.ID, term) && !strings.Contains(strings.ToLower(j.PlanName), term) {
				continue
			}
			issue := slices.ContainsFunc(j.Hooks, func(h job.HookReport) bool { return h.Status != "Completed" && h.Status != "Skipped" })
			attention := issue || j.Unconfirmed || j.State != "Cancelled" && j.State != "Completed"
			if q.Target == "attention" && !attention || q.Target == "cancelled" && j.State != "Cancelled" || q.Target == "completed" && j.State != "Completed" {
				continue
			}
			rows = append(rows, ref{name, j, issue})
		}
	}
	slices.SortFunc(rows, func(a, b ref) int {
		return cmp.Or(b.job.Finished.Compare(a.job.Finished), cmp.Compare(a.name, b.name), cmp.Compare(a.job.ID, b.job.ID))
	})
	out.Total = len(rows)
	start := min(int(q.Cursor), len(rows))
	end := min(start+50, len(rows))
	for _, r := range rows[start:end] {
		j := r.job
		out.Rows = append(out.Rows, recentJob{Account: r.name, ID: j.ID, Action: j.Action, State: j.State, PlanName: j.PlanName, PrepareSwap: j.PrepareSwap, Unconfirmed: j.Unconfirmed, HookIssue: r.issue, Attempt: j.Attempt, Finished: j.Finished})
	}
	if end < len(rows) {
		out.Next = uint32(end)
	}
	return Result{RecentJobs: &out}, nil
}
