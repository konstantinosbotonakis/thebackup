package service

import (
	"encoding/json"

	"thebackup/internal/account"
)

// Pilot mode is opt-in at daemon startup and names every account it covers. A
// name with a leading "+" may be missing and come back from a backup. It has no
// identity to check here, so only the administrator reaches it.
type pilotAccounts map[string]account.Identity

// beyondPilot are the fields that lead to other accounts or earlier ones.
type beyondPilot struct {
	LockSet, HistoryID string
	Targets            []string
}

// Check the original identity on every request, including downloads, before
// consulting the account state. The administrator reaches every pilot account,
// an account only itself.
func (p pilotAccounts) permits(c *call) bool {
	var q beyondPilot
	if json.Unmarshal(c.body, &q) != nil || q.LockSet != "" || q.HistoryID != "" || len(q.Targets) > 0 {
		return false
	}
	reached := false
	for name, who := range p {
		if c.uid != 0 && c.uid != who.UID || c.account != "" && c.account != name {
			continue
		}
		if live, owner, err := account.Identify(name); who != (account.Identity{}) && (err != nil || live != who || owner != "root") {
			return false
		}
		reached = true
	}
	if !reached {
		return false
	}
	// The root administrator can also set the schedule, retention, storage
	// and recovery vault of these accounts. An account itself keeps the shorter list below.
	if c.uid == 0 {
		switch c.action {
		case "policy", "queuePolicy", "sync", "compact", "copyPoints", "storage", "storageCapacity", "checkStorage", "saveStorage", "removeStorage", "attachStorage", "encryptStorage", "findAccounts", "readFound", "bringBack", "probeLocation", "saveLocation", "removeLocation", "vaultStatus", "vaultSchedule", "vaultBackup":
			return true
		}
	}
	switch c.action {
	case "list", "status", "browse", "compare", "backup", "index", "check", "copy", "download", "downloadArchive", "fetch", "cancel", "annotate", "queue", "recentJobs", "monitoring", "pauseJob", "resumeJob", "priority", "activityRetention", "orphanRules", "mfaStatus", "mfaManage", "mfaUnlock", "mfaLock":
		return true
	}
	return false
}
