package main

import (
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Request is what a page or a program sends. Only the fields of its action matter.
type Request struct {
	OrphanDays                                  int             `json:",omitempty"`
	Deleted                                     *deletedRule    `json:",omitempty"`
	PreviousMark                                *Annotation     `json:",omitempty"`
	PinDays                                     int             `json:",omitempty"`
	Activity                                    *activityPolicy `json:",omitempty"`
	Choices                                     []historyChoice `json:",omitempty"`
	lease                                       *factorSession
	HistoryID                                   string          `json:",omitempty"`
	MailRules                                   routeFlags      `json:",omitzero"`
	Routing                                     *routeSelection `json:",omitempty"`
	MySQLReplace, PostgresReplace, PrepareSwap  bool
	LockDays                                    int    `json:",omitempty"`
	LockSet                                     string `json:",omitempty"`
	Encrypted                                   bool   `json:",omitempty"`
	Key                                         string `json:",omitempty"`
	comingBack                                  bool
	SavedFilter                                 *savedFilter `json:",omitempty"`
	Session                                     string       `json:",omitempty"`
	Auth                                        *factorInput `json:",omitempty"`
	DBUser                                      *dbUserSelection
	MySQLUsers, PostgresUsers                   bool
	Confirmation, Reviewed                      string
	Notices                                     *providerNotices
	Agree, AcknowledgePolicy                    bool
	Rules                                       resellerRules
	grant                                       string
	Delivery                                    *monitorDelivery
	Monitor                                     backupMonitor
	Hook                                        *hookDefinition
	Condition                                   *restoreCondition
	Acceptance                                  *conditionAcceptance
	Profile                                     *storagePolicy
	Location                                    *storageLocation `json:",omitempty"`
	Format                                      archiveFormat
	Forward                                     *forwardSelection
	ForwardRecovery, DomainForwardRecovery      bool
	Group                                       *GroupJob
	Tags                                        []string
	Engine                                      databaseEngine
	Mailbox                                     *mailboxSelection
	FTP                                         *ftpSelection
	FTPRecovery, MailboxRecovery                bool
	MailboxRestrictions                         bool
	SSL                                         *sslSelection
	SSLRecovery                                 bool
	Cron                                        *cronSelection
	CronRecovery                                bool
	DNS                                         *dnsSelection
	DNSRecovery                                 bool
	Enqueue                                     bool
	Priority                                    Priority
	QueuePolicy                                 QueuePolicy
	Limits                                      QueueLimits
	AcknowledgeMissingPins                      bool
	Approval                                    string
	Rebind                                      bool
	Plan                                        *BackupPlan
	PlanID                                      string
	Paged                                       bool
	Search, MessageKey                          string
	Cursor                                      uint32
	Merge                                       bool
	MailRecovery                                bool
	Target, Folder                              string
	OriginalRestore, Overwrite                  bool
	DatabaseRecovery                            bool
	PostgresRecovery                            bool
	Destination                                 string
	Reseller                                    bool
	ResellerApproval                            string
	AlertEmail                                  string
	Targets                                     []string
	Calendar                                    Calendar
	Retention                                   Retention
	Annotation                                  Annotation
	Action, Account, ID, Path, Schedule, Before string
	OnDemand                                    bool
}

var exportLimit = refuse(http.StatusConflict, "three downloads or previews are queued or ready. Cancel a waiting job or let an export expire")
var busy = refuse(http.StatusConflict, "another operation is in progress")
var rateLimit = refuse(http.StatusConflict, "on-demand backups are limited to one per hour")

func (t *Tenant) allowsExport(uid uint32, s State, action, p string) bool {
	if action == "downloadArchive" {
		return uid == 0 && p == "" || p == "homedir" && t.permits(uid, "download", true)
	}
	if action == "prepareMail" {
		return t.mailAccess(uid, s) && mailAddress(p) != ""
	}
	if action == "previewFiles" {
		return t.fileAccess(uid, s) && validPath(p) && homePath(p) && !managedMailPath(strings.TrimPrefix(p, "homedir/"))
	}
	if action == "restoreDatabase" || action == "downloadDatabase" {
		return t.databasePermission(uid, s, dumpEngine(p), action == "downloadDatabase")
	}
	return !(action == "copy" && t.repo.Directory != "") && allowedPath(uid, action, p) && (uid == 0 || t.permits(uid, action, true))
}

func (t *Tenant) request(q Request, uid uint32, role string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.state
	if t.retired || t.switching || t.managing && q.Action != "scheduled" {
		return busy
	}
	if role == "" || role == "Reseller" && (q.grant == "" || q.grant != t.grantStamp(uid) || t.storageRepo().role(uid) != "Reseller") {
		return denied
	}
	if t.repo.Held != nil {
		return onHold
	}
	var source Job
	var plan BackupPlan
	switch q.Action {
	case "resumeExpiry":
		if uid != 0 {
			return denied
		}
		if !s.ExpiryHold || q.ID != t.repo.Name {
			return invalid
		}
		if s.active() {
			return busy
		}
		if !q.AcknowledgeMissingPins {
			for id, note := range s.Notes {
				if note.at(now).Pinned && !hasPoint(s.Points, id) {
					return errors.New("unmatched recovery protections require review")
				}
			}
		}
		s.ExpiryHold = false
		return t.save(s)
	case "accountTags":
		if uid != 0 || t.repo.Directory != "" {
			return denied
		}
		if len(q.Tags) > 64 || !validLabels(q.Tags) {
			return invalid
		}
		s.Tags = normalized(q.Tags)
		return t.save(s)
	case "savePlan", "removePlan":
		if uid != 0 {
			return denied
		}
		if s.active() {
			return busy
		}
		var err error
		if q.Action == "removePlan" {
			s.Plans, err = removePlan(s.Plans, q.PlanID)
		} else if q.Plan == nil || q.Plan.ID != q.PlanID {
			err = invalid
		} else {
			s.Plans, err = changePlan(s.Plans, *q.Plan, t.repo.Directory != "")
		}
		if err != nil {
			return err
		}
		return t.save(s)
	case "annotate":
		if uid != 0 {
			return denied
		}
		if s.active() {
			return busy
		}
		if !hasPoint(s.Points, q.ID) {
			return invalid
		}
		next, err := s.Notes[q.ID].update(q.Annotation, q.PreviousMark, q.PinDays, now)
		if err != nil {
			return err
		}
		s.Notes = maps.Clone(s.Notes)
		if s.Notes == nil {
			s.Notes = make(map[string]Annotation)
		}
		if next == (Annotation{}) {
			delete(s.Notes, q.ID)
		} else {
			s.Notes[q.ID] = next
		}
		return t.save(s)
	case "policy":
		if uid != 0 {
			return denied
		}
		if q.Schedule != "" {
			stamp, err := time.Parse("15:04", q.Schedule)
			if err != nil || stamp.Format("15:04") != q.Schedule {
				return invalid
			}
		}
		if q.MySQLReplace && !q.DatabaseRecovery || q.PostgresReplace && !q.PostgresRecovery {
			return invalid
		}
		if q.MailboxRestrictions && !q.MailboxRecovery {
			return invalid
		}
		if t.repo.Directory != "" && (q.MailRules != (routeFlags{}) || q.OnDemand || q.DatabaseRecovery || q.PostgresRecovery || q.MySQLUsers || q.PostgresUsers || q.OriginalRestore || q.MailRecovery || q.DNSRecovery || q.CronRecovery || q.SSLRecovery || q.FTPRecovery || q.MailboxRecovery || q.ForwardRecovery || q.DomainForwardRecovery) {
			return invalid
		}
		if !q.Retention.validLock(q.LockDays) || q.LockDays < s.LockDays {
			return lockWindow
		}
		if !q.Format.valid() || !q.Retention.valid() || !q.Calendar.valid() || !validRecipient(q.AlertEmail) {
			return invalid
		}
		if s.active() {
			return busy
		}
		if !q.Monitor.valid() {
			return invalidMonitor
		}
		s.MonitorSince = monitorStart(s.Monitor, q.Monitor, s.MonitorSince, now)
		s.Monitor = q.Monitor
		s.AlertEmail = q.AlertEmail
		s.Calendar = q.Calendar
		s.Retention = q.Retention
		s.Format = q.Format
		s.LockDays = q.LockDays
		s.Schedule = q.Schedule
		s.OnDemand = q.OnDemand
		s.MySQLReplace, s.PostgresReplace = q.MySQLReplace, q.PostgresReplace
		s.DatabaseRecovery = q.DatabaseRecovery
		s.PostgresRecovery = q.PostgresRecovery
		s.DNSRecovery = q.DNSRecovery
		s.CronRecovery = q.CronRecovery
		s.SSLRecovery = q.SSLRecovery
		s.MySQLUsers, s.PostgresUsers = q.MySQLUsers, q.PostgresUsers
		s.FTPRecovery = q.FTPRecovery
		s.MailboxRecovery, s.MailboxRestrictions = q.MailboxRecovery, q.MailboxRestrictions
		s.MailRules = q.MailRules
		s.ForwardRecovery, s.DomainForwardRecovery = q.ForwardRecovery, q.DomainForwardRecovery
		s.MailRecovery = q.MailRecovery
		s.OriginalRestore = q.OriginalRestore
		return t.save(s)
	case "queuePolicy":
		if uid != 0 {
			return denied
		}
		if !q.QueuePolicy.valid() {
			return invalid
		}
		s.QueuePolicy = q.QueuePolicy
		return t.save(s)
	case "cancel", "priority", "pauseJob", "resumeJob", "retryNow":
		return t.changeJob(s, q, uid, now)
	case "backup":
		if s.Off {
			return accountOff
		}
		plan.Monitor = s.Monitor
		if q.PlanID != "" {
			if uid != 0 {
				return denied
			}
			var err error
			plan, err = s.plan(q.PlanID)
			if err != nil {
				return err
			}
			if plan.Disabled {
				return invalid
			}
		}
		if uid != 0 {
			if role == "Reseller" && !t.permits(uid, "backup", s.OnDemand) || role != "Reseller" && !s.OnDemand {
				return denied
			}
			if now.Sub(s.LastRequest) < time.Hour {
				return rateLimit
			}
			s.LastRequest = now
		}
	case "scheduled":
		if uid != 0 {
			return denied
		}
		if s.active() && !q.Enqueue {
			return busy
		}
		id, due := s.due(now)
		if !due || t.repo.missingAccount() {
			return nil
		}
		var err error
		plan, err = s.plan(id)
		if err != nil {
			return err
		}
	case "check", "index", "compact", "sync":
		if q.Action == "sync" && len(t.storageRepo().Copies) == 0 {
			return invalid
		}
		if uid != 0 {
			return denied
		}
	case "restoreMailRules", "undoMailRules":
		pick := q.Routing
		if pick == nil || !pick.Confirm || !digest.MatchString(pick.Revision) || len(pick.Selected) == 0 || len(pick.Selected) > maxRouteChanges {
			return invalid
		}
		if !t.routeAccess(uid, s, pick.Kind) {
			return denied
		}
		if q.Action == "undoMailRules" {
			var err error
			source, err = t.routeUndo(s, q.ID, uid, now)
			if err != nil {
				return err
			}
			if source.RouteKind != pick.Kind {
				return denied
			}
		} else if point, ok := findPoint(s.Points, q.ID); !ok || !point.MailRules.has(pick.Kind) || !point.supports(string(pick.Kind)) {
			return missing
		}
	case "restoreForwarders", "undoForwarders":
		if t.forwardAccess(uid, s) == (forwardGrants{}) {
			return denied
		}
		if q.Forward == nil || !q.Forward.Confirm || !digest.MatchString(q.Forward.Revision) || len(q.Forward.Selected) == 0 || len(q.Forward.Selected) > maxForwardChanges {
			return invalid
		}
		if q.Action == "undoForwarders" {
			var err error
			source, err = t.forwardUndo(s, q.ID, uid, now)
			if err != nil {
				return err
			}
		} else if p, ok := findPoint(s.Points, q.ID); !ok || !p.ForwardIndex || !p.supports("forwarders") {
			return missing
		}
	case "restoreMailbox":
		if !t.mailboxAccess(uid, s) || q.Mailbox != nil && q.Mailbox.Restrictions && !t.restrictionAccess(uid, s) {
			return denied
		}
		p, ok := findPoint(s.Points, q.ID)
		if !ok || !p.MailboxIndex || !p.supports("mailboxes") || !mailboxName(q.Target) || q.Mailbox == nil || !q.Mailbox.Confirm || !digest.MatchString(q.Mailbox.Revision) {
			return invalid
		}
	case "undoMailbox":
		var err error
		source, err = t.mailboxUndo(s, q.ID, uid, now)
		if err != nil {
			return err
		}
	case "restoreDBUser":
		if !t.dbUserAccess(uid, s, q.Engine) {
			return denied
		}
		p, ok := findPoint(s.Points, q.ID)
		if !ok || !p.hasDBUsers(q.Engine) || !q.Engine.login(t.repo.Name, q.Target) || q.DBUser == nil || !q.DBUser.Confirm || !digest.MatchString(q.DBUser.Revision) {
			return invalid
		}
	case "restoreDatabaseInPlace", "undoDatabase":
		var err error
		source, err = t.swapSource(s, q.ID, uid, q.Action == "undoDatabase", now)
		if err != nil {
			return err
		}
		if q.Confirmation != source.swapPair().Live || !digest.MatchString(q.Approval) || !q.Overwrite {
			return denied
		}
	case "undoDBUser":
		var err error
		source, err = t.dbUserUndo(s, q.ID, uid, now)
		if err != nil {
			return err
		}
	case "restoreFTP":
		if !t.ftpAccess(uid, s) {
			return denied
		}
		p, ok := findPoint(s.Points, q.ID)
		if !ok || !p.FTPIndex || !p.supports("ftp") || !ftpLogin(q.Target, t.repo.Name) || q.FTP == nil || !q.FTP.Confirm || !digest.MatchString(q.FTP.Revision) {
			return invalid
		}
	case "undoFTP":
		var err error
		source, err = t.ftpUndo(s, q.ID, uid, now)
		if err != nil {
			return err
		}
	case "restoreSSL":
		if !t.sslAccess(uid, s) {
			return denied
		}
		p, ok := findPoint(s.Points, q.ID)
		if !ok || !p.supports("ssl") || !zoneName(q.Target) || q.SSL == nil || !q.SSL.Confirm || !digest.MatchString(q.SSL.Fingerprint) || !digest.MatchString(q.SSL.Revision) {
			return invalid
		}
	case "undoSSL":
		var err error
		source, err = t.sslUndo(s, q.ID, uid, now)
		if err != nil {
			return err
		}
	case "restoreCron":
		if !t.cronAccess(uid, s) {
			return denied
		}
		point, ok := findPoint(s.Points, q.ID)
		if !ok || !point.supports("cron") || q.Cron == nil || !digest.MatchString(q.Cron.Revision) || !q.Cron.Confirm || q.Overwrite == (len(q.Cron.Selected) > 0) {
			return invalid
		}
	case "undoCron":
		var err error
		source, err = t.cronUndo(s, q.ID, uid, now)
		if err != nil {
			return err
		}
	case "restoreDNS":
		if !t.dnsAccess(uid, s) {
			return denied
		}
		point, ok := findPoint(s.Points, q.ID)
		if !ok || !point.supports("dns") || !zoneName(q.Target) || q.DNS == nil || !digest.MatchString(q.DNS.Revision) || len(q.DNS.Groups) == 0 {
			return invalid
		}
	case "undoDNS":
		var err error
		source, err = t.dnsUndo(s, q.ID, uid, now)
		if err != nil {
			return err
		}
	case "restoreMail":
		var err error
		source, err = t.mailSource(s, q.ID, uid, now)
		if err != nil {
			return err
		}
		if q.MessageKey != "" && (q.Folder == "" || !digest.MatchString(q.MessageKey)) {
			return invalid
		}
		if q.Merge && q.Target != mailAddress(source.Path) {
			return denied
		}
		if !validMailbox(q.Target) || q.Folder != "" && !safeFolder(q.Folder) {
			return invalid
		}
	case "applyFiles", "undoFiles":
		var err error
		source, err = t.fileSource(s, q.ID, uid, q.Action == "undoFiles", now)
		if err != nil {
			return err
		}
		if q.Action == "applyFiles" && (source.Totals == nil || source.Totals.Create+source.Totals.Folders == 0 && (!q.Overwrite || source.Totals.Replace == 0)) {
			return invalid
		}
	case "copy", "download", "downloadArchive", "restoreDatabase", "downloadDatabase", "previewFiles", "prepareMail":
		if q.PrepareSwap && (q.Action != "restoreDatabase" || !t.swapAccess(uid, s, dumpEngine(q.Path))) {
			return denied
		}
		if q.Action == "downloadArchive" && (q.Format == "" || !q.Format.valid()) {
			return invalid
		}
		if q.Action == "downloadArchive" || q.Action == "download" || q.Action == "downloadDatabase" || q.Action == "previewFiles" || q.Action == "prepareMail" {
			count := 0
			for _, j := range s.Jobs {
				if j.active() {
					switch j.Action {
					case "download", "downloadArchive", "downloadDatabase", "previewFiles", "prepareMail":
						count++
					}
					continue
				}
				if j.State != "Completed" || now.Sub(j.Finished) >= lifetime {
					continue
				}
				switch j.Action {
				case "download", "downloadArchive", "downloadDatabase":
					if _, err := os.Stat(filepath.Join(t.repo.Work, "download-"+j.ID)); !errors.Is(err, os.ErrNotExist) {
						count++
					}
				case "prepareMail":
					if _, err := os.Stat(filepath.Join(t.repo.Work, "maildata-"+j.ID)); err == nil {
						count++
					}
				case "previewFiles":
					if _, err := os.Stat(filepath.Join(t.repo.Work, "payload-"+j.ID)); err == nil {
						count++
					}
				}
			}
			if count >= 3 {
				return exportLimit
			}
		}
		if !t.allowsExport(uid, s, q.Action, q.Path) {
			return denied
		}
		if q.LockSet != "" {
			if uid != 0 || q.Action != "downloadArchive" || !digest.MatchString(q.LockSet) || !digest.MatchString(q.ID) {
				return denied
			}
			if q.Target != "" {
				if _, err := t.storageRepo().namedCopy(q.Target); err != nil {
					return err
				}
			}
			break
		}
		if q.Action == "downloadArchive" && q.Target != "" {
			if uid != 0 {
				return denied
			}
			if !digest.MatchString(q.ID) {
				return invalid
			}
			if _, err := t.storageRepo().namedCopy(q.Target); err != nil {
				return err
			}
			break
		}
		pt, ok := findPoint(s.Points, q.ID)
		if !ok || q.Action == "downloadArchive" && q.Path == "homedir" && !pt.files() || (q.Action == "restoreDatabase" || q.Action == "downloadDatabase") && !pt.supports(string(dumpEngine(q.Path))) {
			return invalid
		}
	default:
		return invalid
	}
	j := Job{ID: token(), Grant: q.grant, Action: q.Action, Created: now, State: "Queued", UID: uid, PlanID: plan.ID, PlanName: plan.Name}
	if source.ID != "" {
		j.Parent, j.Path, j.Point, j.Totals = source.ID, source.Path, source.Point, source.Totals
		switch q.Action {
		case "undoMailRules":
			j.Point, j.Routing, j.RouteKind = "", q.Routing, q.Routing.Kind
		case "undoForwarders":
			j.Point, j.Forward = "", q.Forward
		case "restoreDatabaseInPlace", "undoDatabase":
			p := source.swapPair()
			j.Target, j.Result, j.DBEngine, j.DBStamp = p.Live, p.Copy, p.Engine, q.Approval
		case "undoDBUser":
			j.Target, j.DBEngine = source.Target, source.DBEngine
		case "undoDNS", "undoCron", "undoSSL", "undoMailbox", "undoFTP":
			j.Target = source.Target
			j.Point = ""
		case "restoreMail":
			j.Target, j.Folder, j.Merge, j.MessageKey = q.Target, q.Folder, q.Merge, q.MessageKey
		case "applyFiles":
			j.Overwrite, j.Result = q.Overwrite, undoPrefix+j.ID
		case "undoFiles":
			j.Overwrite, j.Result = source.Overwrite, source.Result
		}
	} else if q.Action == "restoreMailRules" {
		j.Point, j.Routing, j.RouteKind = q.ID, q.Routing, q.Routing.Kind
	} else if q.Action == "restoreForwarders" {
		j.Point, j.Forward = q.ID, q.Forward
	} else if q.Action == "restoreMailbox" {
		j.Point, j.Target, j.Mailbox = q.ID, q.Target, q.Mailbox
	} else if q.Action == "restoreDBUser" {
		j.Point, j.Target, j.DBEngine, j.DBUser = q.ID, q.Target, q.Engine, q.DBUser
	} else if q.Action == "restoreFTP" {
		j.Point, j.Target, j.FTP = q.ID, q.Target, q.FTP
	} else if q.Action == "restoreSSL" {
		j.Point, j.Target, j.SSL = q.ID, q.Target, q.SSL
	} else if q.Action == "restoreCron" {
		j.Point, j.Overwrite, j.Cron = q.ID, q.Overwrite, q.Cron
	} else if q.Action == "restoreDNS" {
		j.Point, j.Target, j.Overwrite, j.DNS = q.ID, q.Target, q.Overwrite, q.DNS
	} else if q.Action == "downloadArchive" {
		j.Point, j.Path, j.Format, j.Target = q.ID, q.Path, q.Format, q.Target
		j.LockSet = q.LockSet
	} else if q.Action == "copy" || q.Action == "download" || q.Action == "restoreDatabase" || q.Action == "downloadDatabase" || q.Action == "previewFiles" || q.Action == "prepareMail" {
		j.PrepareSwap = q.PrepareSwap
		j.Path = q.Path
		j.Point = q.ID
	}
	j.configure(s.QueuePolicy, plan)
	if err := s.enqueue(j, q.Enqueue); err != nil {
		return err
	}
	if err := t.acceptConditions(&s.Jobs[0], q, role, now); err != nil {
		return err
	}
	return t.save(s)
}
