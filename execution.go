package main

import (
	"context"
	"errors"
	"log"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"
)

var publicationUnknown = errors.New("snapshot publication could not be confirmed")

func (j Job) slow(p QueuePolicy, now time.Time) bool {
	return j.State == "Running" && !j.Started.IsZero() && p.SlowMinutes > 0 && now.Sub(j.Started) >= time.Duration(p.SlowMinutes)*time.Minute
}

func (t *Tenant) claim(parent context.Context, id string, now time.Time) (func(), error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.state
	i := state.jobIndex(id)
	if parent.Err() != nil || t.retired || t.managing || t.cancel != nil || i < 0 || !state.Jobs[i].ready(now) || !state.Jobs[i].released() || (t.repo.Held != nil) != (state.Jobs[i].Action == "restoreMissing") {
		return nil, nil
	}
	state.Jobs = slices.Clone(state.Jobs)
	j := state.Jobs[i]
	j.State = "Running"
	j.Attempt++
	j.Started = now
	j.RetryAt = time.Time{}
	j.Problem = ""
	if j.Stage == "" {
		switch {
		case j.capture():
			j.Stage = "capture"
		case j.Action == "sync":
			j.Stage = "replicate"
		default:
			j.Stage = j.Action
		}
	}
	state.Jobs[i] = j
	if err := t.save(state); err != nil {
		return nil, err
	}
	limit := defaultAttemptMinutes
	if j.usesBackupWorker() && j.LimitMinutes > 0 && j.LimitMinutes <= maxMonitorMinutes {
		limit = j.LimitMinutes
	}
	// An account can hold up the programs that run under its own user.
	if j.UID != 0 && !j.usesBackupWorker() {
		limit = guestMinutes
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(limit)*time.Minute)
	t.cancel = cancel
	return func() {
		defer cancel()
		points, err := []Point(nil), errors.New("internal fault")
		survive("job "+j.ID, func() { points, err = t.execute(ctx, &j) })
		t.finish(parent, ctx, j, points, err)
	}, nil
}

// Retry only known pre-publication failures or the idempotent copy phase.
// Never rerun a restore, a delete, an integrity failure or a cancelled job.
func (j Job) retryable(err error) bool {
	if j.RetryLimit < 1 || j.RetryLimit > 3 || j.Attempt < 1 || j.Attempt > j.RetryLimit || j.DelaySeconds < 5 || j.DelaySeconds > 3600 {
		return false
	}
	if !(j.capture() && (j.Stage == "capture" || j.Stage == "replicate") || j.Action == "sync" && j.Stage == "replicate") {
		return false
	}
	if errors.Is(err, publicationUnknown) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var failure *exec.ExitError
	if !errors.As(err, &failure) {
		return false
	}
	switch failure.ExitCode() {
	case 1, 3, 11:
		return true
	default:
		return false
	}
}

// Only fixed descriptions reach the panel. Command output can contain
// secrets, repository addresses or filenames private to another operator.
func problem(j Job, err error) string {
	for _, issue := range []error{databaseLimit, routeUnavailable, routeRejected, cloneUnavailable, cloneConflict, cloneChanged, cloneUnconfirmed, cloneInvalid, dbSwapUnsupported, dbSwapBusy, dbSwapCopyBusy, dbSwapDenied, dbSwapConflict, dbSwapCopyChanged, dbUndoChanged, lockLifecycle, lockRequired, lockUnverified, lockInvalid, dbUsersUnavailable, accountPackageInvalid, accountPresent, accountChanged, mailFilterFailed, postgresUnavailable, postgresImportFailed, databaseEmpty, databaseUnavailable, databaseChanged, databaseDumpMissing} {
		if errors.Is(err, issue) {
			return issue.Error()
		}
	}
	if errors.Is(err, incompleteCopy) && j.capture() && j.Stage == "replicate" {
		switch {
		case errors.Is(err, storageBudget):
			return "Primary backup saved. A secondary copy reached its object storage budget. Check Storage and run Sync copies."
		case errors.Is(err, storageFull):
			return "Primary backup saved. A secondary copy reached its disk limit. Check Storage and run Sync copies."
		case errors.Is(err, capacityUnavailable):
			return "Primary backup saved. A secondary copy could not verify available space. Check Storage and run Sync copies."
		}
	}
	var failure *exec.ExitError
	switch {
	case errors.Is(err, hookBlocked):
		return hookBlocked.Error()
	case errors.Is(err, forwardRejected), errors.Is(err, forwardUnavailable):
		return "Check the account’s mail features, domain ownership and forwarding limits in cPanel."
	case errors.Is(err, forwardLoop):
		return forwardLoop.Error()
	case errors.Is(err, guardUnavailable):
		return guardUnavailable.Error()
	case errors.Is(err, mailboxUnavailable), errors.Is(err, mailboxRejected):
		return "Check the mailbox, Dovecot service and account limits in cPanel."
	case errors.Is(err, ftpRejected), errors.Is(err, ftpUnavailable):
		return "Check FTP service availability, account limits and permissions in cPanel."
	case errors.Is(err, sslRejected), errors.Is(err, sslBlocked), errors.Is(err, sslUnavailable):
		return "Check SSL permissions, domain ownership and certificate eligibility in cPanel."
	case errors.Is(err, cronRejected):
		return "Cron could not read or install the table. Check access and schedule syntax."
	case errors.Is(err, cronShell):
		return cronShell.Error()
	case errors.Is(err, badCron):
		return "The cron table has an unsupported entry. Review it before trying again."
	case errors.Is(err, badZone):
		return "Check for unsupported DNS records or conflicting aliases. No changes were sent."
	case j.Action == "restoreDNS" || j.Action == "undoDNS":
		return "Check the current DNS zone and account permissions before trying again."
	case errors.Is(err, missingAttribute):
		return missingAttribute.Error()
	case errors.Is(err, storageBudget):
		return storageBudget.Error()
	case errors.Is(err, capacityUnavailable):
		return capacityUnavailable.Error()
	case errors.Is(err, storageFull):
		return storageFull.Error()
	case errors.Is(err, storageProtected):
		return storageProtected.Error()
	case errors.Is(err, storagePaused):
		return storagePaused.Error()
	case errors.Is(err, storageMismatch):
		return storageMismatch.Error()
	case errors.Is(err, storageUnknown):
		return storageUnknown.Error()
	case errors.Is(err, archiveUnsafe), errors.Is(err, archiveIncomplete):
		return "Archive unavailable. Check for unsafe links or unsupported files and verify repository integrity."
	case errors.Is(err, denied):
		return "Account identity or permission check failed."
	case errors.Is(err, missing):
		return "The selected backup or prepared item is unavailable."
	case errors.Is(err, lowSpace):
		return "The staging volume has insufficient free space."
	case errors.Is(err, tooLarge):
		return "The result exceeded the size limit. Choose a smaller selection."
	case errors.Is(err, publicationUnknown):
		return "Publication is unconfirmed. Refresh the catalogue before starting a new backup."
	case errors.Is(err, context.DeadlineExceeded):
		return "The operation exceeded its time limit."
	case errors.Is(err, incompleteCopy):
		return "A secondary copy failed. Check the destination and run Sync copies."
	case errors.As(err, &failure) && failure.ExitCode() == 11:
		return "The repository is locked by another operation."
	case errors.As(err, &failure) && failure.ExitCode() == 12:
		return "The repository did not accept its configured key."
	case j.Stage == "retention":
		return "The backup was published but catalogue refresh or retention failed."
	case j.Stage == "capture":
		return "Capture failed. Check packaging, source paths and storage."
	case j.Action == "check":
		return "The integrity check failed. Review repository health before recovery."
	default:
		return "Check the service log for this operation."
	}
}

func (j *Job) outcome(now time.Time, ctxErr, err error) {
	j.DBUser = nil
	j.Finished = now
	j.State = "Completed"
	// WHM keeps newly created accounts on hold. The standalone command
	// reports its completed handoff to existing CLI hooks.
	if j.Action == "clone" && err == nil {
		j.State = "Review"
		j.Problem = "Account found on the destination. Check the cPanel report for skipped items and verify the site before switching traffic."
		return
	}
	if j.Stage == "applyAccount" && j.Action == "restoreMissing" && err == nil {
		j.State = "Review"
		j.Unconfirmed = false
		j.Problem = "Account found. Check the cPanel report for skipped components and verify the restored data before activation."
		return
	}
	if err == nil {
		return
	}
	j.Unconfirmed = errors.Is(err, publicationUnknown)
	switch {
	case errors.Is(err, cloneUnconfirmed):
		j.State = "Partial"
		j.Unconfirmed = true
		j.Problem = cloneUnconfirmed.Error()
	case errors.Is(err, cloneConflict), errors.Is(err, cloneChanged):
		j.State = "Conflict"
		j.Problem = problem(*j, err)
	case j.Action == "restoreMissing" && (errors.Is(err, accountUnconfirmed) || j.Stage == "applyAccount" && errors.Is(ctxErr, context.Canceled)):
		j.State = "Partial"
		j.Unconfirmed = true
		j.Problem = accountUnconfirmed.Error()
	case errors.Is(err, lockUnverified):
		j.State = "Partial"
		j.Unconfirmed = true
		j.Problem = lockUnverified.Error()
	case errors.Is(err, groupChanged) && j.Stage == "replicate":
		j.State = "Partial"
		j.Problem = "The primary backup was published. Group membership changed before replication could finish."
	case errors.Is(err, groupChanged):
		j.State = "Cancelled"
		j.Problem = "Group criteria or account membership changed. No new capture was published."
	case errors.Is(err, conditionsChanged):
		j.State = "Conflict"
		j.Problem = "Restore conditions changed while this job was waiting. Review the restore again. No changes were made."
	case errors.Is(err, routeChanged):
		j.State = "Conflict"
		j.Problem = routeChanged.Error()
	case errors.Is(err, routeUnverified):
		j.State = "Partial"
		j.Unconfirmed = true
		j.Problem = routeUnverified.Error()
	case errors.Is(err, routePartial):
		j.State = "Partial"
		j.Problem = routePartial.Error()
	case errors.Is(err, forwardChanged):
		j.State = "Conflict"
		j.Problem = "The account or its forwarding rules changed. Review them again."
	case errors.Is(err, forwardUnverified):
		j.State = "Partial"
		j.Unconfirmed = true
		j.Problem = "Check the live forwarders in cPanel. The last change could not be verified."
	case errors.Is(err, forwardPartial):
		j.State = "Partial"
		j.Problem = "cPanel rejected a later change. Review the remaining forwarders in cPanel."
	case errors.Is(err, mailboxChanged):
		j.State = "Conflict"
		j.Problem = "Mailbox settings changed after review. Compare the mailboxes again."
	case errors.Is(err, mailboxUnverified):
		j.State = "Partial"
		j.Unconfirmed = true
		j.Problem = "Check the address, quota and restrictions in cPanel. A delivery block may still be active. Review the mailbox again."
	case errors.Is(err, dbSwapConflict), errors.Is(err, dbSwapCopyChanged), errors.Is(err, dbUndoChanged):
		j.State = "Conflict"
		j.Problem = problem(*j, err)
	case errors.Is(err, dbSwapUnknown):
		j.State = "Partial"
		j.Unconfirmed = true
		j.Problem = dbSwapUnknown.Error()
	case errors.Is(err, dbUsersChanged):
		j.State = "Conflict"
		j.Problem = dbUsersChanged.Error()
	case errors.Is(err, dbUsersPartial), errors.Is(err, dbUsersUnconfirmed):
		j.State = "Partial"
		j.Unconfirmed = errors.Is(err, dbUsersUnconfirmed)
		j.Problem = err.Error()
	case errors.Is(err, ftpChanged):
		j.State = "Conflict"
		j.Problem = "FTP access or directory changed after review. Compare the accounts again."
	case errors.Is(err, ftpUnverified):
		j.State = "Partial"
		j.Unconfirmed = true
		j.Problem = "The FTP change could not be verified. Check the login, password, directory and quota in cPanel before trying again."
	case errors.Is(err, sslChanged):
		j.State = "Conflict"
		j.Problem = "The website or certificate changed after review. Compare the certificates again."
	case errors.Is(err, sslUnverified):
		j.State = "Partial"
		j.Unconfirmed = true
		j.Problem = "The installed certificate could not be verified. Check cPanel and the website over HTTPS before trying again."
	case errors.Is(err, cronChanged):
		j.State = "Conflict"
		j.Problem = "The cron table changed after review. Compare the schedules again."
	case errors.Is(err, cronUnverified):
		j.Unconfirmed = true
		j.State = "Partial"
		j.Problem = "The cron table could not be verified. Inspect the active jobs before trying again."
	case errors.Is(err, dnsUnverified):
		j.Unconfirmed = true
		j.State = "Partial"
		j.Problem = "The DNS update could not be verified. Check the current zone before making any more changes."
	case errors.Is(err, dnsChanged):
		j.State = "Conflict"
		j.Problem = "The zone changed since review. Check the current records and prepare a new comparison."
	case j.CleanupUser == "" && errors.Is(ctxErr, context.Canceled):
		j.State = "Cancelled"
	case errors.Is(err, changed) || errors.Is(err, mailConflict):
		j.State = "Conflict"
	case errors.Is(err, omitted):
		j.State = "Partial"
	default:
		j.Problem = problem(*j, err)
		if j.capture() && errors.Is(ctxErr, context.DeadlineExceeded) && !j.Unconfirmed {
			j.Problem = "Backup attempt reached its time limit. Check the recovery points and job settings."
		}
		if ctxErr == nil && j.retryable(err) {
			j.State = "Retrying"
			j.Finished = time.Time{}
			j.RetryAt = now.Add(time.Duration(j.DelaySeconds<<uint(j.Attempt-1)) * time.Second)
		} else if errors.Is(err, incompleteCopy) || j.capture() && (j.Stage == "retention" || j.Stage == "replicate") {
			j.State = "Partial"
		} else {
			j.State = "Failed"
		}
	}
}

func (t *Tenant) finish(parent, ctx context.Context, j Job, points []Point, err error) {
	now := time.Now()
	j.outcome(now, ctx.Err(), err)
	if j.GroupRun != "" && !j.active() {
		if j.Clone != nil && j.State == "Review" {
			j.GroupBytes = j.Clone.Bytes
		}
		for _, pt := range points {
			if pt.RunID == j.ID && pt.PlanID == j.PlanID {
				j.GroupBytes, j.GroupFiles = pt.Bytes, pt.Files
				break
			}
		}
	}
	if err != nil {
		log.Printf("%s: job %s %s attempt %d: %v", t.repo.Name, j.ID, j.Action, j.Attempt, err)
	}
	t.mu.Lock()
	t.cancel = nil
	s := t.state
	i := s.jobIndex(j.ID)
	if i < 0 || s.Jobs[i].State != "Running" {
		t.mu.Unlock()
		log.Printf("running job %s is no longer in the queue", j.ID)
		return
	}
	s.Jobs = slices.Clone(s.Jobs)
	s.Jobs[i] = j
	if j.Action == "clone" && j.State == "Review" {
		s.LastClone = maps.Clone(s.LastClone)
		if s.LastClone == nil {
			s.LastClone = map[string]cloneStamp{}
		}
		s.LastClone[j.PlanID] = cloneStamp{j.GroupVersion, j.Finished}
	}
	if points != nil {
		s.Points = points
		s.Indexed = now
	}
	if err == nil && j.Action == "check" {
		s.Checked = now
	}
	alert := s.AlertEmail != "" && (j.State == "Failed" || j.State == "Partial") && now.Sub(s.LastAlert) >= time.Hour
	if alert {
		s.LastAlert = now
	}
	saveErr := t.save(s)
	if saveErr != nil {
		// The operation already ended. Keep its actual result in memory.
		// On disk the Running entry remains fail-closed on restart.
		t.state = s
	}
	t.mu.Unlock()
	if saveErr != nil {
		log.Printf("cannot finish job: %v", saveErr)
		return
	}
	t.afterHooks(parent, j)
	if alert {
		if err := notifyFailure(parent, s.AlertEmail, t.repo.Name, j); err != nil {
			log.Printf("job %s alert delivery failed: %v", j.ID, err)
		}
	}
}

func published(pts []Point, j Job) bool {
	return slices.ContainsFunc(pts, func(pt Point) bool {
		return pt.RunID == j.ID && pt.PlanID == j.PlanID && (pt.Archive == nil || pt.Archive.Snapshot != "")
	})
}

func (t *Tenant) captureJob(ctx context.Context, j *Job) ([]Point, error) {
	r, s := t.storageRepo(), t.view()
	var plan BackupPlan
	var err error
	if j.GroupVersion != "" {
		plan, err = t.liveGroup(ctx, *j)
		if err == nil && j.Stage == "capture" {
			plan, err = r.bindGroupDatabases(ctx, plan)
		}
	} else {
		plan, err = s.plan(j.PlanID)
	}
	if err != nil {
		return nil, err
	}
	if plan.Disabled || plan.ID != "" && !plan.Scope.valid(r.Directory != "") {
		return nil, invalid
	}
	if j.Attempt > 1 {
		// Resolve an uncertain repository outcome before doing any more work.
		points, err := r.snapshots(ctx)
		if err != nil {
			return nil, err
		}
		if published(points, *j) {
			j.Stage = "replicate"
		} else if j.Stage != "capture" {
			return points, missing
		}
	}
	if j.Stage == "capture" {
		if plan.LockDays > 0 && r.requireProtection(ctx) != nil {
			return nil, lockRequired
		}
		if err = r.checkWrite(ctx, "backup"); err != nil {
			return nil, err
		}
		var need int64
		if r.Directory == "" {
			group := plan.group()
			for _, pt := range s.Points {
				if pt.Group == group || plan.Scope.filteredDB() && pt.PlanID == plan.ID {
					need = pt.Bytes
					break
				}
			}
		}
		if err = checkSpace(r.Work, need); err != nil {
			return nil, err
		}
		check := func() error {
			if j.Grant != "" && !t.liveGrant(*j) {
				return denied
			}
			if j.GroupVersion != "" {
				_, err := t.liveGroup(ctx, *j)
				return err
			}
			live, _, err := identify(r.Name)
			if err != nil || live != r.Identity {
				return denied
			}
			return nil
		}
		if err = t.beforeHooks(ctx, j); err != nil {
			return nil, err
		}
		if err = r.capture(ctx, plan, j.ID, check); err != nil {
			if !errors.Is(err, publicationUnknown) || ctx.Err() != nil {
				return nil, err
			}
			pts, e := r.snapshots(ctx)
			if e != nil || !published(pts, *j) {
				return pts, err
			}
		}
	}
	j.Stage = "replicate"
	if err = t.checkpoint(*j); err != nil {
		return nil, err
	}
	if err = r.replicate(ctx, j, t.markCopied); err != nil {
		pts, lookup := r.snapshots(ctx)
		return pts, errors.Join(err, lookup)
	}
	j.Stage = "retention"
	if err = t.checkpoint(*j); err != nil {
		return nil, err
	}
	if j.GroupVersion != "" {
		if _, e := t.liveGroup(ctx, *j); e != nil {
			pts, lookup := r.snapshots(ctx)
			return pts, errors.Join(errors.New("group membership not confirmed before expiry"), lookup)
		}
	}
	return r.retainRun(ctx, t.view(), plan, j.ID)
}

func (t *Tenant) execute(ctx context.Context, j *Job) ([]Point, error) {
	if j.Action == "clone" {
		return nil, t.cloneAccount(ctx, j)
	}
	if j.Action == "restoreMissing" {
		return nil, t.createAccount(ctx, j)
	}
	r := t.storageRepo()
	r.guest = j.UID != 0
	if r.Held != nil || r.role(j.UID) == "" || !t.liveGrant(*j) || j.Grant != "" && j.capture() && !t.permits(j.UID, "backup", t.view().OnDemand) {
		return nil, denied
	}
	if err := t.checkConditions(*j); err != nil {
		return nil, err
	}
	if !j.capture() {
		if err := t.beforeHooks(ctx, j); err != nil {
			return nil, err
		}
		if j.Grant != "" && !t.liveGrant(*j) {
			return nil, denied
		}
	}
	switch j.Action {
	case "sync":
		return nil, r.replicate(ctx, nil, t.markCopied)
	case "compact":
		if err := r.checkWrite(ctx, "prune"); err != nil {
			return nil, err
		}
		if err := r.run(ctx, r.Work, nil, "prune"); err != nil {
			return nil, err
		}
		return nil, r.protectCurrent(ctx, nil)
	case "check":
		return nil, r.run(ctx, r.Work, nil, "check", "--read-data")
	case "backup", "scheduled":
		return t.captureJob(ctx, j)
	case "index":
		return r.snapshots(ctx)
	case "restoreMailRules", "undoMailRules":
		return nil, t.restoreRouting(ctx, j)
	case "restoreForwarders", "undoForwarders":
		return nil, t.restoreForwarders(ctx, j)
	case "restoreMailbox", "undoMailbox":
		return nil, t.restoreMailbox(ctx, j)
	case "restoreDatabaseInPlace", "undoDatabase":
		return nil, t.switchDatabase(ctx, j)
	case "restoreDBUser", "undoDBUser":
		return nil, t.restoreDBUser(ctx, j)
	case "restoreFTP", "undoFTP":
		return nil, t.restoreFTP(ctx, j)
	case "restoreSSL", "undoSSL":
		return nil, t.restoreSSL(ctx, j)
	case "restoreCron", "undoCron":
		return nil, t.restoreCron(ctx, j)
	case "restoreDNS", "undoDNS":
		return nil, t.restoreDNS(ctx, j)
	case "restoreMail":
		return nil, t.restoreMail(ctx, j)
	case "applyFiles", "undoFiles":
		return nil, t.commitFiles(ctx, *j)
	case "copy", "download", "downloadArchive", "restoreDatabase", "downloadDatabase", "previewFiles", "prepareMail":
		// A secondary archive never falls back to the primary. Resolve
		// the label again at execution and read this copy's catalogue.
		if j.Action == "downloadArchive" && j.Target != "" {
			if j.UID != 0 {
				return nil, denied
			}
			var err error
			r, err = r.namedCopy(j.Target)
			if err != nil {
				return nil, err
			}
			if private(r.Key, false) != nil {
				return nil, storageUnknown
			}
		}
		if j.LockSet != "" {
			if j.UID != 0 || j.Action != "downloadArchive" || !t.allowsExport(j.UID, t.view(), j.Action, j.Path) {
				return nil, denied
			}
			return nil, r.withProtected(ctx, j.LockSet, j.Point, func(local Repository, pt Point) error {
				if j.Path == "homedir" && !pt.files() {
					return missing
				}
				return local.prepareArchive(ctx, j, pt)
			})
		}
		pts, err := r.snapshots(ctx)
		if err != nil {
			return nil, err
		}
		if !t.allowsExport(j.UID, t.view(), j.Action, j.Path) {
			return nil, denied
		}
		pt, ok := findPoint(pts, j.Point)
		if !ok || (j.Action == "restoreDatabase" || j.Action == "downloadDatabase") && !pt.supports(string(dumpEngine(j.Path))) {
			return nil, missing
		}
		if j.Action == "downloadArchive" {
			return nil, r.prepareArchive(ctx, j, pt)
		}
		tmp, err := os.CreateTemp(r.Work, "export-")
		if err != nil {
			return nil, err
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		n, err := r.export(ctx, j.Point, j.Path, tmp)
		if err != nil {
			return nil, err
		}
		if j.Grant != "" && !t.liveGrant(*j) {
			return nil, denied
		}
		if j.Action == "prepareMail" {
			return nil, r.prepareMail(ctx, j, n, tmp)
		}
		if j.Action == "restoreDatabase" || j.Action == "downloadDatabase" {
			if n.Type != "file" || n.Size == 0 {
				return nil, missing
			}
			if j.Action == "restoreDatabase" {
				// The import runs as the account. It must not get a file it can write to.
				dump, err := os.Open(tmp.Name())
				if err != nil {
					return nil, err
				}
				defer dump.Close()
				return nil, t.restoreSQLCopy(ctx, j, dump)
			}
		}
		if j.Action == "copy" || j.Action == "previewFiles" {
			folder := "TheBackup-" + j.ID[:12]
			if err := tmp.Close(); err != nil {
				return nil, err
			}
			src, err := os.Open(tmp.Name())
			if err != nil {
				return nil, err
			}
			defer src.Close()
			if j.Action == "previewFiles" {
				return nil, r.prepareFiles(ctx, j, n, src)
			}
			j.Result = folder
			return nil, r.deliver(ctx, src, n, folder)
		}
		j.Result = n.Name
		if n.Type == "dir" {
			j.Result += ".tar"
		}
		if err = tmp.Close(); err != nil {
			return nil, err
		}
		return nil, os.Rename(tmp.Name(), filepath.Join(r.Work, "download-"+j.ID))
	default:
		return nil, invalid
	}
}
