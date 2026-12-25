package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

type peerKey struct{}
type Overview struct {
	Off                     bool `json:",omitempty"` // No new backups.
	Pilot                   bool `json:",omitempty"`
	Changed                 bool `json:",omitempty"`
	HistoryCount            int  `json:",omitempty"`
	Missing                 bool `json:",omitempty"`
	Held                    bool `json:",omitempty"`
	ExpiryHold              bool `json:",omitempty"`
	Copies                  []string
	Directory               bool
	Name, Role, Destination string
	Domain                  string `json:",omitempty"`
	Count                   int
	Latest, Full            *Point
	Active, Failed          bool
}
type Result struct {
	Deleted           *deletedView      `json:",omitempty"`
	Choices           *choiceView       `json:",omitempty"`
	Others            int               `json:",omitempty"` // cPanel accounts never switched on.
	Protection        *protection       `json:",omitempty"`
	Orphan            *orphanReview     `json:",omitempty"`
	OrphanRules       []orphanStatus    `json:",omitempty"`
	Activity          *activityView     `json:",omitempty"`
	RecentJobs        *recentPage       `json:",omitempty"`
	HistoryRows       []historyRow      `json:",omitempty"`
	GroupRuns         []groupRun        `json:",omitempty"`
	Histories         *historyView      `json:",omitempty"`
	HistoryPoints     []Point           `json:",omitempty"`
	Routing           *routeReview      `json:",omitempty"`
	ClonePeers        []cloneChoice     `json:",omitempty"`
	Swap              *swapReview       `json:",omitempty"`
	Filters           []libraryEntry    `json:",omitempty"`
	FilterImpact      *filterImpact     `json:",omitempty"`
	SecurityEnabled   bool              `json:",omitempty"`
	SessionExpires    *time.Time        `json:",omitempty"`
	DBUndo            []dbGrantChange   `json:",omitempty"`
	DBUsers           dbLogins          `json:",omitempty"`
	DBReview          *dbUserReview     `json:",omitempty"`
	HoldApproval      string            `json:",omitempty"`
	AccountPoints     *accountCatalog   `json:",omitempty"`
	Privacy           *noticeReview     `json:",omitempty"`
	PrivacyEnabled    bool              `json:",omitempty"`
	Reseller          *resellerAccess   `json:",omitempty"`
	Rights            map[string]bool   `json:",omitempty"`
	Monitoring        *monitorReport    `json:",omitempty"`
	Hooks             *hookView         `json:",omitempty"`
	Conditions        *conditionView    `json:",omitempty"`
	CopyPoints        []Point           `json:",omitempty"`
	Storage           *storageView      `json:",omitempty"`
	Found             []foundAccount    `json:",omitempty"`
	Protected         *lockReport       `json:",omitempty"`
	StorageCheck      *storageCheck     `json:",omitempty"`
	LocationCheck     *locationCheck    `json:",omitempty"`
	Capacity          *capacityReport   `json:",omitempty"`
	Forward           *forwardReview    `json:",omitempty"`
	ResellerApprovals map[string]string `json:",omitempty"`
	GroupProfiles     map[string]string `json:",omitempty"`
	Groups            []GroupJob        `json:",omitempty"`
	GroupPreview      *groupPreview     `json:",omitempty"`
	Databases         []databaseInfo    `json:",omitempty"`
	Mailbox           *mailboxReview    `json:",omitempty"`
	FTP               *ftpReview        `json:",omitempty"`
	SSLSites          []string          `json:",omitempty"`
	SSL               *sslReview        `json:",omitempty"`
	Cron              *cronReview       `json:",omitempty"`
	Zones             []string          `json:",omitempty"`
	DNS               *dnsReview        `json:",omitempty"`
	Queue             *queueView        `json:",omitempty"`
	Vault             *vaultStatus      `json:",omitempty"`
	Recovery          *recoverySummary  `json:",omitempty"`
	PlanTargets       []PlanTarget      `json:",omitempty"`
	Page              *messagePage      `json:",omitempty"`
	Mailboxes         []string          `json:",omitempty"`
	Mail              *mailReview       `json:",omitempty"`
	Review            *fileReview       `json:",omitempty"`
	Candidates        []Candidate
	Destinations      []Destination
	RunID             string `json:",omitempty"`
	Batch             []BatchResult
	Accounts          []Overview
	Account           string
	State             *State
	Entries           []Node
	Changes           []Change
}

// Let one overlapping preview wait without consuming a server-wide reader slot.
func (t *Tenant) beginRead(ctx context.Context, action string) bool {
	select {
	case t.browsing <- struct{}{}:
		return true
	default:
	}
	if !slices.Contains([]string{"zones", "dnsReview", "cronReview", "sslSites", "sslReview", "databaseSwapReview", "databaseUndoReview", "databaseUsers", "dbUserUndoReview", "dbUserReview", "ftpReview", "mailboxReview", "routingReview", "routingUndoReview", "forwardReview", "forwardUndoReview"}, action) || !t.previewWaiting.CompareAndSwap(false, true) {
		return false
	}
	defer t.previewWaiting.Store(false)
	select {
	case t.browsing <- struct{}{}:
		return true
	case <-ctx.Done():
	case <-time.After(8 * time.Second):
	}
	return false
}

func (s *Service) dispatch(ctx context.Context, q Request, uid uint32) (result Result, issue error) {
	var res Result
	switch q.Action {
	case "orphanRules", "previewOrphan", "saveOrphan", "pauseOrphan":
		return s.orphanAction(ctx, q, uid)
	case "activityRetention", "previewActivityRetention", "saveActivityRetention":
		return s.activityAction(ctx, q, uid)
	case "recentJobs":
		return s.recentJobs(q, uid, time.Now())
	case "historyCandidates", "historyDates", "holdHistories", "activateHistories":
		return s.historyBatch(ctx, q, uid)
	case "histories", "separateHistory", "selectHistory", "historyPoints", "historyBrowse":
		return s.historyAction(ctx, q, uid)
	case "resellerDefaults", "resellerPermissions", "saveResellerDefaults", "saveReseller", "revokeReseller":
		return s.resellerAction(q, uid)
	case "monitoring", "saveMonitorDelivery":
		return s.monitorAction(q, uid)
	case "hooks", "saveHook", "disableHook", "removeHook":
		return s.hookAction(q, uid)
	case "restoreConditions", "saveCondition", "removeCondition":
		return s.conditions.manage(q, uid)
	case "copyPoints", "lockedSets", "storage", "storageCapacity", "saveStorage", "removeStorage", "attachStorage", "encryptStorage", "findAccounts", "readFound", "bringBack", "checkStorage", "probeLocation", "saveLocation", "removeLocation":
		return s.storageAction(ctx, q, uid)
	case "accountFilters", "saveAccountFilter", "removeAccountFilter", "previewAccountFilter":
		return s.filterAction(ctx, q, uid)
	case "deletedAccounts", "saveDeletedRule", "keepDeleted", "releaseDeleted", "removeDeleted":
		return s.deletedAction(ctx, q, uid)
	case "accountChoices", "switchOn", "switchOff", "newAccountsOn", "newAccountsOff":
		return s.chooseAction(ctx, q, uid)
	case "clonePeers":
		if uid != 0 {
			return res, denied
		}
		choices, err := cloneChoices()
		res.ClonePeers = choices
		return res, err
	case "groupRuns", "groupProfiles", "groupJobs", "saveGroup", "removeGroup", "previewGroup", "runGroup":
		return s.groupAction(ctx, q, uid)
	}
	if q.Action == "queue" || q.Action == "queueLimits" {
		return s.queueAction(q, uid)
	}
	if q.Action == "vaultStatus" || q.Action == "vaultSchedule" || q.Action == "vaultBackup" {
		return s.vaultAction(q, uid)
	}
	if q.Action == "discover" || q.Action == "enrol" {
		if uid != 0 {
			return res, denied
		}
		if q.Action == "discover" {
			return s.discover()
		}
		return res, s.provision(ctx, q)
	}
	if q.Action == "planTargets" {
		return s.planTargets(q, uid)
	}
	if q.Action == "batchBackup" || q.Action == "batchCheck" || q.Action == "copyPlan" {
		return s.batch(ctx, q, uid)
	}
	if q.Action == "list" {
		res.PrivacyEnabled = uid != 0 && s.notices.snapshot().active()
		for _, t := range s.registry() {
			r := t.storageRepo()
			role := r.role(uid)
			if role == "" {
				continue
			}
			policy := t.resellers.snapshot()
			state := t.view()
			state.Points = t.visiblePoints(uid, state)
			if role == "Reseller" && (t.storageRepo().ResellerVersion != r.ResellerVersion || t.resellers.snapshot().Revision != policy.Revision || r.role(uid) != role) {
				continue
			}
			dest, _, remote := strings.Cut(t.repo.Repo, ":")
			if strings.HasPrefix(t.repo.Repo, "/") || !remote {
				dest = "local"
			}
			item := Overview{Off: state.Off, Pilot: s.pilot != nil, Directory: t.repo.Directory != "", Name: t.repo.Name, Domain: r.Domain, Role: role, Destination: strings.ToUpper(dest), Count: len(state.Points), Active: state.active(), Failed: state.lastFailed()}
			if uid == 0 {
				item.Held = t.repo.Held != nil
				item.Missing = t.repo.missingAccount()
				item.HistoryCount = len(r.History)
				item.Changed = !item.Missing && r.changedIdentity()
				item.ExpiryHold = state.ExpiryHold
				for _, cp := range t.storageRepo().Copies {
					item.Copies = append(item.Copies, cp.Label)
				}
			}
			if item.Count > 0 {
				item.Latest = &state.Points[0]
				for i, pt := range state.Points {
					if !pt.Partial {
						item.Full = &state.Points[i]
						break
					}
				}
			}
			res.Accounts = append(res.Accounts, item)
		}
		if len(res.Accounts) == 0 && uid != 0 {
			return res, denied
		}
		if uid == 0 && s.pilot == nil {
			// Only a hint on the page. The window reads and reports the list itself.
			tenants := s.registry()
			if names, err := groupNames(tenants, true); err == nil {
				res.Others = len(names) - len(tenants)
			}
			// The window reports a rule that cannot be read.
			res.Deleted, _ = s.deletedView(time.Now())
		}
		sort.Slice(res.Accounts, func(i, j int) bool { return res.Accounts[i].Name < res.Accounts[j].Name })
		return res, nil
	}
	t := s.registry()[q.Account]
	if t == nil {
		return res, denied
	}
	role := t.storageRepo().role(uid)
	if role == "" {
		return res, denied
	}
	if uid != 0 {
		defer func() {
			if s.registry()[q.Account] != t || t.storageRepo().role(uid) != role {
				result, issue = Result{}, denied
			}
		}()
	}
	if role == "Reseller" {
		q.grant = t.grantStamp(uid)
		if q.grant == "" {
			return res, denied
		}
		// A long repository read may overlap an ownership transfer or grant edit.
		defer func() {
			if t.grantStamp(uid) != q.grant || t.storageRepo().role(uid) != "Reseller" {
				result, issue = Result{}, denied
			}
		}()
		if (q.Action == "browse" || q.Action == "compare") && !t.permits(uid, "browse", true) {
			return res, denied
		}
	}
	res.Account = t.repo.Name
	if t.repo.Held != nil {
		if uid != 0 {
			return res, denied
		}
		switch q.Action {
		case "activateRecovery":
			if q.ID != t.repo.Name {
				return res, denied
			}
			return res, s.resumeHeld(ctx, t, q)
		case "accountPoints", "restoreMissing":
			return s.accountRecovery(ctx, t, q)
		case "cancel", "pauseJob", "resumeJob", "priority":
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.retired || t.managing {
				return res, busy
			}
			err := t.changeJob(t.state, q, 0, time.Now())
			if err == nil {
				s.signal()
			}
			return res, err
		case "status":
			info, _ := t.repo.reviewRecovery()
			info.Missing = t.repo.missingAccount()
			for _, cp := range t.repo.Copies {
				info.Copies = append(info.Copies, cp.Label)
			}
			if jobs := t.view().Jobs; len(jobs) > 0 {
				j := jobs[0]
				j.Result = ""
				info.LastCreation = &j
			}
			res.Recovery = &info
			return res, nil
		default:
			return res, onHold
		}
	}
	if q.LockSet != "" {
		if uid != 0 || q.Action != "downloadArchive" || !digest.MatchString(q.LockSet) || !digest.MatchString(q.ID) {
			return res, denied
		}
		lookup := Request{Action: "lockedSets", Account: q.Account, Target: q.Target, Approval: q.Approval, ID: q.LockSet}
		checked, err := s.storageAction(ctx, lookup, uid)
		if err != nil {
			return res, err
		}
		p, ok := findPoint(checked.Protected.Set.Points, q.ID)
		if !ok || q.Path == "homedir" && !p.files() {
			return res, missing
		}
	}
	if q.Action == "holdMissing" {
		if uid != 0 {
			return res, denied
		}
		return res, s.holdMissing(t, q)
	}
	if q.Action == "status" && uid == 0 && t.repo.missingAccount() {
		res.HoldApproval = reviewDigest(t.storageRepo().Account)
	}
	switch q.Action {
	case "databaseSwapReview", "databaseUndoReview", "databaseUsers", "dbUserUndoReview", "dbUserReview", "restoreDBUser", "routingReview", "routingUndoReview", "restoreMailRules", "undoMailRules", "forwardReview", "restoreForwarders", "forwardUndoReview", "undoForwarders", "mailboxReview", "restoreMailbox", "ftpReview", "restoreFTP", "sslSites", "sslReview", "restoreSSL", "cronReview", "restoreCron", "zones", "dnsReview", "restoreDNS", "mailReview", "mailMessages", "restoreMail", "browse", "compare", "databases", "mailboxes", "fileReview":
		if !t.beginRead(ctx, q.Action) {
			return res, busy
		}
		defer func() { <-t.browsing }()
		if !s.readers.enter(uid, cap(s.reads)) {
			return res, busy
		}
		defer s.readers.exit(uid)
		select {
		case s.reads <- struct{}{}:
			defer func() { <-s.reads }()
		default:
			return res, busy
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	switch q.Action {
	case "databaseSwapReview", "databaseUndoReview":
		v, _, err := t.reviewSwitch(ctx, uid, q.ID, q.Action == "databaseUndoReview", true)
		if err != nil {
			return res, err
		}
		res.Swap = &v
		return res, nil
	case "databaseInventory":
		if uid != 0 || t.repo.Directory != "" {
			return res, denied
		}
		select {
		case s.reads <- struct{}{}:
			defer func() { <-s.reads }()
		default:
			return res, busy
		}
		rows, err := t.repo.databases(ctx, q.Engine)
		res.Databases = rows
		return res, err
	case "savePlan":
		if uid != 0 {
			return res, denied
		}
		if q.Plan != nil && q.Plan.Scope.filteredDB() && !q.Plan.Disabled {
			if _, err := t.repo.resolveDatabases(ctx, q.Plan.Scope, true); err != nil {
				return res, err
			}
		}
		if err := t.request(q, uid, role, time.Now()); err != nil {
			return res, err
		}
		s.signal()
	case "routingReview", "routingUndoReview", "restoreMailRules", "undoMailRules":
		if q.Routing == nil {
			return res, invalid
		}
		p, err := t.planRouting(ctx, uid, q.ID, q.Routing.Kind, q.Action == "routingUndoReview" || q.Action == "undoMailRules")
		if err != nil {
			return res, err
		}
		if q.Action == "routingReview" || q.Action == "routingUndoReview" {
			res.Routing = &p.review
			return res, nil
		}
		if _, err = p.selectRoutes(q.Routing); err != nil {
			return res, err
		}
		if err = t.request(q, uid, role, time.Now()); err != nil {
			return res, err
		}
		s.signal()
	case "forwardReview", "restoreForwarders", "forwardUndoReview", "undoForwarders":
		p, err := t.planForwarders(ctx, uid, q.ID, q.Action == "forwardUndoReview" || q.Action == "undoForwarders")
		if err != nil {
			return res, err
		}
		if q.Action == "forwardReview" || q.Action == "forwardUndoReview" {
			res.Forward = &p.review
			return res, nil
		}
		if _, err = p.selectRules(q.Forward); err != nil {
			return res, err
		}
		if err = t.request(q, uid, role, time.Now()); err != nil {
			return res, err
		}
		s.signal()
	case "mailboxReview", "restoreMailbox":
		review, change, err := t.planMailbox(ctx, uid, q, &s.mailPages)
		if err != nil {
			return res, err
		}
		if q.Action == "mailboxReview" {
			res.Mailbox = &review
			return res, nil
		}
		if err = change.approve(q.Mailbox); err != nil {
			return res, err
		}
		if err = t.repo.checkMailboxUser(ctx, q.Target, change.Current == nil); err != nil {
			return res, err
		}
		if err = t.request(q, uid, role, time.Now()); err != nil {
			return res, err
		}
		s.signal()
	case "dbUserUndoReview":
		parent, err := t.dbUserUndo(t.view(), q.ID, uid, time.Now())
		if err != nil || !t.dbUserAllowed(ctx, uid, parent.DBEngine) {
			return res, denied
		}
		parent.Parent = parent.ID
		res.DBUndo, err = t.reverseGrants(ctx, parent)
		return res, err
	case "databaseUsers":
		users, err := t.dbUsers(ctx, uid, q.Engine, q.ID)
		if err == nil && q.Target != "" {
			grants, ok := users[q.Target]
			if !ok {
				return res, missing
			}
			users = dbLogins{q.Target: grants}
		}
		res.DBUsers = users
		return res, err
	case "dbUserReview", "restoreDBUser":
		review, err := t.planDBUser(ctx, uid, q.Engine, q.ID, q.Target)
		if err != nil {
			return res, err
		}
		if q.Action == "dbUserReview" {
			res.DBReview = &review
			return res, nil
		}
		if _, err = review.changes(q.DBUser); err != nil {
			return res, err
		}
		if err = t.request(q, uid, role, time.Now()); err != nil {
			return res, err
		}
		s.signal()
	case "ftpReview", "restoreFTP":
		review, change, err := t.planFTP(ctx, uid, q.ID, q.Target)
		if err != nil {
			return res, err
		}
		defer clear(change.hash)
		if q.Action == "ftpReview" {
			res.FTP = &review
			return res, nil
		}
		if err = change.approve(q.FTP); err != nil {
			return res, err
		}
		if err = t.request(q, uid, role, time.Now()); err != nil {
			return res, err
		}
		s.signal()
	case "sslSites":
		if err := t.sslPoint(ctx, uid, q.ID); err != nil {
			return res, err
		}
		sites, err := t.repo.sslSites(ctx)
		if err != nil {
			return res, err
		}
		for name := range sites {
			res.SSLSites = append(res.SSLSites, name)
		}
		slices.Sort(res.SSLSites)
		return res, nil
	case "sslReview", "restoreSSL":
		store := newSSLArchive()
		defer store.clear()
		plan, err := t.planSSL(ctx, uid, q.ID, q.Target, store)
		if err != nil {
			return res, err
		}
		if q.Action == "sslReview" {
			res.SSL = &plan.review
			return res, nil
		}
		if _, err = plan.selectSSL(q.SSL); err != nil {
			return res, err
		}
		if err = t.request(q, uid, role, time.Now()); err != nil {
			return res, err
		}
		s.signal()
	case "cronReview", "restoreCron":
		review, err := t.cronPreview(ctx, uid, q.ID)
		if err != nil {
			return res, err
		}
		if q.Action == "cronReview" {
			res.Cron = &review
			return res, nil
		}
		if _, err = review.selected(q.Cron, q.Overwrite); err != nil {
			return res, err
		}
		if err = t.request(q, uid, role, time.Now()); err != nil {
			return res, err
		}
		s.signal()
	case "zones":
		state := t.view()
		if !t.dnsAccess(uid, state) {
			return res, denied
		}
		pt, ok := findPoint(state.Points, q.ID)
		if !ok || !pt.supports("dns") {
			return res, invalid
		}
		files, err := t.repo.dnsFiles(ctx, q.ID)
		if err != nil {
			return res, err
		}
		for name := range files {
			res.Zones = append(res.Zones, name)
		}
		slices.Sort(res.Zones)
		return res, nil
	case "dnsReview", "restoreDNS":
		review, live, err := t.dnsPreview(ctx, uid, q.ID, q.Target)
		if err != nil {
			return res, err
		}
		if q.Action == "dnsReview" {
			res.DNS = &review
			return res, nil
		}
		changes, err := review.selected(q.DNS, q.Overwrite)
		if err != nil {
			return res, err
		}
		if _, _, err = zoneUpdate(q.Target, live, changes); err != nil {
			return res, err
		}
		if err = t.request(q, uid, role, time.Now()); err != nil {
			return res, err
		}
		s.signal()
	case "fileReview":
		review, err := t.review(q.ID, uid)
		res.Review = &review
		return res, err
	case "mailMessages":
		page, err := t.mailMessages(ctx, q, uid)
		if err != nil {
			return res, err
		}
		res.Page = &page
		return res, nil
	case "mailReview", "restoreMail":
		m, err := t.reviewMail(ctx, q.ID, uid)
		if err != nil {
			return res, err
		}
		if q.Action == "mailReview" {
			res.Mail = &m
			return res, nil
		}
		if !slices.Contains(m.Targets, q.Target) {
			return res, denied
		}
		if q.Folder != "" && !slices.ContainsFunc(m.Folders, func(f mailFolder) bool { return f.Name == q.Folder }) {
			return res, invalid
		}
		if err = t.request(q, uid, role, time.Now()); err != nil {
			return res, err
		}
		s.signal()
	case "status":
	case "browse", "compare", "databases", "mailboxes":
		state := t.view()
		if q.Action == "mailboxes" && !t.mailAccess(uid, state) {
			return res, denied
		}
		if q.Engine == "" {
			q.Engine = mysqlEngine
		}
		if q.Action == "databases" && !t.databaseAccess(uid, state, q.Engine) {
			return res, denied
		}
		pts := t.visiblePoints(uid, state)
		point, ok := findPoint(pts, q.ID)
		if !ok || q.Action == "browse" && !allowedPath(uid, q.Action, q.Path) {
			return res, invalid
		}
		if q.Action == "compare" {
			previous, ok := findPoint(pts, q.Before)
			if !ok || !point.comparable(previous) {
				return res, invalid
			}
		}
		if q.Action == "databases" && !point.supports(string(q.Engine)) || q.Action == "mailboxes" && !point.supports("mail") {
			return res, invalid
		}
		if q.Action == "mailboxes" {
			boxes, err := t.repo.mailboxes(ctx, q.ID)
			res.Mailboxes = boxes
			return res, err
		}
		if q.Action == "databases" {
			entries, err := t.repo.dumpList(ctx, q.ID, q.Engine)
			res.Entries = entries
			return res, err
		}
		if q.Action == "compare" {
			changes, err := t.repo.compare(ctx, q.Before, q.ID)
			res.Changes = changes
			return res, err
		}
		_, nodes, err := t.repo.browse(ctx, q.ID, q.Path)
		if err != nil {
			return res, err
		}
		res.Entries = nodes
		return res, nil
	default:
		if err := t.request(q, uid, role, time.Now()); err != nil {
			return res, err
		}
		s.signal()
	}
	state := t.view()
	res.Protection = t.storageRepo().protection(state, s.groups.snapshot(), time.Now())
	state.Copied = nil
	if uid == 0 {
		state.Notes = state.effectiveNotes(time.Now())
	} else {
		res.Protection.redact(role)
	}
	if role == "Reseller" {
		res.Rights = t.resellers.snapshot().rights(t.storageRepo().Account, state.OnDemand)
		state.OnDemand = res.Rights["backup"]
		state.Schedule, state.LastScheduled = "", ""
		state.Retention, state.Calendar, state.LastAlert = Retention{}, Calendar{}, time.Time{}
	}
	if uid != 0 {
		state.Points = t.visiblePoints(uid, state)
		state.RecoveredFrom = ""
		state.ExpiryHold = false
		state.Plans = nil
		state.Format = ""
		state.LockDays = 0
		state.GroupSlots, state.Tags, state.LastClone = nil, nil, nil
		state.QueuePolicy = QueuePolicy{}
		state.Monitor, state.MonitorSince = backupMonitor{}, time.Time{}
		state.NextSchedule = ""
		state.Notes = nil
		state.AlertEmail = ""
		state.MySQLReplace = t.swapAccess(uid, state, mysqlEngine)
		state.PostgresReplace = t.swapAccess(uid, state, postgresEngine)
		state.DatabaseRecovery = t.databaseAccess(uid, state, mysqlEngine)
		state.PostgresRecovery = t.databaseAccess(uid, state, postgresEngine)
		state.DNSRecovery = t.dnsAccess(uid, state)
		state.CronRecovery = t.cronAccess(uid, state)
		state.SSLRecovery = t.sslAccess(uid, state)
		state.MySQLUsers = t.dbUserAccess(uid, state, mysqlEngine)
		state.PostgresUsers = t.dbUserAccess(uid, state, postgresEngine)
		state.FTPRecovery = t.ftpAccess(uid, state)
		state.MailboxRecovery = t.mailboxAccess(uid, state)
		state.MailboxRestrictions = t.restrictionAccess(uid, state)
		for _, k := range routeKinds {
			state.MailRules.set(k, t.routeAccess(uid, state, k))
		}
		grants := t.forwardAccess(uid, state)
		state.ForwardRecovery, state.DomainForwardRecovery = grants.Address, grants.Domain
		state.MailRecovery = t.mailAccess(uid, state)
		state.OriginalRestore = t.fileAccess(uid, state)
	}
	state.RoutingEpoch = nil
	state.Jobs = slices.Clone(state.Jobs)
	if uid != 0 {
		state.Jobs = slices.DeleteFunc(state.Jobs, func(j Job) bool { return j.Action == "clone" })
	}
	for i := range state.Jobs {
		j := &state.Jobs[i]
		if uid != 0 && !t.ownsJob(uid, *j) && (role == "Reseller" || j.Grant != "") {
			j.UID = 0
			j.Point = ""
		}
		j.CanCancel = (uid == 0 || j.UID == uid) && !j.committing()
		j.Cron = nil
		j.DNS = nil
		j.DNSUndoHash = ""
		var undo func(State, string, uint32, time.Time) (Job, error)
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
		if undo != nil && !slices.ContainsFunc(state.Jobs, func(other Job) bool { return other.active() && other.Parent == j.ID }) {
			_, err := undo(state, j.ID, uid, time.Now())
			j.CanUndo = err == nil
		}
		j.SSL, j.SSLUndoHash = nil, ""
		if j.Action == "restoreDatabase" && j.PrepareSwap || j.Action == "restoreDatabaseInPlace" {
			_, err := t.swapSource(state, j.ID, uid, j.Action == "restoreDatabaseInPlace", time.Now())
			if err == nil && !slices.ContainsFunc(state.Jobs, func(other Job) bool { return other.active() && other.Parent == j.ID }) {
				j.CanSwap = j.Action == "restoreDatabase"
				j.CanUndo = j.Action == "restoreDatabaseInPlace"
			}
		}
		j.DBStamp = ""
		j.CloneBinding = ""
		if uid != 0 && (j.PrepareSwap || j.Action == "restoreDatabaseInPlace" || j.Action == "undoDatabase") && (!t.ownsJob(uid, *j) || !t.swapAccess(uid, state, dumpEngine(j.Path))) {
			j.Point, j.Path, j.Target, j.Result, j.DBEngine, j.Tables, j.PrepareSwap = "", "", "", "", "", 0, false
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
		if uid != 0 && (j.Action == "restoreMailRules" || j.Action == "undoMailRules") && (!t.ownsJob(uid, *j) || !state.MailRules.has(j.RouteKind)) {
			j.Point, j.Parent, j.RouteKind, j.Routes = "", "", "", 0
		}
		j.Forward, j.ForwardKinds = nil, forwardGrants{}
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
	return res, nil
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	uid, ok := r.Context().Value(peerKey{}).(uint32)
	if !ok || r.Method != "POST" || r.URL.Path != "/" {
		http.Error(w, "Access denied", 403)
		return
	}
	var q Request
	if err := readJSON(http.MaxBytesReader(w, r.Body, 16384), &q); err != nil {
		http.Error(w, "Invalid request", 400)
		return
	}
	if s.pilot != nil && !s.pilot.permits(uid, q) {
		http.Error(w, "This pilot covers only its own accounts and a shorter list of actions.", 403)
		return
	}
	// Authentication covers both transports, notices and download forms.
	client := "cli"
	if id := r.Header.Get("X-TheBackup-Panel"); id != "" {
		if !digest.MatchString(id) {
			http.Error(w, "Invalid client", 400)
			return
		}
		client = id
	}
	auth, lease, err := s.factorAccess(q, uid, client, time.Now())
	if auth == nil && lease != nil && q.Auth != nil {
		defer s.factors.end(lease)
	}
	q.Auth, q.Session, q.lease = nil, "", lease
	if err == nil && auth != nil {
		w.Header().Set("Content-Type", "application/json")
		if auth.challenge {
			w.WriteHeader(http.StatusPreconditionRequired)
		}
		json.NewEncoder(w).Encode(struct{ Security *factorView }{auth})
		return
	}
	var res Result
	if err == nil {
		res, err = s.privacyAccess(q, uid)
	}
	if err == nil && res.Privacy == nil && (q.Action == "fetch" || q.Action == "historyDownload") {
		t := s.registry()[q.Account]
		if t == nil || t.storageRepo().role(uid) == "" {
			http.Error(w, "Access denied", 403)
			return
		}
		grant := t.grantStamp(uid)
		var file *os.File
		var name string
		if q.Action == "historyDownload" {
			if uid != 0 {
				http.Error(w, "Access denied", 403)
				return
			}
			_, file, name, err = s.historyRead(r.Context(), t, q, uid)
		} else {
			file, name, err = t.download(q.ID, uid, time.Now())
		}
		if err != nil {
			http.Error(w, "Download unavailable", 404)
			return
		}
		defer file.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
		if info, err := file.Stat(); err == nil {
			w.Header().Set("Content-Length", fmt.Sprint(info.Size()))
		}
		var payload io.Reader = file
		if uid != 0 {
			payload = &accountReader{source: file, tenant: t, uid: uid, stamp: grant}
		}
		if lease != nil {
			payload = protectedStream{source: payload, lease: lease}
		}
		if _, err := io.Copy(w, payload); err != nil {
			log.Print("download interrupted")
		}
		return
	}
	if err == nil && res.Privacy == nil {
		res, err = s.dispatch(r.Context(), q, uid)
	}
	if lease != nil && !lease.live(time.Now()) {
		http.Error(w, "Session ended. Refresh to continue.", 403)
		return
	}
	if err != nil {
		if review, ok := err.(*conditionReview); ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusPreconditionRequired)
			json.NewEncoder(w).Encode(review)
			return
		}
		if failure, ok := err.(*locationFailure); ok {
			http.Error(w, failure.Error(), 400)
			return
		}
		switch err {
		case factorInvalid, factorSetupInvalid:
			http.Error(w, err.Error(), http.StatusUnauthorized)
		case factorLimited:
			http.Error(w, err.Error(), http.StatusTooManyRequests)
		case factorStale:
			http.Error(w, err.Error(), http.StatusConflict)
		case factorUnavailable:
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
		case denied:
			http.Error(w, err.Error(), 403)
		case invalid, deletedPaused, deletedNoMail, accountOff, foundWrongKey, foundUnreadable, accountPackageInvalid, locationTaken, locationOverlap, locationInvalid, locationOffline, locationHost, locationLogin, locationFolder, locationBucket, locationLocal, orphanUnsafe, orphanStorage, activityInvalid, scheduleInvalid, routeUnavailable, cloneInvalid, dbSwapUnsupported, dbSwapCopyBusy, lockLifecycle, lockWindow, lockRequired, lockReview, lockInvalid, lockUnverified, filterInvalid, filterNameTaken, dbUsersUnavailable, invalidPrivacy, resellerInvalid, invalidMonitor, hookInvalid, hookUnavailable, invalidCondition, missing, storageUnknown, storageFull, storageBudget, capacityUnavailable, storageProtected, storagePaused, storageMismatch, archiveIncomplete, mailboxUnavailable, forwardUnavailable, forwardLoop, badZone, badCron, cronShell, sslBlocked, sslUnavailable, ftpUnavailable, ftpNoIndex, databaseEmpty, databaseUnavailable, databaseChanged:
			http.Error(w, err.Error(), 400)
		case accountOn, deletedChanged, deletedUnavailable, orphanChanged, orphanUnavailable, markChanged, activityUnavailable, activityChanged, routeChanged, scheduleInUse, cloneChanged, cloneUnavailable, dbSwapBusy, dbSwapConflict, dbSwapCopyChanged, dbUndoChanged, filterChanged, filterInUse, dbUsersChanged, ownershipChanged, accountPresent, accountChanged, stalePrivacy, resellerChanged, monitorUnavailable, monitorChanged, hookChanged, conditionsChanged, staleConditions, storageChanged, storageInUse, mailboxChanged, forwardChanged, groupChanged, busy, rateLimit, exportLimit, onHold, dnsChanged, cronChanged, sslChanged, ftpChanged:
			http.Error(w, err.Error(), 409)
		default:
			http.Error(w, "Operation unavailable. Check the service log.", 500)
			log.Printf("operation failed: %v", err)
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if lease != nil {
		res.SessionExpires = &lease.expires
	}
	if q.Action == "list" && s.factors != nil {
		s.factors.mu.Lock()
		res.SecurityEnabled = s.factors.policy.Mode != "off"
		s.factors.mu.Unlock()
	}
	if res.Privacy != nil && q.Action != "acceptPrivacy" && q.Action != "privacy" && q.Action != "savePrivacy" {
		w.WriteHeader(http.StatusPreconditionRequired)
	}
	json.NewEncoder(w).Encode(res)
}

func serve(ctx context.Context, pilots []string) error {
	limits, err := loadLimits()
	if err != nil {
		return err
	}
	svc := Service{deleted: deletedStore{wake: make(chan struct{}, 1)}, newAccounts: newAccountStore{wake: make(chan struct{}, 1)}, limits: limits, vaultWake: make(chan struct{}, 1), tenants: map[string]*Tenant{}, wake: make(chan struct{}, 1), reads: make(chan struct{}, 3)}
	policy, err := loadFactors(configDir)
	if err != nil {
		return errors.New("invalid or unreadable two-factor policy")
	}
	svc.factors = newMFAStore(policy)
	notices, err := loadNotices(configDir)
	if err != nil {
		return errors.New("invalid or unreadable privacy notices")
	}
	svc.notices.current.Store(&notices)
	svc.activity.policy, err = loadActivity(configDir)
	if err != nil {
		svc.activity.unavailable = true
		svc.activity.policy = activityPolicy{QueueHours: 48}
		log.Print(activityUnavailable)
	}
	defaults, err := loadResellerPolicy(configDir)
	if err != nil {
		return errors.New("invalid reseller defaults")
	}
	svc.resellers.current.Store(&defaults)
	if err = svc.monitors.start(); err != nil {
		// Monitor state is independent of the backup and recovery queue.
		svc.monitors.unavailable = true
		log.Print(monitorUnavailable)
	}
	if err = svc.newAccounts.open(); err != nil {
		svc.newAccounts.rule = nil
		log.Printf("new accounts stay off. Their saved setting is unreadable: %v", err)
	}
	if err = svc.deleted.open(deletedPath); err != nil {
		svc.deleted.unavailable = true
		log.Printf("the rule for deleted accounts is unreadable, nothing is deleted: %v", err)
	}
	svc.hooks.book, err = loadHooks(configDir)
	if err != nil {
		return errors.New("invalid or unreadable automation hooks")
	}
	svc.conditions.policy, err = loadConditions(configDir)
	if err != nil {
		return errors.New("invalid or unreadable restore conditions")
	}
	book, err := loadGroups(configDir)
	if err != nil {
		return err
	}
	svc.groups.jobs, svc.groups.filters = book.Jobs, book.Filters
	svc.groups.wake = make(chan struct{}, 1)
	files, err := filepath.Glob(configDir + "/*.json")
	if err != nil {
		return err
	}
	if len(pilots) > 0 {
		svc.pilot = pilotAccounts{}
		waiting := map[string]bool{}
		for _, name := range pilots {
			name, returning := strings.CutPrefix(name, "+")
			who, owner, e := identify(name)
			if returning {
				who = Identity{}
			} else if e != nil || owner != "root" {
				return denied
			}
			svc.pilot[name], waiting[name] = who, !returning
		}
		// Each named account is enrolled and no other one is.
		for _, f := range files {
			name := strings.TrimSuffix(filepath.Base(f), ".json")
			if _, named := svc.pilot[name]; !named {
				return denied
			}
			waiting[name] = false
		}
		if slices.Contains(slices.Collect(maps.Values(waiting)), true) || len(book.Jobs) > 0 || len(svc.hooks.book.Items) > 0 {
			return denied
		}
	}
	ids := map[string]bool{}
	for _, p := range files {
		a, err := loadAccount(strings.TrimSuffix(filepath.Base(p), ".json"))
		if err != nil {
			return err
		}
		if err := private(keyPath(a), false); err != nil {
			return err
		}
		for _, generation := range a.generations() {
			for _, id := range generation.keyIDs() {
				if ids[id] {
					return errors.New("duplicate repository identity")
				}
				ids[id] = true
			}
		}
		r, err := repository(a)
		if err != nil {
			return err
		}
		t, err := svc.managedTenant(r)
		if err != nil {
			return err
		}
		who := svc.pilot[a.Name]
		if svc.pilot != nil && (who != (Identity{}) && (a.Identity != who || a.Held != nil) || a.Directory != "" || a.Reseller != nil || len(a.History) != 0 || len(t.state.Plans) != 0) {
			return denied
		}
		svc.tenants[a.Name] = t
	}
	if err = svc.orphans.open(orphanFile); err != nil {
		svc.orphans.unavailable = true
		log.Print(orphanUnavailable)
	}
	if err = svc.loadRuns(runPath); err != nil {
		return errors.New("invalid or unreadable shared job receipts")
	}
	if st, err := os.Lstat(socket); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return invalid
		}
		if err = os.Remove(socket); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return err
	}
	defer listener.Close()
	if err = os.Chmod(socket, 0666); err != nil {
		return err
	}
	guests := &fairListener{UnixListener: listener, users: map[uint32]int{}}
	server := http.Server{Handler: &svc, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Minute, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8192,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, peerKey{}, c.(*peerConn).uid)
		}}
	run, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan struct{})
	vaultDone := make(chan struct{})
	orphanDone := make(chan struct{})
	go func() {
		if svc.pilot == nil {
			svc.orphanLoop(run)
		}
		close(orphanDone)
	}()
	newDone := make(chan struct{})
	go func() {
		if svc.pilot == nil {
			svc.newAccountLoop(run)
		}
		close(newDone)
	}()
	deletedDone := make(chan struct{})
	go func() {
		if svc.pilot == nil {
			svc.deletedLoop(run)
		}
		close(deletedDone)
	}()
	activityDone := make(chan struct{})
	go func() { svc.activityLoop(run); close(activityDone) }()
	monitorDone := make(chan struct{})
	go func() { svc.monitorLoop(run); close(monitorDone) }()
	groupDone := make(chan struct{})
	go func() { svc.groupLoop(run); close(groupDone) }()
	go func() {
		svc.vaultLoop(run)
		close(vaultDone)
	}()
	go func() { svc.work(run); close(done) }()
	go func() { <-ctx.Done(); server.Close() }()
	err = server.Serve(guests)
	stop()
	<-done
	<-vaultDone
	<-groupDone
	<-monitorDone
	<-activityDone
	<-orphanDone
	<-newDone
	<-deletedDone
	if err != http.ErrServerClosed {
		return err
	}
	return nil
}
