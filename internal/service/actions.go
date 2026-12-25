package service

import (
	"context"
	"time"

	"thebackup/internal/clone"
	"thebackup/internal/refuse"
)

type handler func(*Service, context.Context, Request, uint32) (Result, error)

type audience uint8

const (
	administrator audience = iota
	everybodyToo
)

type legacyAction struct {
	who audience
	run handler
}

// simple is for handlers that finish at once.
func simple(run func(*Service, Request, uint32) (Result, error)) handler {
	return func(s *Service, _ context.Context, q Request, uid uint32) (Result, error) { return run(s, q, uid) }
}

var legacyActions = func() map[string]legacyAction {
	table := map[string]legacyAction{}
	add := func(who audience, run handler, names ...string) {
		for _, name := range names {
			if _, taken := table[name]; taken {
				panic("action listed twice: " + name)
			}
			table[name] = legacyAction{who, run}
		}
	}

	// The whole server.
	add(everybodyToo, (*Service).listAccounts, "list")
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

	return table
}()

func (s *Service) dispatchLegacy(ctx context.Context, q Request, uid uint32) (Result, error) {
	a, known := legacyActions[q.Action]
	if a.who == administrator && uid != 0 {
		return Result{}, refuse.Denied
	}
	if !known {
		return Result{}, refuse.Invalid
	}
	return a.run(s, ctx, q, uid)
}
