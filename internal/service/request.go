package service

import (
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/database"
	"thebackup/internal/files"
	"thebackup/internal/ftp"
	"thebackup/internal/groups"
	"thebackup/internal/hooks"
	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/mfa"
	"thebackup/internal/monitor"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// Request is what a page or a program sends. Only the fields of its action matter.
type Request struct {
	OrphanDays                                  int                 `json:",omitempty"`
	Deleted                                     *deletedRule        `json:",omitempty"`
	PreviousMark                                *plan.Annotation    `json:",omitempty"`
	PinDays                                     int                 `json:",omitempty"`
	Activity                                    *job.ActivityPolicy `json:",omitempty"`
	Choices                                     []historyChoice     `json:",omitempty"`
	lease                                       *mfa.Session
	HistoryID                                   string              `json:",omitempty"`
	MailRules                                   plan.RouteFlags     `json:",omitzero"`
	Routing                                     *job.RouteSelection `json:",omitempty"`
	MySQLReplace, PostgresReplace, PrepareSwap  bool
	LockDays                                    int    `json:",omitempty"`
	LockSet                                     string `json:",omitempty"`
	Encrypted                                   bool   `json:",omitempty"`
	Key                                         string `json:",omitempty"`
	comingBack                                  bool
	SavedFilter                                 *groups.SavedFilter `json:",omitempty"`
	Session                                     string              `json:",omitempty"`
	Auth                                        *mfa.Input          `json:",omitempty"`
	DBUser                                      *job.DBUserSelection
	MySQLUsers, PostgresUsers                   bool
	Confirmation, Reviewed                      string
	Notices                                     *access.ProviderNotices
	Agree, AcknowledgePolicy                    bool
	Rules                                       account.ResellerRules
	grant                                       string
	Delivery                                    *monitor.Delivery
	Monitor                                     plan.BackupMonitor
	Hook                                        *hooks.Definition
	Condition                                   *access.RestoreCondition
	Acceptance                                  *access.ConditionAcceptance
	Profile                                     *storage.Policy
	Location                                    *storage.Location `json:",omitempty"`
	Format                                      plan.ArchiveFormat
	Forward                                     *job.ForwardSelection
	ForwardRecovery, DomainForwardRecovery      bool
	Group                                       *groups.GroupJob
	Tags                                        []string
	Engine                                      plan.DatabaseEngine
	Mailbox                                     *job.MailboxSelection
	FTP                                         *job.FTPSelection
	FTPRecovery, MailboxRecovery                bool
	MailboxRestrictions                         bool
	SSL                                         *job.SSLSelection
	SSLRecovery                                 bool
	Cron                                        *job.CronSelection
	CronRecovery                                bool
	DNS                                         *job.DNSSelection
	DNSRecovery                                 bool
	Enqueue                                     bool
	Priority                                    plan.Priority
	QueuePolicy                                 plan.QueuePolicy
	Limits                                      plan.QueueLimits
	AcknowledgeMissingPins                      bool
	Approval                                    string
	Rebind                                      bool
	Plan                                        *plan.BackupPlan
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
	Calendar                                    plan.Calendar
	Retention                                   plan.Retention
	Annotation                                  plan.Annotation
	Action, Account, ID, Path, Schedule, Before string
	OnDemand                                    bool
}

var exportLimit = refuse.New(http.StatusConflict, "three downloads or previews are queued or ready. Cancel a waiting job or let an export expire")
var rateLimit = refuse.New(http.StatusConflict, "on-demand backups are limited to one per hour")

func (t *Tenant) allowsExport(uid uint32, s job.State, action, p string) bool {
	if action == "downloadArchive" {
		return uid == 0 && p == "" || p == "homedir" && t.permits(uid, "download", true)
	}
	if action == "prepareMail" {
		return t.mailAccess(uid, s) && mail.Address(p) != ""
	}
	if action == "previewFiles" {
		return t.fileAccess(uid, s) && system.ValidPath(p) && system.HomePath(p) && !files.ManagedMailPath(strings.TrimPrefix(p, "homedir/"))
	}
	if action == "restoreDatabase" || action == "downloadDatabase" {
		return t.databasePermission(uid, s, database.DumpEngine(p), action == "downloadDatabase")
	}
	return !(action == "copy" && t.repo.Directory != "") && storage.AllowedPath(uid, action, p) && (uid == 0 || t.permits(uid, action, true))
}

func (t *Tenant) request(q Request, uid uint32, role string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.state
	if t.retired || t.switching || t.managing && q.Action != "scheduled" {
		return refuse.Busy
	}
	if role == "" || role == "Reseller" && (q.grant == "" || q.grant != t.grantStamp(uid) || t.storageRepo().Role(uid) != "Reseller") {
		return refuse.Denied
	}
	if t.repo.Held != nil {
		return account.OnHold
	}
	var source job.Job
	var item plan.BackupPlan
	switch q.Action {
	case "resumeExpiry":
		if uid != 0 {
			return refuse.Denied
		}
		if !s.ExpiryHold || q.ID != t.repo.Name {
			return refuse.Invalid
		}
		if active(s) {
			return refuse.Busy
		}
		if !q.AcknowledgeMissingPins {
			for id, note := range s.Notes {
				if note.At(now).Pinned && !storage.HasPoint(s.Points, id) {
					return errors.New("unmatched recovery protections require review")
				}
			}
		}
		s.ExpiryHold = false
		return t.save(s)
	case "accountTags":
		if uid != 0 || t.repo.Directory != "" {
			return refuse.Denied
		}
		if len(q.Tags) > 64 || !plan.ValidLabels(q.Tags) {
			return refuse.Invalid
		}
		s.Tags = plan.Normalized(q.Tags)
		return t.save(s)
	case "savePlan", "removePlan":
		if uid != 0 {
			return refuse.Denied
		}
		if active(s) {
			return refuse.Busy
		}
		var err error
		if q.Action == "removePlan" {
			s.Plans, err = plan.RemovePlan(s.Plans, q.PlanID)
		} else if q.Plan == nil || q.Plan.ID != q.PlanID {
			err = refuse.Invalid
		} else {
			s.Plans, err = plan.ChangePlan(s.Plans, *q.Plan, t.repo.Directory != "")
		}
		if err != nil {
			return err
		}
		return t.save(s)
	case "annotate":
		if uid != 0 {
			return refuse.Denied
		}
		if active(s) {
			return refuse.Busy
		}
		if !storage.HasPoint(s.Points, q.ID) {
			return refuse.Invalid
		}
		next, err := job.Update(s.Notes[q.ID], q.Annotation, q.PreviousMark, q.PinDays, now)
		if err != nil {
			return err
		}
		s.Notes = maps.Clone(s.Notes)
		if s.Notes == nil {
			s.Notes = make(map[string]plan.Annotation)
		}
		if next == (plan.Annotation{}) {
			delete(s.Notes, q.ID)
		} else {
			s.Notes[q.ID] = next
		}
		return t.save(s)
	case "policy":
		if uid != 0 {
			return refuse.Denied
		}
		if q.Schedule != "" {
			stamp, err := time.Parse("15:04", q.Schedule)
			if err != nil || stamp.Format("15:04") != q.Schedule {
				return refuse.Invalid
			}
		}
		if q.MySQLReplace && !q.DatabaseRecovery || q.PostgresReplace && !q.PostgresRecovery {
			return refuse.Invalid
		}
		if q.MailboxRestrictions && !q.MailboxRecovery {
			return refuse.Invalid
		}
		if t.repo.Directory != "" && (q.MailRules != (plan.RouteFlags{}) || q.OnDemand || q.DatabaseRecovery || q.PostgresRecovery || q.MySQLUsers || q.PostgresUsers || q.OriginalRestore || q.MailRecovery || q.DNSRecovery || q.CronRecovery || q.SSLRecovery || q.FTPRecovery || q.MailboxRecovery || q.ForwardRecovery || q.DomainForwardRecovery) {
			return refuse.Invalid
		}
		if !q.Retention.ValidLock(q.LockDays) || q.LockDays < s.LockDays {
			return plan.LockWindow
		}
		if !q.Format.Valid() || !q.Retention.Valid() || !q.Calendar.Valid() || !plan.ValidRecipient(q.AlertEmail) {
			return refuse.Invalid
		}
		if active(s) {
			return refuse.Busy
		}
		if !q.Monitor.Valid() {
			return plan.InvalidMonitor
		}
		s.MonitorSince = plan.MonitorStart(s.Monitor, q.Monitor, s.MonitorSince, now)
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
			return refuse.Denied
		}
		if !q.QueuePolicy.Valid() {
			return refuse.Invalid
		}
		s.QueuePolicy = q.QueuePolicy
		return t.save(s)
	case "cancel", "priority", "pauseJob", "resumeJob", "retryNow":
		return t.changeJob(s, q, uid, now)
	case "backup":
		if s.Off {
			return accountOff
		}
		item.Monitor = s.Monitor
		if q.PlanID != "" {
			if uid != 0 {
				return refuse.Denied
			}
			var err error
			item, err = s.Plan(q.PlanID)
			if err != nil {
				return err
			}
			if item.Disabled {
				return refuse.Invalid
			}
		}
		if uid != 0 {
			if role == "Reseller" && !t.permits(uid, "backup", s.OnDemand) || role != "Reseller" && !s.OnDemand {
				return refuse.Denied
			}
			if now.Sub(s.LastRequest) < time.Hour {
				return rateLimit
			}
			s.LastRequest = now
		}
	case "scheduled":
		if uid != 0 {
			return refuse.Denied
		}
		if active(s) && !q.Enqueue {
			return refuse.Busy
		}
		id, due := s.Due(now)
		if !due || t.repo.MissingAccount() {
			return nil
		}
		var err error
		item, err = s.Plan(id)
		if err != nil {
			return err
		}
	case "check", "index", "compact", "sync":
		if q.Action == "sync" && len(t.storageRepo().Copies) == 0 {
			return refuse.Invalid
		}
		if uid != 0 {
			return refuse.Denied
		}
	case "restoreMailRules", "undoMailRules":
		pick := q.Routing
		if pick == nil || !pick.Confirm || !system.Digest.MatchString(pick.Revision) || len(pick.Selected) == 0 || len(pick.Selected) > mail.MaxRouteChanges {
			return refuse.Invalid
		}
		if !t.routeAccess(uid, s, pick.Kind) {
			return refuse.Denied
		}
		if q.Action == "undoMailRules" {
			var err error
			source, err = t.routeUndo(s, q.ID, uid, now)
			if err != nil {
				return err
			}
			if source.RouteKind != pick.Kind {
				return refuse.Denied
			}
		} else if point, ok := storage.FindPoint(s.Points, q.ID); !ok || !mail.Has(point.MailRules, pick.Kind) || !point.Supports(string(pick.Kind)) {
			return refuse.Missing
		}
	case "restoreForwarders", "undoForwarders":
		if t.forwardAccess(uid, s) == (job.ForwardGrants{}) {
			return refuse.Denied
		}
		if q.Forward == nil || !q.Forward.Confirm || !system.Digest.MatchString(q.Forward.Revision) || len(q.Forward.Selected) == 0 || len(q.Forward.Selected) > mail.MaxForwardChanges {
			return refuse.Invalid
		}
		if q.Action == "undoForwarders" {
			var err error
			source, err = t.forwardUndo(s, q.ID, uid, now)
			if err != nil {
				return err
			}
		} else if p, ok := storage.FindPoint(s.Points, q.ID); !ok || !p.ForwardIndex || !p.Supports("forwarders") {
			return refuse.Missing
		}
	case "restoreMailbox":
		if !t.mailboxAccess(uid, s) || q.Mailbox != nil && q.Mailbox.Restrictions && !t.restrictionAccess(uid, s) {
			return refuse.Denied
		}
		p, ok := storage.FindPoint(s.Points, q.ID)
		if !ok || !p.MailboxIndex || !p.Supports("mailboxes") || !mail.MailboxName(q.Target) || q.Mailbox == nil || !q.Mailbox.Confirm || !system.Digest.MatchString(q.Mailbox.Revision) {
			return refuse.Invalid
		}
	case "undoMailbox":
		var err error
		source, err = t.mailboxUndo(s, q.ID, uid, now)
		if err != nil {
			return err
		}
	case "restoreDBUser":
		if !t.dbUserAccess(uid, s, q.Engine) {
			return refuse.Denied
		}
		p, ok := storage.FindPoint(s.Points, q.ID)
		if !ok || !database.HasDBUsers(p, q.Engine) || !database.Login(q.Engine, t.repo.Name, q.Target) || q.DBUser == nil || !q.DBUser.Confirm || !system.Digest.MatchString(q.DBUser.Revision) {
			return refuse.Invalid
		}
	case "restoreDatabaseInPlace", "undoDatabase":
		var err error
		source, err = t.swapSource(s, q.ID, uid, q.Action == "undoDatabase", now)
		if err != nil {
			return err
		}
		if q.Confirmation != database.SwapPair(source).Live || !system.Digest.MatchString(q.Approval) || !q.Overwrite {
			return refuse.Denied
		}
	case "undoDBUser":
		var err error
		source, err = t.dbUserUndo(s, q.ID, uid, now)
		if err != nil {
			return err
		}
	case "restoreFTP":
		if !t.ftpAccess(uid, s) {
			return refuse.Denied
		}
		p, ok := storage.FindPoint(s.Points, q.ID)
		if !ok || !p.FTPIndex || !p.Supports("ftp") || !ftp.Login(q.Target, t.repo.Name) || q.FTP == nil || !q.FTP.Confirm || !system.Digest.MatchString(q.FTP.Revision) {
			return refuse.Invalid
		}
	case "undoFTP":
		var err error
		source, err = t.ftpUndo(s, q.ID, uid, now)
		if err != nil {
			return err
		}
	case "restoreSSL":
		if !t.sslAccess(uid, s) {
			return refuse.Denied
		}
		p, ok := storage.FindPoint(s.Points, q.ID)
		if !ok || !p.Supports("ssl") || !plan.ZoneName(q.Target) || q.SSL == nil || !q.SSL.Confirm || !system.Digest.MatchString(q.SSL.Fingerprint) || !system.Digest.MatchString(q.SSL.Revision) {
			return refuse.Invalid
		}
	case "undoSSL":
		var err error
		source, err = t.sslUndo(s, q.ID, uid, now)
		if err != nil {
			return err
		}
	case "restoreCron":
		if !t.cronAccess(uid, s) {
			return refuse.Denied
		}
		point, ok := storage.FindPoint(s.Points, q.ID)
		if !ok || !point.Supports("cron") || q.Cron == nil || !system.Digest.MatchString(q.Cron.Revision) || !q.Cron.Confirm || q.Overwrite == (len(q.Cron.Selected) > 0) {
			return refuse.Invalid
		}
	case "undoCron":
		var err error
		source, err = t.cronUndo(s, q.ID, uid, now)
		if err != nil {
			return err
		}
	case "restoreDNS":
		if !t.dnsAccess(uid, s) {
			return refuse.Denied
		}
		point, ok := storage.FindPoint(s.Points, q.ID)
		if !ok || !point.Supports("dns") || !plan.ZoneName(q.Target) || q.DNS == nil || !system.Digest.MatchString(q.DNS.Revision) || len(q.DNS.Groups) == 0 {
			return refuse.Invalid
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
		if q.MessageKey != "" && (q.Folder == "" || !system.Digest.MatchString(q.MessageKey)) {
			return refuse.Invalid
		}
		if q.Merge && q.Target != mail.Address(source.Path) {
			return refuse.Denied
		}
		if !mail.ValidMailbox(q.Target) || q.Folder != "" && !mail.SafeFolder(q.Folder) {
			return refuse.Invalid
		}
	case "applyFiles", "undoFiles":
		var err error
		source, err = t.fileSource(s, q.ID, uid, q.Action == "undoFiles", now)
		if err != nil {
			return err
		}
		if q.Action == "applyFiles" && (source.Totals == nil || source.Totals.Create+source.Totals.Folders == 0 && (!q.Overwrite || source.Totals.Replace == 0)) {
			return refuse.Invalid
		}
	case "copy", "download", "downloadArchive", "restoreDatabase", "downloadDatabase", "previewFiles", "prepareMail":
		if q.PrepareSwap && (q.Action != "restoreDatabase" || !t.swapAccess(uid, s, database.DumpEngine(q.Path))) {
			return refuse.Denied
		}
		if q.Action == "downloadArchive" && (q.Format == "" || !q.Format.Valid()) {
			return refuse.Invalid
		}
		if q.Action == "downloadArchive" || q.Action == "download" || q.Action == "downloadDatabase" || q.Action == "previewFiles" || q.Action == "prepareMail" {
			count := 0
			for _, j := range s.Jobs {
				if j.Active() {
					switch j.Action {
					case "download", "downloadArchive", "downloadDatabase", "previewFiles", "prepareMail":
						count++
					}
					continue
				}
				if j.State != "Completed" || now.Sub(j.Finished) >= job.Lifetime {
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
			return refuse.Denied
		}
		if q.LockSet != "" {
			if uid != 0 || q.Action != "downloadArchive" || !system.Digest.MatchString(q.LockSet) || !system.Digest.MatchString(q.ID) {
				return refuse.Denied
			}
			if q.Target != "" {
				if _, err := t.storageRepo().NamedCopy(q.Target); err != nil {
					return err
				}
			}
			break
		}
		if q.Action == "downloadArchive" && q.Target != "" {
			if uid != 0 {
				return refuse.Denied
			}
			if !system.Digest.MatchString(q.ID) {
				return refuse.Invalid
			}
			if _, err := t.storageRepo().NamedCopy(q.Target); err != nil {
				return err
			}
			break
		}
		pt, ok := storage.FindPoint(s.Points, q.ID)
		if !ok || q.Action == "downloadArchive" && q.Path == "homedir" && !pt.HasFiles() || (q.Action == "restoreDatabase" || q.Action == "downloadDatabase") && !pt.Supports(string(database.DumpEngine(q.Path))) {
			return refuse.Invalid
		}
	default:
		return refuse.Invalid
	}
	j := job.Job{ID: system.Token(), Grant: q.grant, Action: q.Action, Created: now, State: "Queued", UID: uid, PlanID: item.ID, PlanName: item.Name}
	if source.ID != "" {
		j.Parent, j.Path, j.Point, j.Totals = source.ID, source.Path, source.Point, source.Totals
		switch q.Action {
		case "undoMailRules":
			j.Point, j.Routing, j.RouteKind = "", q.Routing, q.Routing.Kind
		case "undoForwarders":
			j.Point, j.Forward = "", q.Forward
		case "restoreDatabaseInPlace", "undoDatabase":
			p := database.SwapPair(source)
			j.Target, j.Result, j.DBEngine, j.DBStamp = p.Live, p.Copy, p.Engine, q.Approval
		case "undoDBUser":
			j.Target, j.DBEngine = source.Target, source.DBEngine
		case "undoDNS", "undoCron", "undoSSL", "undoMailbox", "undoFTP":
			j.Target = source.Target
			j.Point = ""
		case "restoreMail":
			j.Target, j.Folder, j.Merge, j.MessageKey = q.Target, q.Folder, q.Merge, q.MessageKey
		case "applyFiles":
			j.Overwrite, j.Result = q.Overwrite, files.UndoPrefix+j.ID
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
	configure(&j, s.QueuePolicy, item)
	if err := enqueue(&s, j, q.Enqueue); err != nil {
		return err
	}
	if err := t.acceptConditions(&s.Jobs[0], q, role, now); err != nil {
		return err
	}
	return t.save(s)
}
