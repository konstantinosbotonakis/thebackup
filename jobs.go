package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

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
type Job struct {
	GroupRun                               string `json:",omitempty"`
	GroupBytes, GroupFiles                 int64  `json:",omitempty"`
	groupGate                              *atomic.Uint32
	RouteKind                              routeKind         `json:",omitempty"`
	Routing                                *routeSelection   `json:",omitempty"`
	Routes                                 int               `json:",omitempty"`
	CloneBinding                           string            `json:",omitempty"`
	Clone                                  *cloneStats       `json:",omitempty"`
	PrepareSwap, CanSwap                   bool              `json:",omitempty"`
	DBStamp                                string            `json:",omitempty"`
	LockSet                                string            `json:",omitempty"`
	DBUser                                 *dbUserSelection  `json:",omitempty"`
	DBEngine                               databaseEngine    `json:",omitempty"`
	DBCreated                              bool              `json:",omitempty"`
	DBGrants                               int               `json:",omitempty"`
	Grant                                  string            `json:",omitempty"`
	LimitMinutes                           int               `json:",omitempty"`
	Hooks                                  []hookReport      `json:",omitempty"`
	Conditions                             *conditionReceipt `json:",omitempty"`
	Format                                 archiveFormat     `json:",omitempty"`
	Forward                                *forwardSelection `json:",omitempty"`
	ForwardKinds                           forwardGrants     `json:",omitzero"`
	Forwarded                              int               `json:",omitempty"`
	GroupVersion                           string            `json:",omitempty"`
	Mailbox                                *mailboxSelection `json:",omitempty"`
	RestrictionsApplied                    bool              `json:",omitempty"`
	MailboxCreated                         bool              `json:",omitempty"`
	FTP                                    *ftpSelection     `json:",omitempty"`
	FTPUndoHash                            string            `json:",omitempty"`
	FTPCreated, FTPReset                   bool              `json:",omitempty"`
	SSL                                    *sslSelection     `json:",omitempty"`
	SSLUndoHash                            string            `json:",omitempty"`
	Cron                                   *cronSelection    `json:",omitempty"`
	DNS                                    *dnsSelection     `json:",omitempty"`
	DNSUndoHash                            string            `json:",omitempty"`
	DNSChanges                             int               `json:",omitempty"`
	Priority                               Priority          `json:",omitempty"`
	Attempt, RetryLimit, DelaySeconds      int               `json:",omitempty"`
	Paused                                 bool              `json:",omitempty"`
	Unconfirmed                            bool              `json:",omitempty"`
	Return                                 bool              `json:",omitempty"` // Activate after creation.
	Started, RetryAt                       time.Time
	Stage, Problem                         string      `json:",omitempty"`
	PlanID, PlanName                       string      `json:",omitempty"`
	MessageKey                             string      `json:",omitempty"`
	Merge                                  bool        `json:",omitempty"`
	Target, Folder                         string      `json:",omitempty"`
	Messages                               int         `json:",omitempty"`
	Reused, CanRestoreMail                 bool        `json:",omitempty"`
	Parent                                 string      `json:",omitempty"`
	Overwrite, CanReview, CanUndo          bool        `json:",omitempty"`
	Totals                                 *fileTotals `json:",omitempty"`
	Tables                                 int         `json:",omitempty"`
	CleanupUser                            string      `json:",omitempty"`
	CanCancel, CanFetch                    bool        `json:",omitempty"`
	ID, Action, Point, Path, State, Result string
	UID                                    uint32
	Created, Finished                      time.Time
}
type cloneStamp struct {
	Version string
	Time    time.Time
}
type State struct {
	Off                                    bool                  `json:",omitempty"` // No new backups.
	Copied                                 map[string]time.Time  `json:",omitempty"`
	RoutingEpoch                           map[routeKind]string  `json:",omitempty"`
	MailRules                              routeFlags            `json:",omitzero"`
	LastClone                              map[string]cloneStamp `json:",omitempty"`
	MySQLReplace, PostgresReplace          bool                  `json:",omitempty"`
	LockDays                               int                   `json:",omitempty"`
	MySQLUsers, PostgresUsers              bool
	Monitor                                backupMonitor `json:",omitzero"`
	MonitorSince                           time.Time     `json:",omitzero"`
	Format                                 archiveFormat `json:",omitempty"`
	ForwardRecovery, DomainForwardRecovery bool
	GroupSlots                             map[string]string `json:",omitempty"`
	Tags                                   []string          `json:",omitempty"`
	FTPRecovery, MailboxRecovery           bool
	MailboxRestrictions                    bool
	SSLRecovery                            bool
	CronRecovery                           bool
	DNSRecovery                            bool
	QueuePolicy                            QueuePolicy
	RecoveredFrom                          string       `json:",omitempty"`
	ExpiryHold                             bool         `json:",omitempty"`
	NextSchedule                           string       `json:",omitempty"`
	Plans                                  []BackupPlan `json:",omitempty"`
	MailRecovery                           bool
	OriginalRestore                        bool
	DatabaseRecovery                       bool
	PostgresRecovery                       bool
	AlertEmail                             string
	LastAlert                              time.Time
	Calendar                               Calendar
	Retention                              Retention
	Notes                                  map[string]Annotation
	Points                                 []Point
	Jobs                                   []Job
	Schedule, LastScheduled                string
	OnDemand                               bool
	LastRequest, Checked, Indexed          time.Time
}
type Tenant struct {
	orphanID                     string
	resellers                    *resellerStore
	monitors                     *monitorService
	hooks                        *hookStore
	conditions                   *conditionStore
	tickets                      map[string]conditionTicket
	storage                      atomic.Pointer[Account]
	managing, switching, retired bool
	groups                       *groupStore
	repo                         Repository
	mu                           sync.Mutex
	state                        State
	cancel                       context.CancelFunc
	browsing                     chan struct{}
	previewWaiting               atomic.Bool
}
type Service struct {
	deleted     deletedStore
	newAccounts newAccountStore
	pilot       pilotAccounts
	orphans     orphanStore
	activity    activityStore
	runs        runStore
	mailPages   mailboxCache
	factors     *mfaStore
	notices     noticeStore
	resellers   resellerStore
	monitors    monitorService
	hooks       hookStore
	conditions  conditionStore
	groups      groupStore
	queueMu     sync.Mutex
	limits      QueueLimits
	vaultWake   chan struct{}
	registryMu  sync.Mutex
	tenants     map[string]*Tenant
	wake        chan struct{}
	reads       chan struct{}
	readers     readSlots
}

var exportLimit = errors.New("three downloads or previews are queued or ready. Cancel a waiting job or let an export expire")
var busy = errors.New("another operation is in progress")
var rateLimit = errors.New("on-demand backups are limited to one per hour")

const lifetime = 30 * time.Minute

var transient = regexp.MustCompile(`^(capture|export|cronwork|s3restore)-[0-9]+$`)

func openTenant(r Repository) (*Tenant, error) {
	if r.Held != nil {
		return openHeld(r)
	}
	// Only the daemon owns these random staging paths. Offline recoveries
	// and completed downloads have separate names and lifetimes.
	files, err := os.ReadDir(r.Work)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if transient.MatchString(f.Name()) {
			if err = os.RemoveAll(filepath.Join(r.Work, f.Name())); err != nil {
				return nil, err
			}
		}
	}
	t := &Tenant{repo: r, browsing: make(chan struct{}, 1)}
	data, err := os.ReadFile(filepath.Join(r.Work, "state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return t, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &t.state); err != nil {
		return nil, err
	}
	interrupted := false
	for i := range t.state.Jobs {
		j := &t.state.Jobs[i]
		for k := range j.Hooks {
			h := &j.Hooks[k]
			if h.Status == "Running" || h.Status == "Waiting" {
				h.Status = "Interrupted"
				interrupted = true
			}
		}
		if j.State != "Running" {
			// An earlier cleanup failed. The login still exists.
			if j.Action == "restoreDatabase" && j.CleanupUser != "" && !j.active() {
				if err := r.revoke(context.Background(), j, ""); err != nil {
					log.Printf("job %s still needs database login cleanup: %v", j.ID, err)
				} else {
					interrupted = true
				}
			}
			continue
		}
		interrupted = true
		j.State = "Interrupted"
		j.DBUser = nil
		j.Problem = "Service stopped during the operation. Check the result before starting again."
		if j.capture() {
			j.Unconfirmed = true
			j.Problem = "Service stopped during backup. Refresh the catalogue and check secondary copies before starting again."
		}
		if j.Stage == "applyCron" {
			j.Unconfirmed = true
			j.Problem = "Service stopped during cron recovery. Check the current table before taking further action."
		}
		if j.Stage == "applySSL" {
			j.Unconfirmed = true
			j.Problem = "Service stopped during certificate installation. Check the website over HTTPS before starting another restore."
		}
		if j.Stage == "applyRouting" {
			j.Unconfirmed = true
			j.Problem = routeUnverified.Error()
		}
		if j.Stage == "applyForwarders" {
			j.Unconfirmed = true
			j.Problem = "Service stopped during a forwarding change. Review the live forwarders before trying again."
		}
		if j.Stage == "applyMailbox" {
			j.Unconfirmed = true
			j.Problem = "Service stopped during mailbox recovery. Check the address, quota, restrictions and any pending delivery block before trying again."
		}
		if j.Stage == "applyClone" {
			j.Unconfirmed = true
			j.Problem = cloneUnconfirmed.Error()
		}
		if j.Stage == "applyDatabase" {
			j.Unconfirmed = true
			j.Problem = dbSwapUnknown.Error()
		}
		if j.Stage == "applyDBUser" {
			j.Unconfirmed = true
			j.Problem = dbUsersUnconfirmed.Error()
		}
		if j.Stage == "applyFTP" {
			j.Unconfirmed = true
			j.Problem = "Service stopped during FTP recovery. Check the login, directory and quota in cPanel before trying again."
		}
		if j.Action == "restoreDatabase" && j.CleanupUser != "" {
			if err := r.revoke(context.Background(), j, ""); err != nil {
				log.Printf("interrupted job %s needs database login cleanup", j.ID)
			}
		}
		j.Finished = time.Now()
	}
	if interrupted {
		if err := t.save(t.state); err != nil {
			return nil, err
		}
	}
	return t, nil
}

func (t *Tenant) save(s State) error {
	if t.retired {
		return onHold
	}
	if t.repo.Held != nil {
		if err := writeJSON(t.repo.recoveryJournal(), s.Jobs); err != nil {
			return err
		}
		t.state = s
		return nil
	}
	if err := writeJSON(filepath.Join(t.repo.Work, "state.json"), s); err != nil {
		return err
	}
	t.state = s
	if t.monitors != nil {
		t.monitors.signal()
	}
	return nil
}

func (t *Tenant) view() State {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state
}

func (s *Service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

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
		updated, err := s.changePlan(q, t.repo.Directory != "")
		if err != nil {
			return err
		}
		return t.save(updated)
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
		next, err := s.Notes[q.ID].update(q, now)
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

func (r Repository) prepareArchive(ctx context.Context, j *Job, pt Point) error {
	tmp, err := os.CreateTemp(r.Work, "export-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	j.Result, err = r.archiveTo(ctx, pt, j.Format, j.Path == "homedir", tmp)
	if err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return os.Rename(tmp.Name(), filepath.Join(r.Work, "download-"+j.ID))
}

func (t *Tenant) download(id string, uid uint32, now time.Time) (*os.File, string, error) {
	if !digest.MatchString(id) {
		return nil, "", invalid
	}
	state := t.view()
	for _, j := range state.Jobs {
		if j.ID == id && (j.Action == "download" || j.Action == "downloadArchive" && (j.Target == "" || uid == 0) || j.Action == "downloadDatabase") && j.State == "Completed" && t.ownsJob(uid, j) && t.allowsExport(uid, state, j.Action, j.Path) && now.Before(j.Finished.Add(lifetime)) {
			f, err := os.Open(filepath.Join(t.repo.Work, "download-"+id))
			return f, j.Result, err
		}
	}
	return nil, "", missing
}

func (t *Tenant) expire(now time.Time) {
	files, err := os.ReadDir(t.repo.Work)
	if err != nil {
		log.Printf("download cleanup: %v", err)
		return
	}
	for _, f := range files {
		kind, id, ok := strings.Cut(f.Name(), "-")
		if !ok || !digest.MatchString(id) {
			continue
		}
		ttl := lifetime
		switch kind {
		case "routingundo":
			ttl = routeLifetime
		case "forwardundo":
			ttl = forwardUndoLifetime
		case "mailboxundo":
			ttl = mailboxUndoLifetime
		case "dbundo":
			ttl = dbUndoLifetime
		case "ftpundo":
			ttl = ftpUndoLifetime
		case "sslundo":
			ttl = sslUndoLifetime
		case "cronundo":
			ttl = cronUndoLifetime
		case "dnsundo":
			ttl = dnsUndoLifetime
		case "undo":
			ttl = undoLifetime
		case "plan", "payload", "download", "mailplan", "maildata":
		default:
			continue
		}
		state := t.view()
		if slices.ContainsFunc(state.Jobs, func(j Job) bool { return j.active() && (j.Parent == id || j.ID == id) }) {
			continue
		}
		info, err := f.Info()
		if err == nil && now.Sub(info.ModTime()) >= ttl {
			if err = os.Remove(filepath.Join(t.repo.Work, f.Name())); err != nil {
				log.Printf("download cleanup: %v", err)
			}
		}
	}
}

func enrol(ctx context.Context, name, repo string, allowReseller, encrypt bool) error {
	a, err := enrollment(name, repo, allowReseller)
	if err != nil {
		return err
	}
	a.Open = !encrypt
	return initialise(ctx, a)
}

func enrollment(name, repo string, allowReseller bool) (Account, error) {
	if !validRepo(repo) {
		return Account{}, invalid
	}
	who, details, err := inspectAccount(name)
	if err != nil {
		return Account{}, err
	}
	owner := details.Owner
	a := Account{Identity: who, Repo: repo, ID: token(), Domain: details.Domain}
	if allowReseller {
		if owner == "root" || owner == name {
			return Account{}, errors.New("no reseller owns this account")
		}
		res, _, err := identify(owner)
		if err != nil {
			return Account{}, err
		}
		a.Reseller = &res
	}
	if !a.validReseller() {
		return Account{}, invalid
	}
	return a, nil
}

func initialise(ctx context.Context, a Account) error {
	p := filepath.Join(configDir, a.Name+".json")
	if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
		return errors.New("account already configured or inaccessible")
	}
	if err := initRepository(ctx, &a); err != nil {
		return err
	}
	if err := writeJSON(p, a); err != nil {
		return err
	}
	fmt.Println("Enrolled", a.Name+". Preserve the private configuration and key off site before scheduling backups.")
	return nil
}

func initRepository(ctx context.Context, a *Account) error {
	r, err := repository(*a)
	if err != nil {
		return err
	}
	if _, err = r.storageArgs(ctx, []string{"init"}); err != nil {
		return err
	}
	if err = createKey(r.Key); err != nil {
		return err
	}
	id, err := r.initStorage(ctx, false)
	if err != nil {
		return fmt.Errorf("repository initialisation failed, key retained in %s: %w", r.Key, err)
	}
	if err = r.setEncryption(ctx, !a.Open); err != nil {
		return fmt.Errorf("repository created, but its encryption could not be set, key retained in %s: %w", r.Key, err)
	}
	a.RepositoryIDs = map[string]string{a.ID: id}
	return nil
}

func createKey(path string) error {
	key, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = key.WriteString(token() + "\n")
	if err != nil {
		key.Close()
		return err
	}
	if err = key.Sync(); err != nil {
		key.Close()
		return err
	}
	if err = key.Close(); err != nil {
		return err
	}
	return nil
}
