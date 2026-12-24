package main

import (
	"context"
	"fmt"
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

type Annotation struct {
	Pinned bool
	Note   string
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

func (r Repository) retain(ctx context.Context, s State) ([]Point, error) {
	return r.retainPlan(ctx, s, BackupPlan{Retention: s.Retention})
}

func (r Repository) retainPlan(ctx context.Context, s State, p BackupPlan) ([]Point, error) {
	pts, err := r.snapshots(ctx)
	if err != nil {
		return nil, err
	}
	if s.ExpiryHold {
		return pts, nil
	}
	group := p.group()
	var owned []Point
	for _, pt := range pts {
		if pt.Group == group {
			owned = append(owned, pt)
		}
	}
	ids := p.Retention.expired(owned, s.Notes)
	if len(ids) == 0 {
		return pts, nil
	}
	// Only pass full identifiers to forget. Never let a partial or empty list
	// select other backups by policy. Compaction is a separate operation.
	if err = r.run(ctx, r.Work, nil, "check"); err != nil {
		return pts, err
	}
	for len(ids) > 0 {
		n := min(100, len(ids))
		args := append([]string{"forget"}, ids[:n]...)
		if err = r.run(ctx, r.Work, nil, args...); err != nil {
			return nil, err
		}
		ids = ids[n:]
	}
	return r.snapshots(ctx)
}
