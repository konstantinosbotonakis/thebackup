package main

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"time"
)

// All windows use UTC. A zero policy never expires anything. Once enabled,
// retain at least two recent points even if the calendar buckets overlap.
type Retention struct {
	Last, Daily, Weekly, Monthly int
}

func (p Retention) valid() bool {
	if p == (Retention{}) {
		return true
	}
	return p.Last >= 2 && p.Last <= 10000 && p.Daily >= 0 && p.Daily <= 3650 && p.Weekly >= 0 && p.Weekly <= 520 && p.Monthly >= 0 && p.Monthly <= 120
}

// Calendar counts bound the minimum lock duration. Last is a count of
// points and has no fixed duration for irregular and manual schedules.
func (p Retention) validLock(days int) bool {
	if days == 0 {
		return true
	}
	window := max(p.Daily, p.Weekly*7, p.Monthly*31)
	return p.valid() && days >= 1 && days <= 36500 && days >= (window*6+4)/5
}

type Annotation struct {
	Pinned bool
	Note   string
	Until  time.Time `json:",omitzero"`
}

var markChanged = refuse(http.StatusConflict, "This recovery point’s protection changed. Refresh its details before saving.")

func (a Annotation) valid() bool {
	return len(a.Note) <= 400 && (a.Until.IsZero() || a.Pinned)
}

func (a Annotation) at(now time.Time) Annotation {
	if !a.Until.IsZero() && !now.Before(a.Until) {
		a.Until = time.Time{}
		a.Pinned = false
	}
	return a
}

// Retain the longer protection when two IDs resolve to the same original.
func (a Annotation) mergeProtection(b Annotation) Annotation {
	if b.Pinned && (!a.Pinned || !a.Until.IsZero() && (b.Until.IsZero() || b.Until.After(a.Until))) {
		a.Pinned, a.Until = true, b.Until
	}
	return a
}

// The server owns the clock. A note-only edit may keep the existing
// deadline, but a client cannot supply an arbitrary expiry timestamp.
// update checks a new mark against the one that the page showed before. Days
// count from now.
func (a Annotation) update(next Annotation, old *Annotation, days int, now time.Time) (Annotation, error) {
	current := a.at(now)
	if old != nil {
		if old.Note != current.Note || old.Pinned != current.Pinned || !old.Until.Equal(current.Until) {
			return a, markChanged
		}
	} else if !current.Until.IsZero() {
		return a, markChanged
	}
	if !next.valid() || days < 0 || days > 36500 || days > 0 && !next.Pinned {
		return a, invalid
	}
	if !next.Until.IsZero() {
		if days != 0 || !next.Until.Equal(current.Until) {
			return a, invalid
		}
		next.Until = current.Until
	} else if days > 0 {
		next.Until = now.UTC().AddDate(0, 0, days)
	}
	return next, nil
}

func (s State) effectiveNotes(now time.Time) map[string]Annotation {
	notes := maps.Clone(s.Notes)
	for id, note := range notes {
		notes[id] = note.at(now)
	}
	return notes
}

func (p Retention) expired(points []Point, notes map[string]Annotation) []string {
	if p.Last < 2 || !p.valid() {
		return nil
	}
	seen := map[string]bool{}
	keep := func(key string, n int) bool {
		if seen[key] {
			return false
		}
		seen[key] = true
		return n > 0
	}
	d, w, m := p.Daily, p.Weekly, p.Monthly
	var ids []string
	for i, pt := range points {
		if pt.Time.IsZero() || !digest.MatchString(pt.ID) || i > 0 && pt.Time.After(points[i-1].Time) {
			return nil
		}
		t := pt.Time.UTC()
		y, week := t.ISOWeek()
		protect := i < p.Last || notes[pt.ID].Pinned
		if keep("d"+t.Format(time.DateOnly), d) {
			d--
			protect = true
		}
		if keep(fmt.Sprintf("w%d/%d", y, week), w) {
			w--
			protect = true
		}
		if keep("m"+t.Format("2006-01"), m) {
			m--
			protect = true
		}
		if !protect {
			ids = append(ids, pt.ID)
		}
	}
	return ids
}

// A queued restore and an unexpired preview both depend on their source.
// Add temporary protection without changing the administrator's pins.
func (s State) retentionNotes(now time.Time) map[string]Annotation {
	notes := s.effectiveNotes(now)
	if notes == nil {
		notes = make(map[string]Annotation)
	}
	for _, j := range s.Jobs {
		preview := j.State == "Completed" && (j.Action == "previewFiles" || j.Action == "prepareMail") && now.Before(j.Finished.Add(lifetime))
		if j.Point != "" && (j.active() || preview) {
			notes[j.Point] = Annotation{Pinned: true}
		}
	}
	return notes
}

func (r Repository) retain(ctx context.Context, s State) ([]Point, error) {
	plan, _ := s.plan("")
	return r.retainPlan(ctx, s, plan)
}

func (r Repository) retainPlan(ctx context.Context, s State, p BackupPlan) ([]Point, error) {
	return r.retainRun(ctx, s, p, "")
}

func (r Repository) retainRun(ctx context.Context, s State, p BackupPlan, runID string) ([]Point, error) {
	pts, err := r.snapshots(ctx)
	if err != nil {
		return nil, err
	}
	if s.ExpiryHold {
		return pts, nil
	}
	group := p.group()
	if p.Scope.filteredDB() && runID != "" {
		group = ""
		for _, pt := range pts {
			if pt.RunID == runID && pt.PlanID == p.ID && pt.SelectedDatabases > 0 {
				if group != "" {
					return pts, invalid
				}
				group = pt.Group
			}
		}
		if group == "" {
			return pts, missing
		}
	}
	var owned []Point
	payloads := map[string]string{}
	for _, pt := range pts {
		if pt.Group == group {
			if pt.Archive != nil {
				if !digest.MatchString(pt.Archive.Snapshot) {
					return pts, archiveIncomplete
				}
				payloads[pt.ID] = pt.Archive.Snapshot
			}
			owned = append(owned, pt)
		}
	}
	now := time.Now()
	notes := s.retentionNotes(now)
	limits, err := r.objectLimits()
	if err != nil {
		return pts, err
	}
	if limits.LockDays > 0 {
		for _, pt := range owned {
			if now.Before(pt.Time.UTC().AddDate(0, 0, max(limits.LockDays, pt.LockDays))) {
				notes[pt.ID] = Annotation{Pinned: true}
			}
		}
	}
	ids := p.Retention.expired(owned, notes)
	if len(ids) == 0 {
		return pts, nil
	}
	// Only pass full identifiers to forget. Never let a partial or empty list
	// select other backups by policy. Compaction is a separate operation.
	if err = r.checkWrite(ctx, "forget"); err != nil {
		return pts, err
	}
	if err = r.run(ctx, r.Work, nil, "check"); err != nil {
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
		if err = r.run(ctx, r.Work, nil, args...); err != nil {
			return nil, err
		}
		ids = ids[n:]
	}
	return r.snapshots(ctx)
}
