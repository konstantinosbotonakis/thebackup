package service

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"thebackup/internal/hooks"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

type hookStore struct {
	mu   sync.RWMutex
	book hooks.Book
}

func (s *hookStore) snapshot() hooks.Book {
	if s == nil {
		return hooks.Book{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.book
}

func (s *Service) hookOptions() hooks.View {
	runner, _ := hooks.Credential()
	view := hooks.View{Book: s.hooks.snapshot(), Shared: map[string]string{}, Clones: map[string]string{}, Programs: map[string]string{}, Latest: map[string]hooks.LastRun{}}
	configured := map[string]string{}
	for _, hook := range view.Items {
		configured[system.ReviewDigest(hook)] = hook.ID
	}
	if runner != nil {
		view.Runner = system.ReviewDigest(runner)
		view.Programs = hooks.Programs(runner.Gid)
	}
	for _, g := range s.groups.snapshot() {
		if g.Clone != nil {
			view.Clones[g.Plan.ID] = g.Plan.Name
		} else {
			view.Shared[g.Plan.ID] = g.Plan.Name
		}
	}
	for _, run := range s.runs.snapshot() {
		for _, result := range run.Hooks {
			id := configured[result.Version]
			if id != "" && run.Started.After(view.Latest[id].Started) {
				view.Latest[id] = hooks.LastRun{Account: "", Started: run.Started, Result: result}
			}
		}
	}
	tenants := s.registry()
	for _, name := range slices.Sorted(maps.Keys(tenants)) {
		t := tenants[name]
		if t.repo.Held != nil {
			continue
		}
		target := hooks.Target{Account: name, Binding: t.repo.ID, Plans: map[string]string{}}
		state := t.view()
		for _, job := range state.Jobs {
			for _, run := range job.Hooks {
				id := configured[run.Version]
				latest := view.Latest[id]
				if id != "" && (job.Started.After(latest.Started) || job.Started.Equal(latest.Started) && run.Attempt > latest.Result.Attempt) {
					view.Latest[id] = hooks.LastRun{Account: name, Started: job.Started, Result: run}
				}
			}
		}
		for _, p := range state.Plans {
			target.Plans[p.ID] = p.Name
		}
		view.Targets = append(view.Targets, target)
	}
	return view
}

func hookBookChange(b hooks.Book, q Request, view hooks.View) (hooks.Book, error) {
	if q.Approval != b.Revision {
		return b, hooks.Changed
	}
	if q.Hook == nil {
		return b, refuse.Invalid
	}
	h := *q.Hook
	next := hooks.Book{Revision: system.Token(), Items: slices.Clone(b.Items)}
	pos := slices.IndexFunc(b.Items, func(old hooks.Definition) bool { return old.ID == h.ID })
	if pos < 0 && (h.ID != "" || q.Action != "saveHook") {
		return b, refuse.Missing
	}
	switch q.Action {
	case "removeHook":
		next.Items = slices.Delete(next.Items, pos, pos+1)
	case "disableHook":
		next.Items[pos].Disabled = true
	case "saveHook":
		if err := view.Check(h); err != nil {
			return b, err
		}
		h.Name = strings.TrimSpace(h.Name)
		h.Fields = plan.Normalized(h.Fields)
		if pos < 0 {
			h.ID = system.Token()
			next.Items = append(next.Items, h)
		} else {
			next.Items[pos] = h
		}
	default:
		return b, refuse.Invalid
	}
	if !next.Valid() {
		return b, hooks.Invalid
	}
	return next, nil
}

func (s *Service) hookAction(q Request, uid uint32) (Result, error) {
	if uid != 0 {
		return Result{}, refuse.Denied
	}
	v := s.hookOptions()
	if q.Action == "hooks" {
		return Result{Hooks: &v}, nil
	}
	s.hooks.mu.Lock()
	defer s.hooks.mu.Unlock()
	next, err := hookBookChange(s.hooks.book, q, v)
	if err != nil {
		return Result{}, err
	}
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return Result{}, err
	}
	defer lock.Close()
	if err = system.WriteJSON(filepath.Join(system.ConfigDir, hooks.File), next); err != nil {
		return Result{}, err
	}
	s.hooks.book = next
	delete(v.Latest, q.Hook.ID)
	v.Book = next
	return Result{Hooks: &v}, nil
}
