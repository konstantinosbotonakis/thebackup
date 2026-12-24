package main

import (
	"context"
	"errors"
	"log"
	"slices"
	"time"
)

type hookReport struct {
	Name, When, Status, Version string
	Attempt                     int
	Millis                      int64
}

func (j Job) hookEvent() string {
	switch {
	case j.capture():
		return "backup"
	case j.restore():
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

func (h hookDefinition) matches(r Repository, j Job) bool {
	if h.Disabled || h.Event != j.hookEvent() || h.Account != "" && (h.Account != r.Name || h.Binding != r.ID) {
		return false
	}
	return h.PlanID == "" || h.PlanID == "default" && j.PlanID == "" || h.PlanID == j.PlanID
}

func (b hookBook) selectHooks(r Repository, j *Job) bool {
	var added []hookReport
	for _, phase := range []string{"before", "after"} {
		for _, h := range b.Items {
			if h.When == phase && h.matches(r, *j) {
				added = append(added, hookReport{Name: h.Name, When: phase, Version: reviewDigest(h), Attempt: j.Attempt, Status: "Waiting"})
			}
		}
	}
	if len(added) == 0 {
		return false
	}
	j.Hooks = append(slices.Clone(j.Hooks), added...)
	return true
}

func (j Job) afterPending() bool {
	return j.State != "Running" && slices.ContainsFunc(j.Hooks, func(h hookReport) bool {
		return h.When == "after" && (h.Status == "Waiting" || h.Status == "Running")
	})
}

func (b hookBook) lookup(version string) (hookDefinition, bool) {
	for _, h := range b.Items {
		if !h.Disabled && reviewDigest(h) == version {
			return h, true
		}
	}
	return hookDefinition{}, false
}

// The definition approved at the start of this attempt must still be
// enabled and identical when it is about to run. Never substitute a new
// script partway through an operation.
func runHooks(ctx context.Context, r Repository, j *Job, points []Point, phase string, load func() (hookBook, error), record func(Job) error) error {
	return executeHooks(ctx, j, phase, load, record, func(h hookDefinition, job Job) string { return h.run(ctx, r, job, points) })
}

func executeHooks(ctx context.Context, j *Job, phase string, load func() (hookBook, error), record func(Job) error, run func(hookDefinition, Job) string) error {
	var issue error
	for i, result := range j.Hooks {
		if result.Attempt != j.Attempt || result.When != phase || result.Status != "Waiting" {
			continue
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
			issue = hookBlocked
		}
		if err := record(*j); err != nil {
			return err
		}
	}
	return issue
}

// Even a root-initiated operation cannot address a replacement account.
// Account creation is the one operation that intentionally changes identity.
func (r Repository) hookIdentity(j Job) bool {
	if j.Action == "restoreMissing" {
		if j.State == "Review" {
			who, _, err := identify(r.Name)
			return err == nil && j.Result == reviewDigest(who)
		}
		if j.State != "Completed" {
			return requireAbsent(r.Name) == nil
		}
		who, _, err := identify(r.Name)
		return err == nil && who == r.Identity
	}
	if r.Held != nil {
		return false
	}
	if j.UID != 0 {
		return r.role(j.UID) != ""
	}
	if r.Directory != "" {
		return true
	}
	who, _, err := accountMetadata(r.Name)
	return err == nil && who == r.Identity
}

func (t *Tenant) hookAccess(j Job) bool {
	if !t.storageRepo().hookIdentity(j) || !t.liveGrant(j) {
		return false
	}
	if j.UID == 0 {
		return true
	}
	s := t.view()
	switch j.Action {
	case "backup":
		return t.permits(j.UID, "backup", s.OnDemand)
	case "restoreDatabaseInPlace", "undoDatabase":
		return t.swapAccess(j.UID, s, j.DBEngine)
	case "restoreDBUser", "undoDBUser":
		return t.dbUserAccess(j.UID, s, j.DBEngine)
	case "restoreFTP", "undoFTP":
		return t.ftpAccess(j.UID, s)
	case "restoreSSL", "undoSSL":
		return t.sslAccess(j.UID, s)
	case "restoreDNS", "undoDNS":
		return t.dnsAccess(j.UID, s)
	case "restoreCron", "undoCron":
		return t.cronAccess(j.UID, s)
	case "restoreMailbox", "undoMailbox":
		if j.Mailbox != nil && j.Mailbox.Restrictions {
			return t.restrictionAccess(j.UID, s)
		}
		return t.mailboxAccess(j.UID, s)
	case "restoreMailRules", "undoMailRules":
		return t.routeAccess(j.UID, s, j.RouteKind)
	case "restoreForwarders", "undoForwarders":
		return t.forwardAccess(j.UID, s) != (forwardGrants{})
	case "restoreMail":
		return t.mailAccess(j.UID, s)
	case "applyFiles", "undoFiles":
		return t.fileAccess(j.UID, s)
	case "copy", "restoreDatabase", "downloadDatabase", "download", "downloadArchive":
		return (!j.PrepareSwap || t.swapAccess(j.UID, s, dumpEngine(j.Path))) && t.allowsExport(j.UID, s, j.Action, j.Path)
	}
	return false
}

func (t *Tenant) currentHooks() (hookBook, error) { return t.hooks.snapshot(), nil }

func (t *Tenant) beforeHooks(ctx context.Context, j *Job) error {
	if !t.hooks.snapshot().selectHooks(t.repo, j) {
		return nil
	}
	if !t.hookAccess(*j) {
		j.Hooks = slices.DeleteFunc(j.Hooks, func(result hookReport) bool { return result.Attempt == j.Attempt })
		return denied
	}
	if err := runHooks(ctx, t.storageRepo(), j, t.view().Points, "before", t.currentHooks, t.checkpoint); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !t.hookAccess(*j) {
		return denied
	}
	return t.checkConditions(*j)
}

// The primary outcome has already been persisted. Hook updates must not
// undo cancellation, undo eligibility, download readiness or retry timing.
func (t *Tenant) recordAfterHooks(j Job) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.state
	i := state.jobIndex(j.ID)
	if i < 0 || state.Jobs[i].Attempt != j.Attempt {
		return missing
	}
	state.Jobs = slices.Clone(state.Jobs)
	state.Jobs[i].Hooks = j.Hooks
	return t.save(state)
}

func (t *Tenant) afterHooks(ctx context.Context, j Job) {
	if len(j.Hooks) == 0 {
		return
	}
	err := runHooks(ctx, t.storageRepo(), &j, t.view().Points, "after", t.currentHooks, t.recordAfterHooks)
	if err != nil {
		log.Printf("after-hook failed for job %s, check Activity in WHM", j.ID)
	}
}

// An offline restore has no queue worker. Re-read the root policy at each
// boundary and report hook errors separately from restorepkg's outcome.
func (r Repository) offlineRestore(ctx context.Context, id string, apply func() (Identity, error)) error {
	load := func() (hookBook, error) { return loadHooks(configDir) }
	book, err := load()
	if err != nil {
		return err
	}
	j := Job{Action: "restoreMissing", Point: id, ID: token(), Started: time.Now(), State: "Running", Attempt: 1}
	if !book.selectHooks(r, &j) {
		_, err = apply()
		return err
	}
	record := func(Job) error { return nil }
	err = runHooks(ctx, r, &j, nil, "before", load, record)
	if err == nil {
		var created Identity
		created, err = apply()
		if err == nil {
			r.Identity = created
		}
	}
	j.outcome(time.Now(), ctx.Err(), err)
	if e := runHooks(ctx, r, &j, nil, "after", load, record); e != nil {
		log.Printf("after-hook failed for offline restore %s, account operation status: %s", j.ID, j.State)
	}
	if errors.Is(err, hookBlocked) {
		return errors.New("before-hook stopped the offline restore")
	}
	return err
}
