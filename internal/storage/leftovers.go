package storage

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"thebackup/internal/plan"
	"thebackup/internal/system"
)

const leftoverAge = 24 * time.Hour

// Leftovers names backups of this account that were never published. Nothing
// shows them, and expiry does not count them. Whatever is not clear stays out
// of the list. lockDays is the lock of the storage place.
func (r Repository) Leftovers(ctx context.Context, now time.Time, lockDays int) ([]string, error) {
	var out system.Bounded
	if err := r.Run(ctx, r.Work, &out, "snapshots", "--json", "--host", r.ID); err != nil {
		return nil, err
	}
	var all, ready []json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &all); err != nil {
		return nil, err
	}
	type snapshot struct {
		ID, Hostname, Original string
		Time                   time.Time
		Tags                   []string
	}
	var waiting, packages []snapshot
	exists := map[string]bool{}
	for _, raw := range all {
		var s snapshot
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		exists[s.ID], exists[s.Original] = true, true
		if slices.Contains(s.Tags, "ready") {
			ready = append(ready, raw)
			if slices.Contains(s.Tags, archivePayload) {
				packages = append(packages, s)
			}
		} else {
			waiting = append(waiting, s)
		}
	}
	data, err := json.Marshal(ready)
	if err != nil {
		return nil, err
	}
	if ready == nil {
		data = []byte("[]")
	}
	points, err := r.ParsePoints(data)
	if err != nil {
		return nil, err
	}
	used, incomplete := map[string]bool{}, false
	for _, pt := range points {
		used[pt.ID], used[pt.Original] = true, true
		if pt.Archive != nil {
			used[pt.Archive.Source], used[pt.Archive.Snapshot] = true, true
			// One of the unpublished packages may belong to this backup.
			incomplete = incomplete || pt.Archive.Snapshot == ""
		}
	}
	var ids []string
	for _, s := range waiting {
		days, ours := unpublished(s.Tags)
		payload := slices.Contains(s.Tags, archivePayload)
		if !ours || s.Hostname != r.ID || !system.Digest.MatchString(s.ID) || s.Original != "" || used[s.ID] || payload && incomplete || s.Time.IsZero() {
			continue
		}
		if now.Sub(s.Time) <= leftoverAge || now.Before(s.Time.UTC().AddDate(0, 0, max(days, lockDays))) {
			continue
		}
		ids = append(ids, s.ID)
	}
	// The connection can break between a backup and its package, when both get
	// published or expire. A package alone is of no use, and nothing shows it.
	for _, s := range packages {
		var pt Point
		if pt.ReadTags(s.Tags) != nil || pt.Archive == nil || exists[pt.Archive.Source] || s.Hostname != r.ID || !system.Digest.MatchString(s.ID) || s.Time.IsZero() {
			continue
		}
		if now.Sub(s.Time) > leftoverAge && !now.Before(s.Time.UTC().AddDate(0, 0, lockDays)) {
			ids = append(ids, s.ID)
		}
	}
	return ids, nil
}

// unpublished accepts only marks that a capture sets before it publishes, and
// returns the days of its lock. Older versions had no mark of their own for a
// build, so the kind of backup has to be there.
func unpublished(tags []string) (int, bool) {
	kinds := 0
	for _, tag := range tags {
		name, value, _ := strings.Cut(tag, ":")
		switch name {
		case "account", "directory", archivePayload:
			if tag != name {
				return 0, false
			}
			kinds++
		case "tb-build":
			if !system.Digest.MatchString(value) {
				return 0, false
			}
		case "tb-job", "tb-run", "tb-lock", "tb-db": // ReadTags checks their values.
		default:
			if tag != MailFilterTag && !slices.Contains(indexTags, tag) {
				return 0, false
			}
		}
	}
	var pt Point
	err := pt.ReadTags(tags)
	return pt.LockDays, kinds == 1 && err == nil
}

var indexTags = []string{"tb-mysqlUsers:1", "tb-postgresUsers:1", "tb-forwarders:1", "tb-ftp:1", "tb-mailboxes:1",
	"tb-" + string(plan.DefaultAddresses) + ":1", "tb-" + string(plan.GlobalFilters) + ":1", "tb-" + string(plan.MailboxFilters) + ":1"}
