package service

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

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/capture"
	"thebackup/internal/clone"
	"thebackup/internal/cron"
	"thebackup/internal/database"
	"thebackup/internal/dns"
	"thebackup/internal/files"
	"thebackup/internal/ftp"
	"thebackup/internal/groups"
	"thebackup/internal/hooks"
	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/monitor"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/ssl"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func (t *Tenant) claim(parent context.Context, id string, now time.Time) (func(), error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.state
	i := state.JobIndex(id)
	if parent.Err() != nil || t.retired || t.managing || t.cancel != nil || i < 0 || !ready(state.Jobs[i], now) || !released(state.Jobs[i]) || (t.repo.Held != nil) != (state.Jobs[i].Action == "restoreMissing") {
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
		case j.Capture():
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
	limit := plan.DefaultAttemptMinutes
	if j.UsesBackupWorker() && j.LimitMinutes > 0 && j.LimitMinutes <= plan.MaxMonitorMinutes {
		limit = j.LimitMinutes
	}
	// An account can hold up the programs that run under its own user.
	if j.UID != 0 && !j.UsesBackupWorker() {
		limit = guestMinutes
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(limit)*time.Minute)
	t.cancel = cancel
	return func() {
		defer cancel()
		points, err := []storage.Point(nil), errors.New("internal fault")
		survive("job "+j.ID, func() { points, err = t.execute(ctx, &j) })
		if points == nil && err != nil {
			points = t.saved(parent, j)
		}
		t.finish(parent, ctx, j, points, err)
	}, nil
}

// saved reads the list of backups again for a job that saved one and then
// failed, was cancelled or ran out of time. Without it the new backup would stay
// out of the list, and expired ones in it, until the next backup.
func (t *Tenant) saved(parent context.Context, j job.Job) []storage.Point {
	if !j.Capture() || j.Stage != "replicate" && j.Stage != "retention" {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	points, err := t.storageRepo().Snapshots(ctx)
	if err != nil {
		log.Printf("%s: cannot read the backups after job %s: %v", t.repo.Name, j.ID, err)
	}
	return points
}

// Only fixed descriptions reach the panel. Command output can contain
// secrets, repository addresses or filenames private to another operator.
func problem(j job.Job, err error) string {
	for _, issue := range slices.Concat(database.Problems, []error{account.Suspended, account.FeatureOff, cron.Shell, database.Limit, mail.RouteUnavailable, mail.RouteRejected, clone.Unavailable, clone.Conflict, clone.NoRoom, groups.CloneChanged, clone.Unconfirmed, groups.CloneInvalid, database.SwapUnsupported, database.SwapBusy, database.SwapCopyBusy, database.SwapDenied, database.SwapConflict, database.SwapCopyChanged, database.UndoChanged, storage.LockLifecycle, storage.LockRequired, storage.LockUnverified, storage.LockInvalid, database.UsersUnavailable, refuse.AccountPackageInvalid, account.Present, refuse.AccountChanged, mail.FilterFailed, database.PostgresUnavailable, database.PostgresImportFailed, plan.DatabaseEmpty, plan.DatabaseUnavailable, plan.DatabaseChanged, plan.DatabaseDumpMissing}) {
		if errors.Is(err, issue) {
			return issue.Error()
		}
	}
	if errors.Is(err, storage.IncompleteCopy) && j.Capture() && j.Stage == "replicate" {
		switch {
		case errors.Is(err, storage.Budget):
			return "Primary backup saved. A secondary copy reached its object storage budget. Check Storage and run Sync copies."
		case errors.Is(err, storage.Full):
			return "Primary backup saved. A secondary copy reached its disk limit. Check Storage and run Sync copies."
		case errors.Is(err, storage.CapacityUnavailable):
			return "Primary backup saved. A secondary copy could not verify available space. Check Storage and run Sync copies."
		}
	}
	var failure *exec.ExitError
	switch {
	case errors.Is(err, hooks.Blocked):
		return hooks.Blocked.Error()
	case errors.Is(err, mail.ForwardRejected), errors.Is(err, mail.ForwardUnavailable):
		return "Check the account’s mail features, domain ownership and forwarding limits in cPanel."
	case errors.Is(err, mail.ForwardLoop):
		return mail.ForwardLoop.Error()
	case errors.Is(err, mail.GuardUnavailable):
		return mail.GuardUnavailable.Error()
	case errors.Is(err, mail.MailboxUnavailable), errors.Is(err, mail.MailboxRejected):
		return "Check the mailbox, Dovecot service and account limits in cPanel."
	case errors.Is(err, ftp.Rejected), errors.Is(err, ftp.Unavailable):
		return "Check FTP service availability, account limits and permissions in cPanel."
	case errors.Is(err, ssl.Rejected), errors.Is(err, ssl.Blocked), errors.Is(err, ssl.Unavailable):
		return "Check SSL permissions, domain ownership and certificate eligibility in cPanel."
	case errors.Is(err, cron.Rejected):
		return "Cron could not read or install the table. Check access and schedule syntax."
	case errors.Is(err, cron.Shell):
		return cron.Shell.Error()
	case errors.Is(err, cron.BadCron):
		return "The cron table has an unsupported entry. Review it before trying again."
	case errors.Is(err, dns.BadZone):
		return "Check for unsupported DNS records or conflicting aliases. No changes were sent."
	case j.Action == "restoreDNS" || j.Action == "undoDNS":
		return "Check the current DNS zone and account permissions before trying again."
	case errors.Is(err, groups.MissingAttribute):
		return groups.MissingAttribute.Error()
	case errors.Is(err, storage.Budget):
		return storage.Budget.Error()
	case errors.Is(err, storage.CapacityUnavailable):
		return storage.CapacityUnavailable.Error()
	case errors.Is(err, storage.Full):
		return storage.Full.Error()
	case errors.Is(err, storage.Protected):
		return storage.Protected.Error()
	case errors.Is(err, storage.Paused):
		return storage.Paused.Error()
	case errors.Is(err, storage.Mismatch):
		return storage.Mismatch.Error()
	case errors.Is(err, refuse.StorageUnknown):
		return refuse.StorageUnknown.Error()
	case errors.Is(err, storage.ArchiveUnsafe), errors.Is(err, storage.ArchiveIncomplete):
		return "Archive unavailable. Check for unsafe links or unsupported files and verify repository integrity."
	case errors.Is(err, refuse.Denied):
		return "Account identity or permission check failed."
	case errors.Is(err, refuse.Missing):
		return "The selected backup or prepared item is unavailable."
	case errors.Is(err, system.AccountFull):
		return system.AccountFull.Error()
	case errors.Is(err, refuse.LowSpace):
		return "The staging volume has insufficient free space."
	case errors.Is(err, refuse.TooLarge):
		return "The result exceeded the size limit. Choose a smaller selection."
	case errors.Is(err, refuse.PublicationUnknown):
		return "Publication is unconfirmed. Refresh the catalogue before starting a new backup."
	case errors.Is(err, context.DeadlineExceeded):
		return "The operation exceeded its time limit."
	case errors.Is(err, storage.IncompleteCopy):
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

func outcome(j *job.Job, now time.Time, ctxErr, err error) {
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
		if j.Warning != "" {
			j.State, j.Problem = "Partial", j.Warning
		}
		return
	}
	j.Unconfirmed = errors.Is(err, refuse.PublicationUnknown)
	var stopped mail.Stopped
	switch {
	case errors.Is(err, clone.Unconfirmed):
		j.State = "Partial"
		j.Unconfirmed = true
		j.Problem = clone.Unconfirmed.Error()
	case errors.Is(err, clone.Conflict), errors.Is(err, groups.CloneChanged):
		j.State = "Conflict"
		j.Problem = problem(*j, err)
	case j.Action == "restoreMissing" && (errors.Is(err, refuse.AccountUnconfirmed) || j.Stage == "applyAccount" && errors.Is(ctxErr, context.Canceled)):
		j.State = "Partial"
		j.Unconfirmed = true
		j.Problem = refuse.AccountUnconfirmed.Error()
	case errors.Is(err, storage.LockUnverified):
		j.State = "Partial"
		j.Unconfirmed = true
		j.Problem = storage.LockUnverified.Error()
	case j.Action == "scheduled" && errors.Is(err, account.Suspended):
		// WHM suspended the account while the job waited or ran. Nobody has to act.
		j.State = "Cancelled"
		j.Problem = problem(*j, err)
	case errors.Is(err, refuse.GroupChanged) && j.Stage == "replicate":
		j.State = "Partial"
		j.Problem = "The primary backup was published. Group membership changed before replication could finish."
	case errors.Is(err, refuse.GroupChanged):
		j.State = "Cancelled"
		j.Problem = "Group criteria or account membership changed. No new capture was published."
	case errors.Is(err, access.ConditionsChanged):
		j.State = "Conflict"
		j.Problem = "Restore conditions changed while this job was waiting. Review the restore again. No changes were made."
	case errors.Is(err, mail.RouteChanged):
		j.State = "Conflict"
		j.Problem = mail.RouteChanged.Error()
	case errors.Is(err, mail.RouteUnverified):
		j.State = "Partial"
		j.Unconfirmed = true
		j.Problem = mail.RouteUnverified.Error()
	case errors.As(err, &stopped):
		j.State = "Partial"
		j.Problem = stopped.Error()
	case errors.Is(err, mail.ForwardChanged):
		j.State = "Conflict"
		j.Problem = "The account or its forwarding rules changed. Review them again."
	case errors.Is(err, mail.ForwardUnverified):
		j.State = "Partial"
		j.Unconfirmed = true
		j.Problem = "Check the live forwarders in cPanel. The last change could not be verified."
	case errors.Is(err, mail.MailboxChanged):
		j.State = "Conflict"
		j.Problem = "Mailbox settings changed after review. Compare the mailboxes again."
	case errors.Is(err, mail.MailboxUnverified):
		j.State = "Partial"
		j.Unconfirmed = true
		j.Problem = "Check the address, quota and restrictions in cPanel. A delivery block may still be active. Review the mailbox again."
	case errors.Is(err, database.SwapConflict), errors.Is(err, database.SwapCopyChanged), errors.Is(err, database.UndoChanged):
		j.State = "Conflict"
		j.Problem = problem(*j, err)
	case errors.Is(err, database.SwapUnknown):
		j.State = "Partial"
		j.Unconfirmed = true
		j.Problem = database.SwapUnknown.Error()
	case errors.Is(err, database.UsersChanged):
		j.State = "Conflict"
		j.Problem = database.UsersChanged.Error()
	case errors.Is(err, database.UsersPartial), errors.Is(err, database.UsersUnconfirmed):
		j.State = "Partial"
		j.Unconfirmed = errors.Is(err, database.UsersUnconfirmed)
		j.Problem = err.Error()
	case errors.Is(err, ftp.Changed):
		j.State = "Conflict"
		j.Problem = "FTP access or directory changed after review. Compare the accounts again."
	case errors.Is(err, ftp.Unverified):
		j.State = "Partial"
		j.Unconfirmed = true
		j.Problem = "The FTP change could not be verified. Check the login, password, directory and quota in cPanel before trying again."
	case errors.Is(err, ssl.Changed):
		j.State = "Conflict"
		j.Problem = "The website or certificate changed after review. Compare the certificates again."
	case errors.Is(err, ssl.Unverified):
		j.State = "Partial"
		j.Unconfirmed = true
		j.Problem = "The installed certificate could not be verified. Check cPanel and the website over HTTPS before trying again."
	case errors.Is(err, cron.Changed):
		j.State = "Conflict"
		j.Problem = "The cron table changed after review. Compare the schedules again."
	case errors.Is(err, cron.Unverified):
		j.Unconfirmed = true
		j.State = "Partial"
		j.Problem = "The cron table could not be verified. Inspect the active jobs before trying again."
	case errors.Is(err, dns.Unverified):
		j.Unconfirmed = true
		j.State = "Partial"
		j.Problem = "The DNS update could not be verified. Check the current zone before making any more changes."
	case errors.Is(err, dns.Changed):
		j.State = "Conflict"
		j.Problem = "The zone changed since review. Check the current records and prepare a new comparison."
	case j.CleanupUser == "" && errors.Is(ctxErr, context.Canceled):
		j.State = "Cancelled"
	case errors.Is(err, files.Changed) || errors.Is(err, mail.Conflict):
		j.State = "Conflict"
	case errors.Is(err, system.Omitted):
		j.State = "Partial"
	case errors.Is(err, files.WebClosed):
		j.State = "Partial"
		j.Problem = files.WebClosed.Error()
	default:
		j.Problem = problem(*j, err)
		if j.Capture() && errors.Is(ctxErr, context.DeadlineExceeded) && !j.Unconfirmed {
			j.Problem = "Backup attempt reached its time limit. Check the recovery points and job settings."
		}
		if ctxErr == nil && j.Retryable(err) {
			j.State = "Retrying"
			j.Finished = time.Time{}
			j.RetryAt = now.Add(time.Duration(j.DelaySeconds<<uint(j.Attempt-1)) * time.Second)
		} else if errors.Is(err, storage.IncompleteCopy) || j.Capture() && (j.Stage == "retention" || j.Stage == "replicate") {
			j.State = "Partial"
		} else {
			j.State = "Failed"
		}
	}
}

func (t *Tenant) finish(parent, ctx context.Context, j job.Job, points []storage.Point, err error) {
	now := time.Now()
	outcome(&j, now, ctx.Err(), err)
	if j.State == "Cancelled" && parent.Err() != nil {
		interrupt(&j, now)
	}
	if j.GroupRun != "" && !j.Active() {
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
	i := s.JobIndex(j.ID)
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
			s.LastClone = map[string]job.CloneStamp{}
		}
		s.LastClone[j.PlanID] = job.CloneStamp{Version: j.GroupVersion, Time: j.Finished}
	}
	if points != nil {
		s.Points = points
		s.Indexed = now
	}
	if err == nil && j.Action == "check" {
		s.Checked = now
	}
	if j.Action == "scheduled" && j.GroupVersion == "" && errors.Is(err, account.Suspended) {
		s.Owe(j.PlanID)
	}
	alert := s.AlertEmail != "" && !errors.Is(err, account.Suspended) && (j.State == "Failed" || j.State == "Partial") && !withinHour(s.LastAlert, now)
	lastAlert := s.LastAlert
	if lastAlert.After(now) {
		lastAlert = time.Time{} // From a clock that ran ahead.
	}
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
		log.Printf("cannot save the result of job %s: %v", j.ID, saveErr)
	}
	t.afterHooks(parent, j)
	if alert {
		if err := monitor.NotifyFailure(parent, s.AlertEmail, t.repo.Name, j); err != nil {
			log.Printf("job %s alert delivery failed: %v", j.ID, err)
			// Nobody got it. The next failure tries again, also within the hour.
			t.mu.Lock()
			s := t.state
			s.LastAlert = lastAlert
			if err := t.save(s); err != nil {
				log.Printf("cannot record the missing alert of job %s: %v", j.ID, err)
			}
			t.mu.Unlock()
		}
	}
}

func (t *Tenant) captureJob(ctx context.Context, j *job.Job) ([]storage.Point, error) {
	r, s := t.storageRepo(), t.view()
	var plan plan.BackupPlan
	var err error
	if j.GroupVersion != "" {
		plan, err = t.liveGroup(ctx, *j)
		if err == nil && j.Stage == "capture" {
			plan, err = groups.BindGroupDatabases(ctx, r.Account, plan)
		}
	} else {
		plan, err = s.Plan(j.PlanID)
	}
	if err != nil {
		return nil, err
	}
	if plan.Disabled || plan.ID != "" && !plan.Scope.Valid(r.Directory != "") {
		return nil, refuse.Invalid
	}
	if j.Attempt > 1 {
		// Resolve an uncertain repository outcome before doing any more work.
		points, err := r.Snapshots(ctx)
		if err != nil {
			return nil, err
		}
		if job.Published(points, *j) {
			j.Stage = "replicate"
		} else if j.Stage != "capture" {
			return points, refuse.Missing
		}
	}
	check := func() error {
		if j.Grant != "" && !t.liveGrant(*j) {
			return refuse.Denied
		}
		if j.GroupVersion != "" {
			_, err := t.liveGroup(ctx, *j)
			return err
		}
		live, _, err := account.Identify(r.Name)
		if errors.Is(err, account.Suspended) {
			return err
		}
		if err != nil || live != r.Identity {
			return refuse.Denied
		}
		return nil
	}
	if j.Stage == "capture" {
		// Ask before the hooks and before the storage place is busy.
		ready := func() error {
			if j.GroupVersion == "" && r.Directory == "" {
				if err := check(); err != nil {
					return err
				}
			}
			if plan.LockDays > 0 && r.RequireProtection(ctx) != nil {
				return storage.LockRequired
			}
			if err := r.CheckWrite(ctx, "backup"); err != nil {
				return err
			}
			var need int64
			if r.Directory == "" {
				group := plan.Group()
				for _, pt := range s.Points {
					if pt.Group == group || plan.Scope.FilteredDB() && pt.PlanID == plan.ID {
						need = pt.Bytes
						break
					}
				}
			}
			return system.CheckSpace(r.Work, need)
		}
		if err = ready(); err != nil {
			if !errors.Is(err, account.Suspended) {
				t.skipBeforeHooks(j)
			}
			return nil, err
		}
		if err = t.beforeHooks(ctx, j); err != nil {
			return nil, err
		}
		// Written down before the backup is published, so that a restart in
		// between does not lose it.
		report := func(names []string, warning error) error {
			if warning == nil {
				j.Databases, j.Warning = nil, ""
				return nil
			}
			j.Databases, j.Warning = names, warning.Error()
			return t.checkpoint(*j)
		}
		if err = capture.Capture(ctx, r, plan, j.ID, check, report); err != nil {
			if !errors.Is(err, refuse.PublicationUnknown) || ctx.Err() != nil {
				return nil, err
			}
			pts, e := r.Snapshots(ctx)
			if e != nil || !job.Published(pts, *j) {
				return pts, err
			}
		}
	}
	j.Stage = "replicate"
	if err = t.checkpoint(*j); err != nil {
		return nil, err
	}
	if err = job.Replicate(ctx, r, j, t.markCopied); err != nil {
		pts, lookup := r.Snapshots(ctx)
		return pts, errors.Join(err, lookup)
	}
	j.Stage = "retention"
	if err = t.checkpoint(*j); err != nil {
		return nil, err
	}
	if j.GroupVersion != "" {
		if _, e := t.liveGroup(ctx, *j); e != nil {
			pts, lookup := r.Snapshots(ctx)
			return pts, errors.Join(errors.New("group membership not confirmed before expiry"), lookup)
		}
	}
	return job.RetainRun(ctx, r, t.view(), plan, j.ID)
}

func (t *Tenant) execute(ctx context.Context, j *job.Job) ([]storage.Point, error) {
	if j.Action == "clone" {
		return nil, t.cloneAccount(ctx, j)
	}
	if j.Action == "restoreMissing" {
		return nil, t.createAccount(ctx, j)
	}
	r := t.storageRepo()
	r.Guest = j.UID != 0
	if r.Held != nil || r.Role(j.UID) == "" || !t.liveGrant(*j) || j.Grant != "" && j.Capture() && !t.permits(j.UID, "backup", t.view().OnDemand) {
		return nil, refuse.Denied
	}
	if err := t.checkConditions(*j); err != nil {
		return nil, err
	}
	if !j.Capture() {
		if err := t.beforeHooks(ctx, j); err != nil {
			return nil, err
		}
		if j.Grant != "" && !t.liveGrant(*j) {
			return nil, refuse.Denied
		}
	}
	switch j.Action {
	case "sync":
		return nil, job.Replicate(ctx, r, nil, t.markCopied)
	case "compact":
		if err := r.CheckWrite(ctx, "prune"); err != nil {
			return nil, err
		}
		removed, err := job.RemoveLeftovers(ctx, r, t.view(), time.Now())
		if removed > 0 {
			log.Printf("%s: removed leftovers of failed backups: %d", r.Name, removed)
		}
		if err != nil {
			return nil, err
		}
		if err := r.Run(ctx, r.Work, nil, "prune"); err != nil {
			return nil, err
		}
		return nil, job.ProtectCurrent(ctx, r, nil)
	case "check":
		return nil, r.Run(ctx, r.Work, nil, "check", "--read-data")
	case "backup", "scheduled":
		return t.captureJob(ctx, j)
	case "index":
		return r.Snapshots(ctx)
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
				return nil, refuse.Denied
			}
			var err error
			r, err = r.NamedCopy(j.Target)
			if err != nil {
				return nil, err
			}
			if system.Private(r.Key, false) != nil {
				return nil, refuse.StorageUnknown
			}
		}
		if j.LockSet != "" {
			if j.UID != 0 || j.Action != "downloadArchive" || !t.allowsExport(j.UID, t.view(), j.Action, j.Path) {
				return nil, refuse.Denied
			}
			return nil, r.WithProtected(ctx, j.LockSet, j.Point, func(local storage.Repository, pt storage.Point) error {
				if j.Path == "homedir" && !pt.HasFiles() {
					return refuse.Missing
				}
				return prepareArchive(ctx, local, j, pt)
			})
		}
		pts, err := r.Snapshots(ctx)
		if err != nil {
			return nil, err
		}
		if !t.allowsExport(j.UID, t.view(), j.Action, j.Path) {
			return nil, refuse.Denied
		}
		pt, ok := storage.FindPoint(pts, j.Point)
		if !ok || (j.Action == "restoreDatabase" || j.Action == "downloadDatabase") && !pt.Supports(string(database.DumpEngine(j.Path))) {
			return nil, refuse.Missing
		}
		if j.Action == "downloadArchive" {
			return nil, prepareArchive(ctx, r, j, pt)
		}
		tmp, err := os.CreateTemp(r.Work, "export-")
		if err != nil {
			return nil, err
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		n, err := r.Export(ctx, j.Point, j.Path, tmp)
		if err != nil {
			return nil, err
		}
		if j.Grant != "" && !t.liveGrant(*j) {
			return nil, refuse.Denied
		}
		if j.Action == "prepareMail" {
			return nil, mail.PrepareMail(ctx, r, j, n, tmp)
		}
		if j.Action == "restoreDatabase" || j.Action == "downloadDatabase" {
			if n.Type != "file" || n.Size == 0 {
				return nil, refuse.Missing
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
				return nil, files.PrepareFiles(ctx, r, j, n, src)
			}
			j.Result = folder
			return nil, r.Deliver(ctx, src, n, folder)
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
		return nil, refuse.Invalid
	}
}
