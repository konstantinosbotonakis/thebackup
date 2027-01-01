package job

import (
	"context"
	"errors"
	"fmt"
	"time"

	"thebackup/internal/storage"
)

const (
	compactDays = 7
	checkDays   = 30
)

// Upkeep names what is due after a scheduled backup to repo. Reading everything
// back from S3 costs money at most providers, so there only people start it.
func (s State) Upkeep(repo string, now time.Time) []string {
	due := func(last time.Time, days int) bool {
		age := now.Sub(last)
		// Half a day less, because backups do not end at the same time each night.
		// A moment in the future is left from a clock that ran ahead.
		return age < 0 || age > time.Duration(days)*24*time.Hour-12*time.Hour
	}
	var actions []string
	if !s.ExpiryHold && due(s.Compacted, compactDays) {
		actions = append(actions, "compact")
	}
	if storage.Backend(repo) != "s3" && due(s.Checked, checkDays) {
		actions = append(actions, "check")
	}
	return actions
}

// Compact frees the space of expired backups in every storage place, and
// removes what failed backups left in the main one. It returns how many
// leftovers it removed.
func Compact(ctx context.Context, r storage.Repository, s State, now time.Time) (int, error) {
	if err := r.CheckWrite(ctx, "prune"); err != nil {
		return 0, err
	}
	removed, err := RemoveLeftovers(ctx, r, s, now)
	if err != nil {
		return removed, err
	}
	if err = freeSpace(ctx, r); err != nil {
		return removed, err
	}
	return removed, eachCopy(r, func(dst storage.Repository) error {
		err := dst.CheckWrite(ctx, "prune")
		if errors.Is(err, storage.Paused) || errors.Is(err, storage.Protected) {
			return nil // An administrator closed this place for changes.
		}
		if err == nil {
			err = freeSpace(ctx, dst)
		}
		if err != nil {
			return errors.Join(storage.IncompleteCopy, err)
		}
		return nil
	})
}

func freeSpace(ctx context.Context, r storage.Repository) error {
	if err := r.Run(ctx, r.Work, nil, "prune"); err != nil {
		return err
	}
	return ProtectCurrent(ctx, r, nil)
}

// CheckData reads every block in the main storage place, and in the second
// copies where reading is free.
func CheckData(ctx context.Context, r storage.Repository) error {
	if err := r.Run(ctx, r.Work, nil, "check", "--read-data"); err != nil {
		return err
	}
	return eachCopy(r, func(dst storage.Repository) error {
		if storage.Backend(dst.Repo) == "s3" {
			return nil
		}
		err := dst.Run(ctx, dst.Work, nil, "check", "--read-data")
		if errors.Is(err, storage.Paused) {
			return nil
		}
		return err
	})
}

// eachCopy goes on after a failure, so that one unreachable place does not keep
// the others waiting.
func eachCopy(r storage.Repository, do func(storage.Repository) error) error {
	var failures []error
	for _, cp := range r.Copies {
		if err := do(r.Secondary(cp)); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", cp.Label, err))
		}
	}
	return errors.Join(failures...)
}
