package job

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"time"

	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// The server owns the clock. A note-only edit may keep the existing
// deadline, but a client cannot supply an arbitrary expiry timestamp.
// update checks a new mark against the one that the page showed before. Days
// count from now.
func Update(a plan.Annotation, next plan.Annotation, old *plan.Annotation, days int, now time.Time) (plan.Annotation, error) {
	current := a.At(now)
	if old != nil {
		if old.Note != current.Note || old.Pinned != current.Pinned || !old.Until.Equal(current.Until) {
			return a, plan.MarkChanged
		}
	} else if !current.Until.IsZero() {
		return a, plan.MarkChanged
	}
	if !next.Valid() || days < 0 || days > 36500 || days > 0 && !next.Pinned {
		return a, refuse.Invalid
	}
	if !next.Until.IsZero() {
		if days != 0 || !next.Until.Equal(current.Until) {
			return a, refuse.Invalid
		}
		next.Until = current.Until
	} else if days > 0 {
		next.Until = now.UTC().AddDate(0, 0, days)
	}
	return next, nil
}

func (s State) EffectiveNotes(now time.Time) map[string]plan.Annotation {
	notes := maps.Clone(s.Notes)
	for id, note := range notes {
		notes[id] = note.At(now)
	}
	return notes
}

// A queued restore and an unexpired preview both depend on their source.
// Add temporary protection without changing the administrator's pins.
func (s State) RetentionNotes(now time.Time) map[string]plan.Annotation {
	notes := s.EffectiveNotes(now)
	if notes == nil {
		notes = make(map[string]plan.Annotation)
	}
	for _, j := range s.Jobs {
		preview := j.State == "Completed" && (j.Action == "previewFiles" || j.Action == "prepareMail") && now.Before(j.Finished.Add(Lifetime))
		if j.Point != "" && (j.Active() || preview) {
			notes[j.Point] = plan.Annotation{Pinned: true}
		}
	}
	return notes
}

// place is where the days of a job are counted: in the time zone of its first
// schedule. Without a schedule it is UTC.
func (s State) place(p plan.BackupPlan) *time.Location {
	c := s.Calendar
	if p.ID != "" {
		c = plan.Calendar{}
		if len(p.Times) > 0 {
			c = p.Times[0].Calendar
		}
	}
	loc, err := c.Location()
	if err != nil {
		return time.UTC
	}
	return loc
}

func Retain(ctx context.Context, r storage.Repository, s State) ([]storage.Point, error) {
	plan, _ := s.Plan("")
	return RetainPlan(ctx, r, s, plan)
}

func RetainPlan(ctx context.Context, r storage.Repository, s State, p plan.BackupPlan) ([]storage.Point, error) {
	return RetainRun(ctx, r, s, p, "")
}

// RetainRun applies the rule of a job to the main storage place and then to
// every second copy. It returns what the main place has left.
func RetainRun(ctx context.Context, r storage.Repository, s State, p plan.BackupPlan, runID string) ([]storage.Point, error) {
	pts, err := expire(ctx, r, s, p, runID, nil)
	if err != nil {
		return pts, err
	}
	var failures []error
	for _, cp := range r.Copies {
		if err := ExpireCopy(ctx, r.Secondary(cp), s, p, runID, pts); err != nil {
			failures = append(failures, fmt.Errorf("expiry on %s: %w", cp.Label, err))
		}
	}
	return pts, errors.Join(failures...)
}

// ExpireCopy applies the same rule to a second copy. main is what the main
// place has now. All of that stays, or the next run would copy it again.
func ExpireCopy(ctx context.Context, r storage.Repository, s State, p plan.BackupPlan, runID string, main []storage.Point) error {
	if s.ExpiryHold || p.Retention.Last < 2 {
		return nil
	}
	for id, note := range s.EffectiveNotes(time.Now()) {
		if note.Pinned && !storage.HasPoint(main, id) {
			// The copy may hold the last one, and its identifier there differs.
			log.Printf("%s: nothing expires on second copies, the protected backup %s is missing in the main storage place", r.Name, id)
			return nil
		}
	}
	held := map[string]bool{}
	for _, pt := range main {
		held[cmp.Or(pt.Original, pt.ID)] = true
	}
	_, err := expire(ctx, r, s, p, runID, held)
	return err
}

// expire removes what the rule no longer keeps from one storage place. Backups
// whose origin is in held stay.
func expire(ctx context.Context, r storage.Repository, s State, p plan.BackupPlan, runID string, held map[string]bool) ([]storage.Point, error) {
	pts, err := r.Snapshots(ctx)
	if err != nil {
		return nil, err
	}
	if s.ExpiryHold {
		return pts, nil
	}
	group := p.Group()
	if p.Scope.FilteredDB() && runID != "" {
		group = ""
		for _, pt := range pts {
			if pt.RunID == runID && pt.PlanID == p.ID && pt.SelectedDatabases > 0 {
				if group != "" {
					return pts, refuse.Invalid
				}
				group = pt.Group
			}
		}
		if group == "" {
			return pts, refuse.Missing
		}
	}
	now := time.Now()
	var owned []storage.Point
	payloads, origins := map[string]string{}, map[string]string{}
	for _, pt := range pts {
		// A backup from a time when the clock ran ahead stays, but it does not
		// count. Otherwise it would push out every new one.
		if pt.Group == group && !pt.Time.After(now) {
			if pt.Archive != nil {
				if !system.Digest.MatchString(pt.Archive.Snapshot) {
					return pts, storage.ArchiveIncomplete
				}
				payloads[pt.ID] = pt.Archive.Snapshot
			}
			owned = append(owned, pt)
			origins[pt.ID] = cmp.Or(pt.Original, pt.ID)
		}
	}
	notes := s.RetentionNotes(now)
	limits, err := r.ObjectLimits()
	if err != nil {
		return pts, err
	}
	if limits.LockDays > 0 {
		for _, pt := range owned {
			if now.Before(pt.Time.UTC().AddDate(0, 0, max(limits.LockDays, pt.LockDays))) {
				notes[pt.ID] = plan.Annotation{Pinned: true}
			}
		}
	}
	ids := slices.DeleteFunc(storage.Expired(p.Retention, s.place(p), owned, notes), func(id string) bool { return held[origins[id]] })
	if len(ids) == 0 {
		return pts, nil
	}
	// Only pass full identifiers to forget. Never let a partial or empty list
	// select other backups by policy. Compaction is a separate operation.
	// The catalogue above already confirmed that this is our repository.
	if _, err = r.StorageArgs(ctx, []string{"forget"}); err != nil {
		return pts, err
	}
	if err = r.Run(ctx, r.Work, nil, "check"); err != nil {
		return pts, err
	}
	for len(ids) > 0 {
		n := min(50, len(ids))
		args := []string{"forget"}
		for _, id := range ids[:n] {
			args = append(args, id)
			if payload := payloads[id]; payload != "" {
				args = append(args, payload)
			}
		}
		if err = r.Run(ctx, r.Work, nil, args...); err != nil {
			return nil, err
		}
		ids = ids[n:]
	}
	return r.ReadPoints(ctx, false)
}
