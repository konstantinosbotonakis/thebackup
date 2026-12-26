package service

import (
	"context"
	"errors"
	"log"
	"slices"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/database"
	"thebackup/internal/hooks"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func (t *Tenant) hookAccess(j job.Job) bool {
	if !hooks.Identity(t.storageRepo(), j) || !t.liveGrant(j) {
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
		return t.forwardAccess(j.UID, s) != (job.ForwardGrants{})
	case "restoreMail":
		return t.mailAccess(j.UID, s)
	case "applyFiles", "undoFiles":
		return t.fileAccess(j.UID, s)
	case "copy", "restoreDatabase", "downloadDatabase", "download", "downloadArchive":
		return (!j.PrepareSwap || t.swapAccess(j.UID, s, database.DumpEngine(j.Path))) && t.allowsExport(j.UID, s, j.Action, j.Path)
	}
	return false
}

func (t *Tenant) currentHooks() (hooks.Book, error) { return t.hooks.snapshot(), nil }

func (t *Tenant) beforeHooks(ctx context.Context, j *job.Job) error {
	if !t.hooks.snapshot().SelectHooks(t.repo, j) {
		return nil
	}
	if !t.hookAccess(*j) {
		j.Hooks = slices.DeleteFunc(j.Hooks, func(result job.HookReport) bool { return result.Attempt == j.Attempt })
		return refuse.Denied
	}
	if err := hooks.RunHooks(ctx, t.storageRepo(), j, t.view().Points, "before", t.currentHooks, t.checkpoint); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !t.hookAccess(*j) {
		return refuse.Denied
	}
	return t.checkConditions(*j)
}

// skipBeforeHooks is for a backup that cannot start, for example without space.
// The programs before it have nothing to prepare. Those after it still get the
// result.
func (t *Tenant) skipBeforeHooks(j *job.Job) {
	if !t.hooks.snapshot().SelectHooks(t.repo, j) {
		return
	}
	allowed := t.hookAccess(*j)
	j.Hooks = slices.DeleteFunc(j.Hooks, func(h job.HookReport) bool { return h.Attempt == j.Attempt && !allowed })
	for i, h := range j.Hooks {
		if h.Attempt == j.Attempt && h.When == "before" {
			j.Hooks[i].Status = "Skipped"
		}
	}
}

// The primary outcome has already been persisted. Hook updates must not
// undo cancellation, undo eligibility, download readiness or retry timing.
func (t *Tenant) recordAfterHooks(j job.Job) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.state
	i := state.JobIndex(j.ID)
	if i < 0 || state.Jobs[i].Attempt != j.Attempt {
		return refuse.Missing
	}
	state.Jobs = slices.Clone(state.Jobs)
	state.Jobs[i].Hooks = j.Hooks
	return t.save(state)
}

func (t *Tenant) afterHooks(ctx context.Context, j job.Job) {
	if len(j.Hooks) == 0 {
		return
	}
	err := hooks.RunHooks(ctx, t.storageRepo(), &j, t.view().Points, "after", t.currentHooks, t.recordAfterHooks)
	if err != nil {
		log.Printf("after-hook failed for job %s, check Activity in WHM: %v", j.ID, err)
		t.endHooks(j)
	}
}

// endHooks gives up on hooks whose progress could not be saved, for example on
// a full disk. The account would otherwise look busy until the next restart.
func (t *Tenant) endHooks(j job.Job) {
	if !hooks.AfterPending(j) {
		return
	}
	j.Hooks = slices.Clone(j.Hooks)
	for i, h := range j.Hooks {
		if h.Status == "Waiting" || h.Status == "Running" {
			j.Hooks[i].Status = "Interrupted"
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.state
	i := state.JobIndex(j.ID)
	if i < 0 || state.Jobs[i].Attempt != j.Attempt {
		return
	}
	state.Jobs = slices.Clone(state.Jobs)
	state.Jobs[i].Hooks = j.Hooks
	if t.save(state) != nil {
		t.state = state
	}
}

// An offline restore has no queue worker. Re-read the root policy at each
// boundary and report hook errors separately from restorepkg's outcome.
func offlineRestore(ctx context.Context, r storage.Repository, id string, apply func() (account.Identity, error)) error {
	load := func() (hooks.Book, error) { return hooks.LoadHooks(system.ConfigDir) }
	book, err := load()
	if err != nil {
		return err
	}
	j := job.Job{Action: "restoreMissing", Point: id, ID: system.Token(), Started: time.Now(), State: "Running", Attempt: 1}
	if !book.SelectHooks(r, &j) {
		_, err = apply()
		return err
	}
	record := func(job.Job) error { return nil }
	err = hooks.RunHooks(ctx, r, &j, nil, "before", load, record)
	if err == nil {
		var created account.Identity
		created, err = apply()
		if err == nil {
			r.Identity = created
		}
	}
	outcome(&j, time.Now(), ctx.Err(), err)
	if e := hooks.RunHooks(ctx, r, &j, nil, "after", load, record); e != nil {
		log.Printf("after-hook failed for offline restore %s, account operation status: %s", j.ID, j.State)
	}
	if errors.Is(err, hooks.Blocked) {
		return errors.New("before-hook stopped the offline restore")
	}
	return err
}
