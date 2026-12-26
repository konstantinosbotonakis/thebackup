package hooks

import (
	"context"
	"slices"
	"time"

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func Event(j job.Job) string {
	switch {
	case j.Capture():
		return "backup"
	case access.Restore(j):
		return "restore"
	}
	switch j.Action {
	case "download", "downloadArchive", "downloadDatabase":
		return "download"
	case "backupJob", "cloneJob", "clone", "check", "index", "sync", "compact":
		return j.Action
	}
	return ""
}

func (h Definition) Matches(r storage.Repository, j job.Job) bool {
	if h.Disabled || h.Event != Event(j) || h.Account != "" && (h.Account != r.Name || h.Binding != r.ID) {
		return false
	}
	return h.PlanID == "" || h.PlanID == "default" && j.PlanID == "" || h.PlanID == j.PlanID
}

func (b Book) SelectHooks(r storage.Repository, j *job.Job) bool {
	var added []job.HookReport
	for _, phase := range []string{"before", "after"} {
		for _, h := range b.Items {
			if h.When == phase && h.Matches(r, *j) {
				added = append(added, job.HookReport{Name: h.Name, When: phase, Version: system.ReviewDigest(h), Attempt: j.Attempt, Status: "Waiting"})
			}
		}
	}
	if len(added) == 0 {
		return false
	}
	j.Hooks = append(slices.Clone(j.Hooks), added...)
	return true
}

func AfterPending(j job.Job) bool {
	return j.State != "Running" && slices.ContainsFunc(j.Hooks, func(h job.HookReport) bool {
		return h.When == "after" && (h.Status == "Waiting" || h.Status == "Running")
	})
}

func (b Book) lookup(version string) (Definition, bool) {
	for _, h := range b.Items {
		if !h.Disabled && system.ReviewDigest(h) == version {
			return h, true
		}
	}
	return Definition{}, false
}

// The definition approved at the start of this attempt must still be
// enabled and identical when it is about to run. Never substitute a new
// script partway through an operation.
func RunHooks(ctx context.Context, r storage.Repository, j *job.Job, points []storage.Point, phase string, load func() (Book, error), record func(job.Job) error) error {
	return ExecuteHooks(ctx, j, phase, load, record, func(h Definition, job job.Job) string { return h.run(ctx, r, job, points) })
}

func ExecuteHooks(ctx context.Context, j *job.Job, phase string, load func() (Book, error), record func(job.Job) error, run func(Definition, job.Job) string) error {
	var issue error
	for i, result := range j.Hooks {
		if result.Attempt != j.Attempt || result.When != phase || result.Status != "Waiting" {
			continue
		}
		if phase == "after" && ctx.Err() != nil {
			// The service stops and this program has not started. A shared run
			// goes on with it after the restart.
			return ctx.Err()
		}
		j.Hooks = slices.Clone(j.Hooks)
		result.Status = "Running"
		j.Hooks[i] = result
		if err := record(*j); err != nil {
			return err
		}
		started := time.Now()
		book, err := load()
		h, ok := book.lookup(result.Version)
		switch {
		case ctx.Err() != nil:
			result.Status = "Cancelled"
		case phase == "before" && issue != nil:
			result.Status = "Skipped"
		case err != nil || !ok:
			result.Status = "Changed"
		default:
			result.Status = run(h, *j)
		}
		result.Millis = time.Since(started).Milliseconds()
		j.Hooks = slices.Clone(j.Hooks)
		j.Hooks[i] = result
		if result.Status != "Completed" {
			issue = Blocked
		}
		if err := record(*j); err != nil {
			return err
		}
	}
	return issue
}

// Even a root-initiated operation cannot address a replacement account.
// Account creation is the one operation that intentionally changes identity.
func Identity(r storage.Repository, j job.Job) bool {
	if j.Action == "restoreMissing" {
		if j.State == "Review" {
			who, _, err := account.Identify(r.Name)
			return err == nil && j.Result == system.ReviewDigest(who)
		}
		if j.State != "Completed" {
			return account.RequireAbsent(r.Name) == nil
		}
		who, _, err := account.Identify(r.Name)
		return err == nil && who == r.Identity
	}
	if r.Held != nil {
		return false
	}
	if j.UID != 0 {
		return r.Role(j.UID) != ""
	}
	if r.Directory != "" {
		return true
	}
	who, _, err := account.Metadata(r.Name)
	return err == nil && who == r.Identity
}
