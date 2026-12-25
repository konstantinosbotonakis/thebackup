package service

import (
	"context"
	"time"

	"thebackup/internal/clone"
	"thebackup/internal/refuse"
)

// audience says who may ask for an action at all. The handler of the action
// still checks the rights that depend on the account.
type audience uint8

const (
	administrator audience = iota // Root only.
	accounts                      // Also the account itself and its reseller.
)

type handler func(*Service, context.Context, Request, uint32) (Result, error)

type action struct {
	who audience
	run handler
}

// simple is for handlers that finish at once.
func simple(run func(*Service, Request, uint32) (Result, error)) handler {
	return func(s *Service, _ context.Context, q Request, uid uint32) (Result, error) { return run(s, q, uid) }
}

var actions = func() map[string]action {
	table := map[string]action{}
	add := func(who audience, run handler, names ...string) {
		for _, name := range names {
			if _, taken := table[name]; taken {
				panic("action listed twice: " + name)
			}
			table[name] = action{who, run}
		}
	}

	// The whole server.
	add(accounts, (*Service).listAccounts, "list")
	add(administrator, (*Service).chooseAction, "accountChoices", "switchOn", "switchOff", "newAccountsOn", "newAccountsOff")
	add(administrator, simple(func(s *Service, _ Request, _ uint32) (Result, error) { return s.discover() }), "discover")
	add(administrator, func(s *Service, ctx context.Context, q Request, _ uint32) (Result, error) {
		return Result{}, s.provision(ctx, q)
	}, "enrol")
	add(administrator, simple((*Service).queueAction), "queue", "queueLimits")
	add(administrator, simple(func(s *Service, q Request, uid uint32) (Result, error) { return s.recentJobs(q, uid, time.Now()) }), "recentJobs")
	add(administrator, (*Service).activityAction, "activityRetention", "previewActivityRetention", "saveActivityRetention")
	add(administrator, simple((*Service).monitorAction), "monitoring", "saveMonitorDelivery")
	add(administrator, simple((*Service).hookAction), "hooks", "saveHook", "disableHook", "removeHook")
	add(administrator, simple(func(s *Service, q Request, uid uint32) (Result, error) { return s.conditions.manage(q, uid) }), "restoreConditions", "saveCondition", "removeCondition")
	add(administrator, simple((*Service).vaultAction), "vaultStatus", "vaultSchedule", "vaultBackup")
	add(administrator, simple((*Service).resellerAction), "resellerDefaults", "resellerPermissions", "saveResellerDefaults", "saveReseller", "revokeReseller")

	// Jobs for several accounts.
	add(administrator, (*Service).batch, "batchBackup", "batchCheck", "copyPlan")
	add(administrator, simple((*Service).planTargets), "planTargets")
	add(administrator, (*Service).groupAction, "groupRuns", "groupProfiles", "groupJobs", "saveGroup", "removeGroup", "previewGroup", "runGroup")
	add(administrator, (*Service).filterAction, "accountFilters", "saveAccountFilter", "removeAccountFilter", "previewAccountFilter")
	add(administrator, simple(func(*Service, Request, uint32) (Result, error) {
		choices, err := clone.Choices()
		return Result{ClonePeers: choices}, err
	}), "clonePeers")

	// Storage places, and accounts that are gone.
	add(administrator, (*Service).storageAction, "storage", "storageCapacity", "saveStorage", "removeStorage", "attachStorage", "encryptStorage", "checkStorage",
		"probeLocation", "saveLocation", "removeLocation", "copyPoints", "lockedSets", "findAccounts", "readFound", "bringBack")
	add(administrator, (*Service).deletedAction, "deletedAccounts", "saveDeletedRule", "keepDeleted", "releaseDeleted", "removeDeleted")
	add(administrator, (*Service).orphanAction, "orphanRules", "previewOrphan", "saveOrphan", "pauseOrphan")
	add(administrator, (*Service).historyAction, "histories", "separateHistory", "selectHistory", "historyPoints", "historyBrowse")
	add(administrator, (*Service).historyBatch, "historyCandidates", "historyDates", "holdHistories", "activateHistories")

	// One account. Its settings and upkeep belong to the administrator.
	one := (*Service).accountAction
	add(administrator, one, "policy", "queuePolicy", "savePlan", "removePlan", "accountTags", "annotate", "resumeExpiry", "databaseInventory",
		"scheduled", "check", "index", "compact", "sync", "priority", "pauseJob", "resumeJob", "retryNow",
		"holdMissing", "accountPoints", "restoreMissing", "activateRecovery")
	add(accounts, one, "status", "backup", "cancel", "browse", "compare", "copy", "download", "downloadArchive",
		"previewFiles", "fileReview", "applyFiles", "undoFiles")
	add(accounts, one, "mailboxes", "prepareMail", "mailReview", "mailMessages", "restoreMail",
		"mailboxReview", "restoreMailbox", "undoMailbox",
		"forwardReview", "restoreForwarders", "forwardUndoReview", "undoForwarders",
		"routingReview", "restoreMailRules", "routingUndoReview", "undoMailRules")
	add(accounts, one, "databases", "downloadDatabase", "restoreDatabase", "databaseSwapReview", "restoreDatabaseInPlace", "databaseUndoReview", "undoDatabase",
		"databaseUsers", "dbUserReview", "restoreDBUser", "dbUserUndoReview", "undoDBUser")
	add(accounts, one, "zones", "dnsReview", "restoreDNS", "undoDNS", "cronReview", "restoreCron", "undoCron",
		"sslSites", "sslReview", "restoreSSL", "undoSSL", "ftpReview", "restoreFTP", "undoFTP")
	return table
}()

// dispatch is the only way to an action. Downloads, privacy notices and
// two-step verification are answered before it, in ServeHTTP.
func (s *Service) dispatch(ctx context.Context, q Request, uid uint32) (Result, error) {
	a, known := actions[q.Action]
	if a.who == administrator && uid != 0 {
		return Result{}, refuse.Denied
	}
	if !known {
		return Result{}, refuse.Invalid
	}
	return a.run(s, ctx, q, uid)
}
