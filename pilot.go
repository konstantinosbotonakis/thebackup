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
	switch q.Action {
	case "list", "status", "browse", "compare", "backup", "index", "check", "copy", "download", "downloadArchive", "fetch", "cancel", "annotate", "queue", "recentJobs", "monitoring", "pauseJob", "resumeJob", "priority", "activityRetention", "orphanRules", "mfaStatus", "mfaManage", "mfaUnlock", "mfaLock":
		return true
	}
	return false
}
