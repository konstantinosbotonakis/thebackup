package service

import (
	"context"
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

type hookChange struct {
	Approval string
	Hook     *hooks.Definition
}

// hookEdit changes the copied list at pos, which is -1 for a new hook.
type hookEdit func(items []hooks.Definition, pos int, h hooks.Definition) ([]hooks.Definition, error)

func removeHook(items []hooks.Definition, pos int, _ hooks.Definition) ([]hooks.Definition, error) {
	if pos < 0 {
		return nil, refuse.Missing
	}
	return slices.Delete(items, pos, pos+1), nil
}

func disableHook(items []hooks.Definition, pos int, _ hooks.Definition) ([]hooks.Definition, error) {
	if pos < 0 {
		return nil, refuse.Missing
	}
	items[pos].Disabled = true
	return items, nil
}

func saveHook(view hooks.View) hookEdit {
	return func(items []hooks.Definition, pos int, h hooks.Definition) ([]hooks.Definition, error) {
		if pos < 0 && h.ID != "" {
			return nil, refuse.Missing
		}
		if err := view.Check(h); err != nil {
			return nil, err
		}
		h.Name = strings.TrimSpace(h.Name)
		h.Fields = plan.Normalized(h.Fields)
		if pos < 0 {
			h.ID = system.Token()
			return append(items, h), nil
		}
		items[pos] = h
		return items, nil
	}
}

func (in hookChange) apply(b hooks.Book, edit hookEdit) (hooks.Book, error) {
	if in.Approval != b.Revision {
		return b, hooks.Changed
	}
	if in.Hook == nil {
		return b, refuse.Invalid
	}
	pos := slices.IndexFunc(b.Items, func(old hooks.Definition) bool { return old.ID == in.Hook.ID })
	items, err := edit(slices.Clone(b.Items), pos, *in.Hook)
	if err != nil {
		return b, err
	}
	next := hooks.Book{Revision: system.Token(), Items: items}
	if !next.Valid() {
		return b, hooks.Invalid
	}
	return next, nil
}

func (s *Service) showHooks(context.Context, *call, noInput) (Result, error) {
	v := s.hookOptions()
	return Result{Hooks: &v}, nil
}

func (s *Service) changeHooks(edit func(hooks.View) hookEdit) func(context.Context, *call, hookChange) (Result, error) {
	return func(_ context.Context, _ *call, in hookChange) (Result, error) {
		v := s.hookOptions()
		s.hooks.mu.Lock()
		defer s.hooks.mu.Unlock()
		next, err := in.apply(s.hooks.book, edit(v))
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
		delete(v.Latest, in.Hook.ID)
		v.Book = next
		return Result{Hooks: &v}, nil
	}
}
