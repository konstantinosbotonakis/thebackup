package main

// Pilot mode is opt-in at daemon startup and names every account it covers.
type pilotAccounts map[string]Identity

// Check the original identity on every request, including downloads, before
// consulting the account state. The administrator reaches every pilot account,
// an account only itself.
func (p pilotAccounts) permits(uid uint32, q Request) bool {
	if q.LockSet != "" || q.HistoryID != "" || len(q.Targets) > 0 {
		return false
	}
	reached := false
	for name, who := range p {
		if uid != 0 && uid != who.UID || q.Account != "" && q.Account != name {
			continue
		}
		live, owner, err := identify(name)
		if err != nil || live != who || owner != "root" {
			return false
		}
		reached = true
	}
	if !reached {
		return false
	}
	// The root administrator can also set the schedule, retention, storage
	// and recovery vault of these accounts. An account itself keeps the shorter list below.
	if uid == 0 {
		switch q.Action {
		case "policy", "queuePolicy", "sync", "compact", "copyPoints", "storage", "storageCapacity", "checkStorage", "saveStorage", "removeStorage", "attachStorage", "encryptStorage", "findAccounts", "readFound", "bringBack", "probeLocation", "saveLocation", "removeLocation", "vaultStatus", "vaultSchedule", "vaultBackup":
			return true
		}
	}
	switch q.Action {
	case "list", "status", "browse", "compare", "backup", "index", "check", "copy", "download", "downloadArchive", "fetch", "cancel", "annotate", "queue", "recentJobs", "monitoring", "pauseJob", "resumeJob", "priority", "activityRetention", "orphanRules", "mfaStatus", "mfaManage", "mfaUnlock", "mfaLock":
		return true
	}
	return false
}
