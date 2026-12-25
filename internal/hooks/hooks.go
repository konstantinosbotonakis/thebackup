// Package hooks runs programs of the administrator before and after jobs.
package hooks

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

const File = "automation-hooks"
const hookUser = "thebackup-hooks"
const hookDir = "/usr/local/libexec/thebackup-hooks"
const MaxHooks = 32
const maxHookSeconds = 120

var hookFilename = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
var Changed = refuse.New(http.StatusConflict, "The hook, program or target changed. Reload the hooks and review your selection.")
var Invalid = refuse.New(http.StatusBadRequest, "Use a unique hook name, a supported event and a timeout from 1 to 120 seconds.")
var hookUnavailable = refuse.New(http.StatusBadRequest, "Check the hook program and the dedicated service account before enabling this hook.")
var Blocked = errors.New("A server check stopped this operation. Contact the server administrator.")

type Definition struct {
	ID, Name, Event, When    string
	Script, SHA256, Runner   string
	Account, Binding, PlanID string
	Timeout                  int
	Fields                   []string
	Disabled                 bool
}
type Book struct {
	Revision string
	Items    []Definition
}

type Target struct {
	Account, Binding string
	Plans            map[string]string
}
type LastRun struct {
	Account string
	Started time.Time
	Result  job.HookReport
}
type View struct {
	Latest map[string]LastRun
	Book
	Programs map[string]string
	Runner   string
	Targets  []Target
	Shared   map[string]string
	Clones   map[string]string
}

func WholeEvent(event string) bool { return event == "backupJob" || event == "cloneJob" }

func (h Definition) Valid() bool {
	if !system.Digest.MatchString(h.ID) || h.Name == "" || h.Name != strings.TrimSpace(h.Name) || utf8.RuneCountInString(h.Name) > 80 || strings.IndexFunc(h.Name, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == utf8.RuneError }) >= 0 {
		return false
	}
	if !hookFilename.MatchString(h.Script) || !system.Digest.MatchString(h.SHA256) || !system.Digest.MatchString(h.Runner) || h.Timeout < 1 || h.Timeout > maxHookSeconds {
		return false
	}
	if h.When != "before" && h.When != "after" || !slices.Contains([]string{"backupJob", "cloneJob", "backup", "clone", "restore", "download", "index", "check", "sync", "compact"}, h.Event) {
		return false
	}
	if h.Account != "" && (!system.Username.MatchString(h.Account) || !system.Digest.MatchString(h.Binding)) || h.Account == "" && h.Binding != "" {
		return false
	}
	if WholeEvent(h.Event) {
		if h.Account != "" || h.Binding != "" || h.PlanID != "" && !system.Digest.MatchString(h.PlanID) {
			return false
		}
	} else if h.PlanID != "" && (h.Event != "backup" && h.Event != "clone" || h.Event == "clone" && h.PlanID == "default" || h.PlanID != "default" && !system.Digest.MatchString(h.PlanID)) {
		return false
	}
	for i, field := range h.Fields {
		if !slices.Contains([]string{"plan", "point", "timing", "size", "definition"}, field) || slices.Contains(h.Fields[:i], field) || field == "point" && WholeEvent(h.Event) || field == "definition" && !WholeEvent(h.Event) {
			return false
		}
	}
	return true
}

func (b Book) Valid() bool {
	if !system.Digest.MatchString(b.Revision) || b.Items == nil || len(b.Items) > MaxHooks {
		return false
	}
	for i, h := range b.Items {
		if !h.Valid() {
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
func LoadHooks(dir string) (Book, error) {
	var b Book
	file := filepath.Join(dir, File)
	if err := system.Private(file, false); errors.Is(err, os.ErrNotExist) {
		return b, nil
	} else if err != nil {
		return b, err
	}
	f, err := os.Open(file)
	if err != nil {
		return b, err
	}
	defer f.Close()
	if system.ReadJSON(f, &b) != nil || !b.Valid() {
		return Book{}, refuse.Invalid
	}
	return b, nil
}

// Registrations are recoverable data. Executables are installed separately
// by root. Never run imported hooks before a local administrator reviews them.
func ImportHooks(dir, stage string) error {
	book, err := LoadHooks(dir)
	if err != nil || len(book.Items) == 0 {
		return err
	}
	for i := range book.Items {
		book.Items[i].Disabled = true
	}
	book.Revision = system.Token()
	return system.WriteJSON(filepath.Join(stage, File), book)
}

func (v View) Check(h Definition) error {
	if v.Runner == "" || v.Programs[h.Script] == "" {
		return hookUnavailable
	}
	if h.Runner != v.Runner || h.SHA256 != v.Programs[h.Script] {
		return Changed
	}
	var plans map[string]string
	if h.Account != "" {
		i := slices.IndexFunc(v.Targets, func(t Target) bool { return t.Account == h.Account && t.Binding == h.Binding })
		if i < 0 {
			return Changed
		}
		plans = v.Targets[i].Plans
	}
	if WholeEvent(h.Event) {
		if h.PlanID != "" && (h.Event == "cloneJob" && v.Clones[h.PlanID] == "" || h.Event == "backupJob" && v.Shared[h.PlanID] == "") {
			return Changed
		}
		return nil
	}
	if h.Event == "clone" && h.PlanID != "" && v.Clones[h.PlanID] == "" {
		return Changed
	}
	if h.Event != "clone" && h.PlanID != "" && h.PlanID != "default" && plans[h.PlanID] == "" && v.Shared[h.PlanID] == "" {
		return Changed
	}
	return nil
}
