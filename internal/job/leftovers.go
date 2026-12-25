package job

import (
	"context"
	"slices"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
)

// RemoveLeftovers deletes what failed backups of this account left behind and
// returns how many it removed. Only an administrator starts it, together with
// freeing up space. Second copies receive published backups only, so they have
// no leftovers.
func RemoveLeftovers(ctx context.Context, r storage.Repository, s State, now time.Time) (int, error) {
	if r.Held != nil {
		return 0, account.OnHold
	}
	if slices.ContainsFunc(s.Jobs, func(j Job) bool { return j.State == "Running" && j.Capture() }) {
		return 0, refuse.Busy
	}
	limits, err := r.ObjectLimits()
	if err != nil {
		return 0, err
	}
	if err = r.CheckWrite(ctx, "forget"); err != nil {
		return 0, err
	}
	ids, err := r.Leftovers(ctx, now, limits.LockDays)
	if err != nil {
		return 0, err
	}
	notes := s.RetentionNotes(now)
	ids = slices.DeleteFunc(ids, func(id string) bool { _, noted := notes[id]; return noted })
	removed := 0
	// Full identifiers only. An empty list would make restic apply a policy.
	for group := range slices.Chunk(ids, 50) {
		if err = r.Run(ctx, r.Work, nil, append([]string{"forget"}, group...)...); err != nil {
			return removed, err
		}
		removed += len(group)
	}
	return removed, nil
}
