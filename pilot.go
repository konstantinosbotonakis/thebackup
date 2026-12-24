package main

// Pilot mode is opt-in at daemon startup. Check the original identity on
// every request, including downloads, before consulting the account state.
func (p Identity) permitsPilot(uid uint32, q Request) bool {
	if uid != 0 && uid != p.UID || q.Account != "" && q.Account != p.Name || q.LockSet != "" || q.HistoryID != "" || len(q.Targets) > 0 {
		return false
	}
	live, owner, err := identify(p.Name)
	if err != nil || live != p || owner != "root" {
		return false
	}
	// The root administrator can also set the schedule, retention and storage
	// of this one account. The account itself keeps the shorter list below.
	if uid == 0 {
		switch q.Action {
		case "policy", "queuePolicy", "sync", "compact", "copyPoints", "storage", "storageCapacity", "checkStorage", "saveStorage", "removeStorage", "attachStorage", "probeLocation", "saveLocation", "removeLocation":
			return true
		}
	}
	switch q.Action {
	case "list", "status", "browse", "compare", "backup", "index", "check", "copy", "download", "downloadArchive", "fetch", "cancel", "annotate", "queue", "recentJobs", "monitoring", "pauseJob", "resumeJob", "priority", "activityRetention", "orphanRules", "mfaStatus", "mfaManage", "mfaUnlock", "mfaLock":
		return true
	}
	return false
}
