package service

import (
	"slices"
	"time"

	"thebackup/internal/database"
	"thebackup/internal/groups"
	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/plan"
)

// accountStatus describes one account to one caller. It leaves out what the
// caller has no right to know, also inside older jobs.
func (s *Service) accountStatus(t *Tenant, uid uint32, role string, res Result) Result {
	state := t.view()
	res.Protection = groups.Protection(t.storageRepo(), state, s.groups.snapshot(), time.Now())
	state.Copied = nil
	if uid == 0 {
		state.Notes = state.EffectiveNotes(time.Now())
		res.SettingsVersion = policyOf(state).Version
	} else {
		res.Protection.Redact(role)
	}
	if role == "Reseller" {
		res.Rights = t.resellers.snapshot().Rights(t.storageRepo().Account, state.OnDemand)
		state.OnDemand = res.Rights["backup"]
		state.Schedule, state.LastScheduled = "", ""
		state.Retention, state.Calendar, state.LastAlert = plan.Retention{}, plan.Calendar{}, time.Time{}
	}
	if uid != 0 {
		state.Points = t.visiblePoints(uid, state)
		state.RecoveredFrom = ""
		state.ExpiryHold = false
		state.Plans = nil
		state.Format = ""
		state.LockDays = 0
		state.GroupSlots, state.Tags, state.LastClone = nil, nil, nil
		state.QueuePolicy = plan.QueuePolicy{}
		state.Monitor, state.MonitorSince = plan.BackupMonitor{}, time.Time{}
		state.NextSchedule = ""
		state.Notes = nil
		state.AlertEmail = ""
		state.MySQLReplace = t.swapAccess(uid, state, plan.MySQLEngine)
		state.PostgresReplace = t.swapAccess(uid, state, plan.PostgresEngine)
		state.DatabaseRecovery = t.databaseAccess(uid, state, plan.MySQLEngine)
		state.PostgresRecovery = t.databaseAccess(uid, state, plan.PostgresEngine)
		state.DNSRecovery = t.dnsAccess(uid, state)
		state.CronRecovery = t.cronAccess(uid, state)
		state.SSLRecovery = t.sslAccess(uid, state)
		state.MySQLUsers = t.dbUserAccess(uid, state, plan.MySQLEngine)
		state.PostgresUsers = t.dbUserAccess(uid, state, plan.PostgresEngine)
		state.FTPRecovery = t.ftpAccess(uid, state)
		state.MailboxRecovery = t.mailboxAccess(uid, state)
		state.MailboxRestrictions = t.restrictionAccess(uid, state)
		for _, k := range plan.RouteKinds {
			state.MailRules.Set(k, t.routeAccess(uid, state, k))
		}
		grants := t.forwardAccess(uid, state)
		state.ForwardRecovery, state.DomainForwardRecovery = grants.Address, grants.Domain
		state.MailRecovery = t.mailAccess(uid, state)
		state.OriginalRestore = t.fileAccess(uid, state)
	}
	state.RoutingEpoch = nil
	state.Jobs = slices.Clone(state.Jobs)
	if uid != 0 {
		state.Jobs = slices.DeleteFunc(state.Jobs, func(j job.Job) bool { return j.Action == "clone" })
	}
	for i := range state.Jobs {
		j := &state.Jobs[i]
		if uid != 0 && !t.ownsJob(uid, *j) && (role == "Reseller" || j.Grant != "") {
			j.UID = 0
			j.Point = ""
		}
		j.CanCancel = (uid == 0 || j.UID == uid) && !committing(*j)
		j.Cron = nil
		j.DNS = nil
		j.DNSUndoHash = ""
		var undo func(job.State, string, uint32, time.Time) (job.Job, error)
		switch j.Action {
		case "restoreDNS":
			undo = t.dnsUndo
		case "restoreCron":
			undo = t.cronUndo
		case "restoreSSL":
			undo = t.sslUndo
		case "restoreMailRules":
			undo = t.routeUndo
		case "restoreForwarders":
			undo = t.forwardUndo
		case "restoreMailbox":
			undo = t.mailboxUndo
		case "restoreDBUser":
			undo = t.dbUserUndo
		case "restoreFTP":
			undo = t.ftpUndo
		}
		if undo != nil && !slices.ContainsFunc(state.Jobs, func(other job.Job) bool { return other.Active() && other.Parent == j.ID }) {
			_, err := undo(state, j.ID, uid, time.Now())
			j.CanUndo = err == nil
		}
		j.SSL, j.SSLUndoHash = nil, ""
		if j.Action == "restoreDatabase" && j.PrepareSwap || j.Action == "restoreDatabaseInPlace" {
			_, err := t.swapSource(state, j.ID, uid, j.Action == "restoreDatabaseInPlace", time.Now())
			if err == nil && !slices.ContainsFunc(state.Jobs, func(other job.Job) bool { return other.Active() && other.Parent == j.ID }) {
				j.CanSwap = j.Action == "restoreDatabase"
				j.CanUndo = j.Action == "restoreDatabaseInPlace"
			}
		}
		j.DBStamp = ""
		j.CloneBinding = ""
		if uid != 0 && (j.PrepareSwap || j.Action == "restoreDatabaseInPlace" || j.Action == "undoDatabase") && (!t.ownsJob(uid, *j) || !t.swapAccess(uid, state, database.DumpEngine(j.Path))) {
			j.Point, j.Path, j.Target, j.Result, j.LiveName, j.DBEngine, j.Tables, j.PrepareSwap = "", "", "", "", "", "", 0, false
		}
		j.DBUser = nil
		if uid != 0 && (j.Action == "restoreDBUser" || j.Action == "undoDBUser") && (j.UID != uid || !t.dbUserAccess(uid, state, j.DBEngine)) {
			j.Point, j.Target, j.DBEngine, j.DBCreated, j.DBGrants = "", "", "", false, 0
		}
		j.FTP, j.FTPUndoHash = nil, ""
		restricted := j.Mailbox != nil && j.Mailbox.Restrictions
		j.Mailbox = nil
		if uid != 0 && (j.Action == "restoreMailbox" || j.Action == "undoMailbox") && (!state.MailboxRecovery || !t.ownsJob(uid, *j) || restricted && !state.MailboxRestrictions) {
			j.Target, j.Point, j.MailboxCreated, j.RestrictionsApplied = "", "", false, false
		}
		if uid != 0 && (j.Action == "restoreForwarders" || j.Action == "undoForwarders") && (j.UID != uid || !state.ForwardRecovery && !state.DomainForwardRecovery || j.ForwardKinds.Address && !state.ForwardRecovery || j.ForwardKinds.Domain && !state.DomainForwardRecovery) {
			j.Point, j.Forwarded = "", 0
		}
		j.Routing = nil
		if uid != 0 && (j.Action == "restoreMailRules" || j.Action == "undoMailRules") && (!t.ownsJob(uid, *j) || !mail.Has(state.MailRules, j.RouteKind)) {
			j.Point, j.Parent, j.RouteKind, j.Routes = "", "", "", 0
		}
		j.Forward, j.ForwardKinds = nil, job.ForwardGrants{}
		if uid != 0 && (j.Action == "restoreFTP" || j.Action == "undoFTP") && (!state.FTPRecovery || j.UID != uid) {
			j.Target, j.Point, j.FTPCreated, j.FTPReset = "", "", false, false
		}
		if uid != 0 && (j.Action == "restoreSSL" || j.Action == "undoSSL") && (!state.SSLRecovery || j.UID != uid) {
			j.Target, j.Point = "", ""
		}
		if uid != 0 && (j.Action == "restoreCron" || j.Action == "undoCron") && (!state.CronRecovery || j.UID != uid) {
			j.Point = ""
		}
		if uid != 0 && (j.Action == "restoreDNS" || j.Action == "undoDNS") && (!state.DNSRecovery || j.UID != uid) {
			j.Target, j.Point, j.DNSChanges = "", "", 0
		}
		if j.Action == "prepareMail" && j.Messages > 0 {
			_, err := t.mailSource(state, j.ID, uid, time.Now())
			j.CanRestoreMail = err == nil
		}
		if j.Action == "previewFiles" || j.Action == "applyFiles" {
			undo := j.Action == "applyFiles"
			if _, err := t.fileSource(state, j.ID, uid, undo, time.Now()); err == nil {
				j.CanUndo = undo
				j.CanReview = !undo
			}
		}
		dbDenied := (j.Action == "downloadDatabase" || j.Action == "restoreDatabase") && !t.allowsExport(uid, state, j.Action, j.Path)
		j.CanFetch = j.UID == uid && (j.Action == "download" || j.Action == "downloadArchive" || j.Action == "downloadDatabase") && t.allowsExport(uid, state, j.Action, j.Path)
		j.Grant = ""
		if uid != 0 {
			if j.LockSet != "" {
				j.LockSet, j.Point = "", ""
			}
			j.Hooks = nil
			j.PlanID, j.PlanName, j.GroupVersion, j.GroupRun = "", "", "", ""
			j.GroupBytes, j.GroupFiles = 0, 0
			j.LimitMinutes = 0
			j.CleanupUser = ""
			if j.UID != uid {
				j.Conditions = nil
				if j.Action == "downloadArchive" && j.Target != "" {
					j.Point = ""
				}
				j.Format = ""
			}
		}
		if uid != 0 && (j.UID != uid || ((j.Action == "prepareMail" || j.Action == "restoreMail") && !state.MailRecovery) || dbDenied) {
			j.Target, j.Folder, j.Messages, j.Reused, j.MessageKey, j.Merge = "", "", 0, false, "", false
			j.Totals = nil
			j.Tables = 0
			j.Result = ""
			j.Path = ""
		}
		j.UID = 0
	}
	res.State = &state
	return res
}
