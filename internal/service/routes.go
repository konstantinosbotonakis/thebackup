// Package service answers the pages and the command line, and runs the queue.
// Everything that a person can ask for is listed in this file.
package service

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"thebackup/internal/hooks"
	"thebackup/internal/mfa"
	"thebackup/internal/refuse"
	"thebackup/internal/system"

	"go.laravel.com/routing"
	"go.laravel.com/web"
)

// routes lists everything that can be asked of the service, and who may ask.
// What a handler checks beyond that depends on the account.
func (s *Service) routes() *table {
	t := &table{router: routing.New(), actions: map[string]*action{}, fields: map[string]reflect.StructField{}}
	t.know("every action", reflect.TypeFor[common]())
	step := func(run web.MiddlewareFunc) web.Middleware { return run }
	// A request may last as long as its work. The server has its own limits.
	all := group{t, t.router.Timeout(0)}.with(step(t.read), known{s, t})
	verified := all.with(step(s.verified))
	informed := verified.with(step(s.informed))
	admin := informed.with(step(onlyAdministrator))

	s.securityRoutes(all, verified)
	s.serverRoutes(informed, admin)
	s.accountRoutes(informed.with(step(s.reaches)), admin.with(step(s.reaches)))

	// Anything else. Only the administrator learns that it does not exist.
	for _, address := range []string{"/", "/{action}", "/accounts/{account}", "/accounts/{account}/{action}"} {
		admin.route.Post(address, func(r *web.Request) *web.Response { return callOf(r).refused(refuse.Invalid) })
	}
	every := make([]reflect.StructField, 0, len(t.fields))
	for _, name := range slices.Sorted(maps.Keys(t.fields)) {
		every = append(every, t.fields[name])
	}
	t.any = reflect.StructOf(every)
	return t
}

// securityRoutes come before everything else: first the two-step
// verification, then the privacy notices.
func (s *Service) securityRoutes(all, verified group) {
	all.factor(s, "mfaStatus", s.factorStatus).inPilot(pilotEverybody)
	all.factor(s, "mfaLock", s.lockFactor).inPilot(pilotEverybody)
	all.factor(s, "mfaUnlock", s.unlockFactor).inPilot(pilotEverybody)
	all.factor(s, "mfaBegin", s.beginFactor)
	all.factor(s, "mfaCancel", s.cancelFactor)
	all.factor(s, "mfaConfirm", s.confirmFactor)
	all.factor(s, "mfaPolicy", justVerified(s.saveFactorPolicy))
	all.factor(s, "mfaCodes", justVerified(s.newFactorCodes))
	all.factor(s, "mfaRemove", justVerified(s.removeFactor))
	all.factor(s, "mfaManage", justVerified(s.listFactors)).inPilot(pilotEverybody)
	all.factor(s, "mfaInvite", justVerified(s.inviteFactor))
	all.factor(s, "mfaRelease", justVerified(s.releaseFactor))
	all.factor(s, "mfaSignOut", justVerified(s.signOutFactor))

	verified.post("privacy", s.readNotices)
	verified.post("acceptPrivacy", s.acceptNotices)
	verified.with(web.MiddlewareFunc(onlyAdministrator)).post("savePrivacy", s.saveNotices)
}

// serverRoutes concern the whole server or several accounts.
func (s *Service) serverRoutes(everybody, admin group) {
	everybody.post("list", s.listAccounts).inPilot(pilotEverybody)
	everybody.download("fetch", s.fetch).inPilot(pilotEverybody)
	everybody.download("historyDownload", s.downloadHistory) // Refuses everybody but the administrator.

	// Which accounts have backups.
	admin.post("accountChoices", s.showChoices)
	admin.post("switchOn", s.switchAccountOn)
	admin.post("switchOff", s.switchAccountOff)
	admin.post("newAccountsOn", s.newAccountsOn)
	admin.post("newAccountsOff", s.newAccountsOff)
	admin.post("discover", s.discover)
	admin.post("enrol", s.enrolAccount)

	// Settings of the server.
	admin.post("queue", s.showQueue).inPilot(pilotEverybody)
	admin.post("queueLimits", s.saveLimits)
	admin.post("recentJobs", s.recentJobs).inPilot(pilotEverybody)
	admin.post("activityRetention", s.showActivityRule).inPilot(pilotEverybody)
	admin.post("previewActivityRetention", s.previewActivityRule)
	admin.post("saveActivityRetention", s.saveActivityRule)
	admin.post("monitoring", s.showMonitoring).inPilot(pilotEverybody)
	admin.post("saveMonitorDelivery", s.saveMonitorDelivery)
	admin.post("hooks", s.showHooks)
	admin.post("saveHook", s.changeHooks(saveHook))
	admin.post("disableHook", s.changeHooks(func(hooks.View) hookEdit { return disableHook }))
	admin.post("removeHook", s.changeHooks(func(hooks.View) hookEdit { return removeHook }))
	admin.post("restoreConditions", s.showConditions)
	admin.post("saveCondition", s.changeCondition(false))
	admin.post("removeCondition", s.changeCondition(true))
	admin.post("vaultStatus", s.showVault).inPilot(pilotRoot)
	admin.post("vaultSchedule", s.scheduleVault).inPilot(pilotRoot)
	admin.post("vaultBackup", s.backupVault).inPilot(pilotRoot)
	admin.post("resellerDefaults", s.showResellerDefaults)
	admin.post("saveResellerDefaults", s.saveResellerDefaults)
	admin.post("resellerPermissions", s.showReseller)
	admin.post("saveReseller", s.saveReseller)
	admin.post("revokeReseller", s.revokeReseller)

	// Jobs for several accounts.
	admin.post("batchBackup", s.forEach("backup", func(c *call) error { return c.queueBackup(backupInput{}) }))
	admin.post("batchCheck", s.forEach("check", (*call).queueMaintenance))
	admin.post("planTargets", s.planTargets)
	admin.post("copyPlan", s.copyPlan)
	admin.post("groupJobs", s.showGroups)
	admin.post("groupRuns", s.showGroupRuns)
	admin.post("groupProfiles", s.showProfiles)
	admin.post("saveGroup", s.saveGroup)
	admin.post("removeGroup", s.removeGroup)
	admin.post("previewGroup", s.previewGroup)
	admin.post("runGroup", s.runGroup)
	admin.post("clonePeers", s.listPeers)
	admin.post("accountFilters", s.showFilters)
	admin.post("previewAccountFilter", s.previewFilter)
	admin.post("saveAccountFilter", s.saveFilter)
	admin.post("removeAccountFilter", s.removeFilter)

	// Storage places, and accounts that come back from them.
	admin.post("storage", s.showStorage).inPilot(pilotRoot)
	admin.post("storageCapacity", s.measureStorage).inPilot(pilotRoot)
	admin.post("saveStorage", s.changeStorage(s.saveProfile)).inPilot(pilotRoot)
	admin.post("removeStorage", s.changeStorage(s.removeProfile)).inPilot(pilotRoot)
	admin.post("probeLocation", s.probeLocation).inPilot(pilotRoot)
	admin.post("saveLocation", s.addLocation).inPilot(pilotRoot)
	admin.post("removeLocation", s.forgetLocation).inPilot(pilotRoot)
	admin.post("attachStorage", s.attachStorage).inPilot(pilotRoot)
	admin.post("encryptStorage", s.changeEncryption).inPilot(pilotRoot)
	admin.post("checkStorage", s.checkStorage).inPilot(pilotRoot)
	admin.post("copyPoints", s.copyPoints).inPilot(pilotRoot)
	admin.post("lockedSets", s.showLockedSets)
	admin.post("findAccounts", s.listFound).inPilot(pilotRoot)
	admin.post("readFound", s.showFound).inPilot(pilotRoot)
	admin.post("bringBack", s.returnAccount).inPilot(pilotRoot)

	// Accounts that are gone, and earlier ones with the same name.
	admin.post("deletedAccounts", s.showDeleted)
	admin.post("saveDeletedRule", s.saveDeletedRule)
	admin.post("keepDeleted", s.changeDeleted(s.keepDeleted))
	admin.post("releaseDeleted", s.changeDeleted(s.releaseDeleted))
	admin.post("removeDeleted", s.changeDeleted(s.removeDeleted))
	admin.post("orphanRules", s.showOrphanRules).inPilot(pilotEverybody)
	admin.post("previewOrphan", s.previewOrphan)
	admin.post("saveOrphan", s.saveOrphan)
	admin.post("pauseOrphan", s.pauseOrphan)
	admin.post("histories", s.showHistories)
	admin.post("separateHistory", s.separateHistory)
	admin.post("selectHistory", s.selectHistory)
	admin.post("historyPoints", s.showHistoryPoints)
	admin.post("historyBrowse", s.browseHistory)
	admin.post("historyCandidates", s.showCandidates)
	admin.post("historyDates", s.showHistoryDates)
	admin.post("holdHistories", s.assignHistories("HOLD", false))
	admin.post("activateHistories", s.assignHistories("ACTIVATE", true))
}

// accountRoutes concern one account. Its settings and upkeep belong to the
// administrator. The rest is also for the account itself and its reseller,
// who need the right that the handler asks for.
func (s *Service) accountRoutes(owner, admin group) {
	inUse := web.MiddlewareFunc(inUse)

	// These also work while the account waits for its recovery.
	owner.post("status", s.status).inPilot(pilotEverybody)
	owner.post("cancel", s.cancelJob).inPilot(pilotEverybody)
	admin.post("pauseJob", s.pauseJob).inPilot(pilotEverybody)
	admin.post("resumeJob", s.resumeJob).inPilot(pilotEverybody)
	admin.post("priority", s.prioritizeJob).inPilot(pilotEverybody)
	admin.post("accountPoints", s.accountPoints)
	admin.post("restoreMissing", s.restoreMissing)
	admin.post("activateRecovery", s.activateRecovery)

	owner, admin = owner.with(inUse), admin.with(inUse)
	admin.post("policy", s.savePolicy).inPilot(pilotRoot)
	admin.post("queuePolicy", s.saveQueuePolicy).inPilot(pilotRoot)
	admin.post("savePlan", s.savePlan)
	admin.post("removePlan", s.removePlan)
	admin.post("accountTags", s.saveTags)
	admin.post("annotate", s.annotate).inPilot(pilotEverybody)
	admin.post("resumeExpiry", s.resumeExpiry)
	admin.post("databaseInventory", s.databaseInventory)
	admin.post("scheduled", s.runSchedule)
	admin.post("check", s.maintain).inPilot(pilotEverybody)
	admin.post("index", s.maintain).inPilot(pilotEverybody)
	admin.post("compact", s.maintain).inPilot(pilotRoot)
	admin.post("sync", s.syncCopies).inPilot(pilotRoot)
	admin.post("retryNow", s.retryJob)
	admin.post("holdMissing", s.holdAccount)

	// Work for the queue.
	owner.post("backup", s.backup).inPilot(pilotEverybody)
	owner.post("copy", s.export).inPilot(pilotEverybody)
	owner.post("download", s.export).inPilot(pilotEverybody)
	owner.post("downloadArchive", s.downloadArchive).inPilot(pilotEverybody)
	owner.post("previewFiles", s.export)
	owner.post("applyFiles", s.applyFiles)
	owner.post("undoFiles", s.undoFiles)
	owner.post("prepareMail", s.export)
	owner.post("undoMailbox", s.undoAddress)
	owner.post("downloadDatabase", s.exportDatabase)
	owner.post("restoreDatabase", s.exportDatabase)
	owner.post("restoreDatabaseInPlace", s.swapDatabase(false))
	owner.post("undoDatabase", s.swapDatabase(true))
	owner.post("undoDBUser", s.undoDBUser)
	owner.post("undoDNS", s.undoZone)
	owner.post("undoCron", s.undoCron)
	owner.post("undoSSL", s.undoSite)
	owner.post("undoFTP", s.undoFTP)

	// A look into a backup, one at a time. A restore looks once more before
	// it goes into the queue.
	reads := owner.with(reading{s, false})
	browsing := owner.with(web.MiddlewareFunc(mayBrowse), reading{s, false})
	browsing.post("browse", s.browse).inPilot(pilotEverybody)
	browsing.post("compare", s.compare).inPilot(pilotEverybody)
	reads.post("fileReview", s.reviewFiles)
	reads.post("mailboxes", s.listMailboxes)
	reads.post("mailReview", s.reviewMessages)
	reads.post("mailMessages", s.listMessages)
	reads.post("restoreMail", s.restoreMessages)
	reads.post("restoreMailbox", s.restoreAddress)
	reads.post("restoreForwarders", s.changeForwarders(false))
	reads.post("undoForwarders", s.changeForwarders(true))
	reads.post("restoreMailRules", s.changeMailRules(false))
	reads.post("undoMailRules", s.changeMailRules(true))
	reads.post("databases", s.listDatabases)
	reads.post("restoreDBUser", s.restoreDBUser)
	reads.post("restoreDNS", s.restoreZone)
	reads.post("restoreCron", s.restoreCron)
	reads.post("restoreSSL", s.restoreSite)
	reads.post("restoreFTP", s.restoreFTP)

	// The page may ask for the next preview while one is still open.
	previews := owner.with(reading{s, true})
	previews.post("mailboxReview", s.reviewMailbox)
	previews.post("forwardReview", s.reviewForwarders(false))
	previews.post("forwardUndoReview", s.reviewForwarders(true))
	previews.post("routingReview", s.reviewMailRules(false))
	previews.post("routingUndoReview", s.reviewMailRules(true))
	previews.post("databaseSwapReview", s.reviewSwap(false))
	previews.post("databaseUndoReview", s.reviewSwap(true))
	previews.post("databaseUsers", s.listDBUsers)
	previews.post("dbUserReview", s.reviewDBUser)
	previews.post("dbUserUndoReview", s.reviewDBUserUndo)
	previews.post("zones", s.listZones)
	previews.post("dnsReview", s.reviewZone)
	previews.post("cronReview", s.reviewCron)
	previews.post("sslSites", s.listSites)
	previews.post("sslReview", s.reviewSite)
	previews.post("ftpReview", s.reviewFTP)
}

// action is what the table knows of one entry besides its address.
type action struct {
	input reflect.Type
	run   func(context.Context, *call) (Result, error) // Without the middleware.
	pilot pilotScope
}

func (a *action) inPilot(scope pilotScope) { a.pilot = scope }

type table struct {
	router  *routing.Router
	actions map[string]*action
	fields  map[string]reflect.StructField
	any     reflect.Type // One struct with every field of every input.
}

// group is a part of the table whose actions share their middleware.
type group struct {
	*table
	route *routing.Router
}

func (g group) with(steps ...web.Middleware) group {
	return group{g.table, g.route.Middleware(steps...)}
}

// add gives an action its two addresses. The page always names the open
// account, also for actions that concern the whole server.
func (g group) add(name string, input reflect.Type, handler web.Handler) *action {
	if g.actions[name] != nil {
		panic("action listed twice: " + name)
	}
	entry := &action{input: input}
	g.actions[name] = entry
	g.know(name, input)
	g.route.Post("/"+name, handler)
	g.route.Post("/accounts/{account}/"+name, handler)
	return entry
}

// know adds the fields of an input to those that a body may have.
func (t *table) know(name string, input reflect.Type) {
	for _, field := range reflect.VisibleFields(input) {
		if field.Anonymous || !field.IsExported() || field.Tag.Get("json") == "-" {
			continue
		}
		// These only come from the address and the header.
		if strings.EqualFold(field.Name, "Action") || strings.EqualFold(field.Name, "Account") || strings.EqualFold(field.Name, "Session") {
			panic(name + " cannot have a field " + field.Name)
		}
		known, ok := t.fields[field.Name]
		if ok && known.Type != field.Type {
			panic(name + ": another action has a different " + field.Name)
		}
		t.fields[field.Name] = reflect.StructField{Name: field.Name, Type: field.Type}
	}
}

// check reads a body as if it was meant for every action at once.
func (t *table) check(body []byte) error {
	return system.ReadJSON(bytes.NewReader(body), reflect.New(t.any).Interface())
}

// post adds an action whose handler returns a part of the result.
func (g group) post[In any](name string, handle func(context.Context, *call, In) (Result, error)) *action {
	run := func(ctx context.Context, c *call) (Result, error) {
		var in In
		if json.Unmarshal(c.body, &in) != nil {
			return Result{}, unreadable
		}
		return handle(ctx, c, in)
	}
	entry := g.add(name, reflect.TypeFor[In](), func(r *web.Request) *web.Response {
		c := callOf(r)
		res, err := run(r, c)
		if err != nil {
			return c.refused(err)
		}
		return c.reply(res)
	})
	entry.run = run
	return entry
}

// download adds an action whose handler opens a file.
func (g group) download[In any](name string, open func(context.Context, *call, In) (*os.File, string, error)) *action {
	return g.add(name, reflect.TypeFor[In](), func(r *web.Request) *web.Response {
		c := callOf(r)
		var in In
		if json.Unmarshal(c.body, &in) != nil {
			return c.refused(unreadable)
		}
		file, title, err := open(r, c, in)
		if err != nil {
			return c.refused(err)
		}
		return c.send(r, file, title)
	})
}

// noInput is for actions that need nothing but their name.
type noInput struct{}

// factor adds an action of the two-step verification. Its handler runs with
// the store locked and knows who asks.
func (g group) factor[In any](s *Service, name string, handle func(*call, proof, In, time.Time) (*mfa.View, error)) *action {
	return g.add(name, reflect.TypeFor[In](), func(r *web.Request) *web.Response {
		c := callOf(r)
		var in In
		if json.Unmarshal(c.body, &in) != nil {
			return c.refused(unreadable)
		}
		s.factors.mu.Lock()
		defer s.factors.mu.Unlock()
		now := time.Now()
		p, err := s.proof(c, now)
		if err != nil {
			return c.refused(err)
		}
		view, err := handle(c, p, in, now)
		if err != nil {
			return c.refused(err)
		}
		return c.security(view)
	})
}

// justVerified asks again when the last code is more than a few minutes old.
func justVerified[In any](run func(*call, proof, In, time.Time) (*mfa.View, error)) func(*call, proof, In, time.Time) (*mfa.View, error) {
	return func(c *call, p proof, in In, now time.Time) (*mfa.View, error) {
		switch {
		case p.recent(now):
			return run(c, p, in, now)
		case p.view.Enrolled:
			return p.challenge(), nil
		}
		return nil, refuse.Denied
	}
}
