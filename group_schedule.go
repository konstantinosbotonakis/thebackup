package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"slices"
	"time"
)

// A job may combine calendar times with one completion trigger. Version
// checks bind each pending invocation to the two definitions reviewed in WHM.
type afterJob struct {
	PlanID  string
	Minutes int
}

var scheduleInvalid = refuse(http.StatusBadRequest, "Choose an existing preceding job and a delay of up to 366 days. Jobs cannot depend on themselves, even indirectly.")
var scheduleInUse = refuse(http.StatusConflict, "Another job runs after this one. Remove that schedule before deleting the job.")

func validLinks(jobs []GroupJob) bool {
	parents := make(map[string]string, len(jobs))
	for _, g := range jobs {
		if g.After != nil {
			if !digest.MatchString(g.After.PlanID) || g.After.Minutes < 0 || g.After.Minutes > maxMonitorMinutes {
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

type scheduledJob struct {
	PlanID, Version, Name, Status string
	Minutes                       int
	Due                           time.Time `json:",omitzero"`
	RunID                         string    `json:",omitempty"`
}

func (r *groupRun) linkJobs(jobs []GroupJob) {
	if !r.Scheduled {
		return
	}
	for _, g := range jobs {
		if !g.Plan.Disabled && g.After != nil && g.After.PlanID == r.PlanID {
			r.Next = append(r.Next, scheduledJob{PlanID: g.Plan.ID, Version: g.Version, Name: g.Plan.Name, Minutes: g.After.Minutes, Status: "Waiting"})
		}
	}
}
func (r groupRun) successful() bool {
	if !r.Scheduled || r.Phase != "Done" || r.Blocked || slices.ContainsFunc(r.Hooks, func(h hookReport) bool { return h.Status != "Completed" }) {
		return false
	}
	c := r.Counts
	if c.Queued == 0 || c.Queued != c.Matched || c.Unavailable > 0 {
		return false
	}
	return r.Status == "Completed" && c.Completed == c.Queued || r.Status == "Review" && r.Event == "cloneJob" && c.Review == c.Queued
}
func (r *groupRun) finishLinks(now time.Time) {
	if len(r.Next) == 0 {
		return
	}
	if now.Before(r.Finished) {
		now = r.Finished
	}
	r.Next = slices.Clone(r.Next)
	ok := r.successful()
	for i := range r.Next {
		j := &r.Next[i]
		if j.Status != "Waiting" {
			continue
		}
		j.Status = "Skipped"
		if ok {
			j.Status = "Scheduled"
			j.Due = now.UTC().Add(time.Duration(j.Minutes) * time.Minute)
		}
	}
}
func (r groupRun) hasSchedule() bool {
	return slices.ContainsFunc(r.Next, func(j scheduledJob) bool { return j.Status == "Scheduled" })
}
func (r groupRun) validSchedule() bool {
	if r.ParentRun != "" && (!digest.MatchString(r.ParentRun) || r.ParentRun == r.ID || !r.Scheduled) {
		return false
	}
	if len(r.Next) == 0 {
		return true
	}
	if !r.Scheduled {
		return false
	}
	seen := map[string]bool{}
	for _, j := range r.Next {
		if !digest.MatchString(j.PlanID) || !digest.MatchString(j.Version) || seen[j.PlanID] || j.PlanID == r.PlanID || j.Minutes < 0 || j.Minutes > maxMonitorMinutes || j.Name == "" {
			return false
		}
		seen[j.PlanID] = true
		if (j.Status == "Waiting") != (r.Phase != "Done") {
			return false
		}
		switch j.Status {
		case "Waiting", "Skipped":
			if !j.Due.IsZero() || j.RunID != "" {
				return false
			}
		case "Scheduled", "Started", "Changed", "Failed":
			if !r.successful() || j.Due.IsZero() || j.Due.Before(r.Finished.Add(time.Duration(j.Minutes)*time.Minute)) {
				return false
			}
			if j.Status == "Started" && !digest.MatchString(j.RunID) || j.Status != "Started" && j.RunID != "" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// Mark the trigger consumed in the very same write that creates its
// child's admission record. No window for a replay after a service crash.
func markLinkedRun(rows []groupRun, parent, plan, version, status, child string) error {
	i := slices.IndexFunc(rows, func(r groupRun) bool { return r.ID == parent })
	if i < 0 || !rows[i].successful() {
		return groupChanged
	}
	r := &rows[i]
	for k, j := range r.Next {
		if j.PlanID == plan && j.Version == version && j.Status == "Scheduled" {
			r.Next = slices.Clone(r.Next)
			r.Next[k].Status, r.Next[k].RunID = status, child
			return nil
		}
	}
	return groupChanged
}

func (b *runStore) stopLink(parent string, j scheduledJob, status string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	rows := slices.Clone(b.items)
	if err := markLinkedRun(rows, parent, j.PlanID, j.Version, status, ""); err != nil {
		return err
	}
	return b.publish(rows)
}

func (r groupRun) currentParent(jobs []GroupJob) bool {
	g, err := findGroup(jobs, r.PlanID)
	return err == nil && r.matches(g)
}

func (s *Service) dispatchNext(ctx context.Context, r groupRun, j scheduledJob, now time.Time) error {
	jobs := s.groups.snapshot()
	g, err := findGroup(jobs, j.PlanID)
	if err != nil || !r.currentParent(jobs) || g.Plan.Disabled || g.Version != j.Version || g.After == nil || g.After.PlanID != r.PlanID || g.After.Minutes != j.Minutes {
		return groupChanged
	}
	if now.Before(j.Due) {
		return nil
	}
	tenants := s.registry()
	preview, err := matchAccounts(ctx, tenants, g)
	if err != nil {
		return err
	}
	_, err = s.dispatchGroup(ctx, tenants, g, preview, groupStart{slot: reviewDigest([]string{r.ID, j.PlanID}), parent: &r}, now)
	return err
}

// Only the shared scheduler delivers due triggers. A transient enrolment
// lock can be retried until the child owns the receipt.
func (s *Service) followJobs(ctx context.Context, now time.Time) time.Time {
	next := now.Add(time.Minute)
	rows := s.runs.snapshot()
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		if r.Phase != "Done" {
			continue
		}
		for _, j := range r.Next {
			if ctx.Err() != nil {
				return next
			}
			if j.Status != "Scheduled" {
				continue
			}
			err := s.dispatchNext(ctx, r, j, now)
			if err == nil && j.Due.After(now) && j.Due.Before(next) {
				next = j.Due
			}
			if err == nil || ctx.Err() != nil || errors.Is(err, busy) {
				continue
			}
			status := "Failed"
			if errors.Is(err, groupChanged) {
				status = "Changed"
			}
			if e := s.runs.stopLink(r.ID, j, status); e != nil && !errors.Is(e, groupChanged) {
				log.Printf("shared schedule %s: cannot record skipped job", r.ID)
			}
			log.Printf("shared schedule %s: job %s could not start", r.ID, j.PlanID)
		}
	}
	return next
}

type groupStart struct {
	slot   string
	parent *groupRun
}
