package service

import (
	"context"
	"path/filepath"
	"slices"
	"time"

	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// All stores are checked before the first removal. Secondary copies go
// first so a secondary failure never consumes the primary recovery path.
func (s *Service) removeOrphans(ctx context.Context, t *Tenant, rule *orphanRule, plan orphanPlan, changed *bool) error {
	guard := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !s.orphans.running(rule) {
			return orphanChanged
		}
		src, err := s.orphanSource(t, rule.ID)
		if err != nil || src.binding != rule.Binding {
			return orphanChanged
		}
		return nil
	}
	for _, part := range plan.stores {
		r := part.repo
		if err := r.CheckWrite(ctx, "forget"); err != nil {
			return err
		}
		check := []string{"check", "--read-data"}
		if rule.Days == 0 && len(part.kept) == 0 {
			check = check[:1] // Nothing stays, so do not read the data first.
		}
		if err := r.Run(ctx, r.Work, nil, check...); err != nil {
			return err
		}
	}
	// Leave other accounts and the recovery vault free to work during
	// the full readback. Freeze configuration only for the write phase.
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	// A slow integrity check can overlap an external change to another
	// destination. Revalidate the complete set before any forget.
	for _, part := range plan.stores {
		if current, err := orphanPoints(ctx, part.repo); err != nil || pointSetID(current) != pointSetID(part.points) {
			return orphanChanged
		}
	}
	if err := guard(); err != nil {
		return err
	}
	for i := len(plan.stores) - 1; i >= 0; i-- {
		part := &plan.stores[i]
		r := part.repo
		// An earlier attempt may have stopped before it freed the space.
		if len(part.drop) == 0 && rule.Days != 0 {
			continue
		}
		current := part.points
		var err error
		for batch := range slices.Chunk(part.drop, 50) {
			checked, e := orphanPoints(ctx, r)
			if e != nil || pointSetID(checked) != pointSetID(current) {
				return orphanChanged
			}
			if err = guard(); err != nil {
				return err
			}
			args := []string{"forget"}
			gone := map[string]bool{}
			for _, pt := range batch {
				args = append(args, pt.ID)
				if pt.Archive != nil {
					args = append(args, pt.Archive.Snapshot)
				}
				gone[pt.ID] = true
			}
			*changed = true
			if err = r.Run(ctx, r.Work, nil, args...); err != nil {
				return err
			}
			current = slices.DeleteFunc(slices.Clone(current), func(pt storage.Point) bool { return gone[pt.ID] })
			kept, e := orphanPoints(ctx, r)
			if e != nil || pointSetID(kept) != pointSetID(current) {
				return orphanChanged
			}
			rule.Removed += len(batch)
		}
		if err = guard(); err != nil {
			return err
		}
		if err = r.CheckWrite(ctx, "prune"); err != nil {
			return err
		}
		if err = r.Run(ctx, r.Work, nil, "prune"); err != nil {
			return err
		}
		if err = r.Run(ctx, r.Work, nil, "check"); err != nil {
			return err
		}
	}
	if err := guard(); err != nil {
		return err
	}
	// Compare every retained snapshot and archive with the original plan,
	// including on destinations that had no eligible points.
	for _, part := range plan.stores {
		kept, err := orphanPoints(ctx, part.repo)
		if err != nil || pointSetID(kept) != pointSetID(part.kept) {
			return orphanChanged
		}
	}
	if err := guard(); err != nil {
		return err
	}
	if err := t.saveOrphanCounts(plan.source, plan.stores[0].kept); err != nil {
		return err
	}
	next, err := s.orphanSource(t, rule.ID)
	if err != nil {
		return err
	}
	updated := orphanPlan{source: next, view: orphanReview{Days: rule.Days}}
	for _, part := range plan.stores {
		updated.stores = append(updated.stores, orphanStorePlan{repo: part.repo, points: part.kept})
	}
	if err = updated.prepare(time.Now().UTC()); err != nil {
		return err
	}
	rule.Kept = 0
	for _, part := range plan.stores {
		rule.Kept += len(part.kept)
	}
	rule.Binding, rule.Inventory = next.binding, updated.inventory
	rule.Next, rule.State = updated.view.Next, "Scheduled"
	if rule.Days == 0 {
		// The rule for deleted accounts decides whether there is another run.
		rule.Until, rule.Next = rule.Next, time.Time{}
	}
	if rule.Next.IsZero() {
		rule.State = "Complete"
	}
	return nil
}

func pointSetID(points []storage.Point) string {
	if len(points) == 0 {
		return system.ReviewDigest([]storage.Point{})
	}
	return system.ReviewDigest(points)
}

// A historical update must not replace the live account's catalogue,
// restore permissions, jobs or alert settings.
func (t *Tenant) saveOrphanCounts(src orphanSource, points []storage.Point) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if src.index < 0 {
		if t.repo.ID != src.account.ID {
			return orphanChanged
		}
		state := t.state
		state.Points = points
		state.Indexed = time.Now()
		return t.save(state)
	}
	a := t.storageRepo().Account
	if src.index >= len(a.History) || a.History[src.index].ID != src.account.ID {
		return orphanChanged
	}
	a.History = slices.Clone(a.History)
	h := &a.History[src.index]
	h.Count, h.Latest = len(points), time.Time{}
	if len(points) > 0 {
		h.Latest = points[0].Time
	}
	if err := system.WriteJSON(filepath.Join(system.ConfigDir, a.Name+".json"), a); err != nil {
		return err
	}
	t.storage.Store(&a)
	return nil
}
