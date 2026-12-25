package main

import (
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const hookFile = "automation-hooks"
const hookUser = "thebackup-hooks"
const hookDir = "/usr/local/libexec/thebackup-hooks"
const maxHooks = 32
const maxHookSeconds = 120

var hookFilename = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
var hookChanged = refuse(http.StatusConflict, "The hook, program or target changed. Reload the hooks and review your selection.")
var hookInvalid = refuse(http.StatusBadRequest, "Use a unique hook name, a supported event and a timeout from 1 to 120 seconds.")
var hookUnavailable = refuse(http.StatusBadRequest, "Check the hook program and the dedicated service account before enabling this hook.")
var hookBlocked = errors.New("A server check stopped this operation. Contact the server administrator.")

type hookDefinition struct {
	ID, Name, Event, When    string
	Script, SHA256, Runner   string
	Account, Binding, PlanID string
	Timeout                  int
	Fields                   []string
	Disabled                 bool
}
type hookBook struct {
	Revision string
	Items    []hookDefinition
}
type hookStore struct {
	mu   sync.RWMutex
	book hookBook
}

type hookTarget struct {
	Account, Binding string
	Plans            map[string]string
}
type hookLastRun struct {
	Account string
	Started time.Time
	Result  hookReport
}
type hookView struct {
	Latest map[string]hookLastRun
	hookBook
	Programs map[string]string
	Runner   string
	Targets  []hookTarget
	Shared   map[string]string
	Clones   map[string]string
}

func wholeEvent(event string) bool { return event == "backupJob" || event == "cloneJob" }

func (h hookDefinition) valid() bool {
	if !digest.MatchString(h.ID) || h.Name == "" || h.Name != strings.TrimSpace(h.Name) || utf8.RuneCountInString(h.Name) > 80 || strings.IndexFunc(h.Name, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == utf8.RuneError }) >= 0 {
		return false
	}
	if !hookFilename.MatchString(h.Script) || !digest.MatchString(h.SHA256) || !digest.MatchString(h.Runner) || h.Timeout < 1 || h.Timeout > maxHookSeconds {
		return false
	}
	if h.When != "before" && h.When != "after" || !slices.Contains([]string{"backupJob", "cloneJob", "backup", "clone", "restore", "download", "index", "check", "sync", "compact"}, h.Event) {
		return false
	}
	if h.Account != "" && (!username.MatchString(h.Account) || !digest.MatchString(h.Binding)) || h.Account == "" && h.Binding != "" {
		return false
	}
	if wholeEvent(h.Event) {
		if h.Account != "" || h.Binding != "" || h.PlanID != "" && !digest.MatchString(h.PlanID) {
			return false
		}
	} else if h.PlanID != "" && (h.Event != "backup" && h.Event != "clone" || h.Event == "clone" && h.PlanID == "default" || h.PlanID != "default" && !digest.MatchString(h.PlanID)) {
		return false
	}
	for i, field := range h.Fields {
		if !slices.Contains([]string{"plan", "point", "timing", "size", "definition"}, field) || slices.Contains(h.Fields[:i], field) || field == "point" && wholeEvent(h.Event) || field == "definition" && !wholeEvent(h.Event) {
			return false
		}
	}
	return true
}

func (b hookBook) valid() bool {
	if !digest.MatchString(b.Revision) || b.Items == nil || len(b.Items) > maxHooks {
		return false
	}
	for i, h := range b.Items {
		if !h.valid() {
			return false
		}
		for _, prev := range b.Items[:i] {
			if h.ID == prev.ID || strings.EqualFold(h.Name, prev.Name) {
				return false
			}
		}
	}
	return true
}
func loadHooks(dir string) (hookBook, error) {
	var b hookBook
	file := filepath.Join(dir, hookFile)
	if err := private(file, false); errors.Is(err, os.ErrNotExist) {
		return b, nil
	} else if err != nil {
		return b, err
	}
	f, err := os.Open(file)
	if err != nil {
		return b, err
	}
	defer f.Close()
	if readJSON(f, &b) != nil || !b.valid() {
		return hookBook{}, invalid
	}
	return b, nil
}

// Registrations are recoverable data. Executables are installed separately
// by root. Never run imported hooks before a local administrator reviews them.
func importHooks(dir, stage string) error {
	book, err := loadHooks(dir)
	if err != nil || len(book.Items) == 0 {
		return err
	}
	for i := range book.Items {
		book.Items[i].Disabled = true
	}
	book.Revision = token()
	return writeJSON(filepath.Join(stage, hookFile), book)
}

func (s *hookStore) snapshot() hookBook {
	if s == nil {
		return hookBook{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.book
}

func (s *Service) hookOptions() hookView {
	runner, _ := hookCredential()
	view := hookView{hookBook: s.hooks.snapshot(), Shared: map[string]string{}, Clones: map[string]string{}, Programs: map[string]string{}, Latest: map[string]hookLastRun{}}
	configured := map[string]string{}
	for _, hook := range view.Items {
		configured[reviewDigest(hook)] = hook.ID
	}
	if runner != nil {
		view.Runner = reviewDigest(runner)
		view.Programs = hookPrograms(runner.Gid)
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
				view.Latest[id] = hookLastRun{"", run.Started, result}
			}
		}
	}
	tenants := s.registry()
	for _, name := range slices.Sorted(maps.Keys(tenants)) {
		t := tenants[name]
		if t.repo.Held != nil {
			continue
		}
		target := hookTarget{name, t.repo.ID, map[string]string{}}
		state := t.view()
		for _, job := range state.Jobs {
			for _, run := range job.Hooks {
				id := configured[run.Version]
				latest := view.Latest[id]
				if id != "" && (job.Started.After(latest.Started) || job.Started.Equal(latest.Started) && run.Attempt > latest.Result.Attempt) {
					view.Latest[id] = hookLastRun{name, job.Started, run}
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

func (v hookView) check(h hookDefinition) error {
	if v.Runner == "" || v.Programs[h.Script] == "" {
		return hookUnavailable
	}
	if h.Runner != v.Runner || h.SHA256 != v.Programs[h.Script] {
		return hookChanged
	}
	var plans map[string]string
	if h.Account != "" {
		i := slices.IndexFunc(v.Targets, func(t hookTarget) bool { return t.Account == h.Account && t.Binding == h.Binding })
		if i < 0 {
			return hookChanged
		}
		plans = v.Targets[i].Plans
	}
	if wholeEvent(h.Event) {
		if h.PlanID != "" && (h.Event == "cloneJob" && v.Clones[h.PlanID] == "" || h.Event == "backupJob" && v.Shared[h.PlanID] == "") {
			return hookChanged
		}
		return nil
	}
	if h.Event == "clone" && h.PlanID != "" && v.Clones[h.PlanID] == "" {
		return hookChanged
	}
	if h.Event != "clone" && h.PlanID != "" && h.PlanID != "default" && plans[h.PlanID] == "" && v.Shared[h.PlanID] == "" {
		return hookChanged
	}
	return nil
}

func (b hookBook) change(q Request, view hookView) (hookBook, error) {
	if q.Approval != b.Revision {
		return b, hookChanged
	}
	if q.Hook == nil {
		return b, invalid
	}
	h := *q.Hook
	next := hookBook{Revision: token(), Items: slices.Clone(b.Items)}
	pos := slices.IndexFunc(b.Items, func(old hookDefinition) bool { return old.ID == h.ID })
	if pos < 0 && (h.ID != "" || q.Action != "saveHook") {
		return b, missing
	}
	switch q.Action {
	case "removeHook":
		next.Items = slices.Delete(next.Items, pos, pos+1)
	case "disableHook":
		next.Items[pos].Disabled = true
	case "saveHook":
		if err := view.check(h); err != nil {
			return b, err
		}
		h.Name = strings.TrimSpace(h.Name)
		h.Fields = normalized(h.Fields)
		if pos < 0 {
			h.ID = token()
			next.Items = append(next.Items, h)
		} else {
			next.Items[pos] = h
		}
	default:
		return b, invalid
	}
	if !next.valid() {
		return b, hookInvalid
	}
	return next, nil
}

func (s *Service) hookAction(q Request, uid uint32) (Result, error) {
	if uid != 0 {
		return Result{}, denied
	}
	v := s.hookOptions()
	if q.Action == "hooks" {
		return Result{Hooks: &v}, nil
	}
	s.hooks.mu.Lock()
	defer s.hooks.mu.Unlock()
	next, err := s.hooks.book.change(q, v)
	if err != nil {
		return Result{}, err
	}
	lock, err := acquire("enrol.lock")
	if err != nil {
		return Result{}, err
	}
	defer lock.Close()
	if err = writeJSON(filepath.Join(configDir, hookFile), next); err != nil {
		return Result{}, err
	}
	s.hooks.book = next
	delete(v.Latest, q.Hook.ID)
	v.hookBook = next
	return Result{Hooks: &v}, nil
}
