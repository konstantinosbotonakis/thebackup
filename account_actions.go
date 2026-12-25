package main

import (
	"context"
	"slices"
	"time"
)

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

// accountAction runs an action that belongs to one account. The caller must be
// the administrator, the account itself or its reseller, before and after.
func (s *Service) accountAction(ctx context.Context, q Request, uid uint32) (result Result, issue error) {
	var res Result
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
	return s.accountStatus(t, uid, role, res), nil
}
