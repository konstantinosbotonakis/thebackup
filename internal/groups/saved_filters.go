package groups

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

var FilterChanged = refuse.New(http.StatusConflict, "The saved filter or its linked jobs changed. Refresh and review the current selection.")
var FilterInUse = refuse.New(http.StatusConflict, "This filter is still linked to a shared job. Remove its links before deleting it.")
var FilterNameTaken = refuse.New(http.StatusBadRequest, "Choose a different filter name. Another filter already uses this one.")
var FilterPattern = refuse.New(http.StatusBadRequest, "This expression for account names is not valid. Check its brackets and special characters.")
var filterInvalid = refuse.New(http.StatusBadRequest, "Enter a name and a valid account selection. Saved filters cannot contain other saved filters.")

type SavedFilter struct {
	ID, Version, Name string
	Filter            GroupFilter
}

// A filter and every job that references it form a single on-disk generation.
type Book struct {
	Schema  int
	Filters []SavedFilter
	Jobs    []GroupJob
}

func LoadGroups(dir string) (Book, error) {
	path := filepath.Join(dir, groupsFile)
	if err := system.Private(path, false); errors.Is(err, os.ErrNotExist) {
		return Book{Schema: 1}, nil
	} else if err != nil {
		return Book{}, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Book{}, err
	}
	b, err := ParseGroupBook(raw)
	if err != nil {
		return b, fmt.Errorf("%s: %w", path, err)
	}
	return b, nil
}
func ParseGroupBook(raw []byte) (Book, error) {
	var b Book
	raw = bytes.TrimSpace(raw)
	// The original file was a list of self-contained jobs. Keep its IDs,
	// schedules, health records and slot receipts intact.
	if len(raw) > 0 && raw[0] == '[' {
		b.Schema = 1
		if system.ReadJSON(bytes.NewReader(raw), &b.Jobs) != nil {
			return Book{}, refuse.Invalid
		}
	} else if system.ReadJSON(bytes.NewReader(raw), &b) != nil || b.Schema != 1 || b.Filters == nil {
		return Book{}, refuse.Invalid
	}
	if b.Jobs == nil {
		return Book{}, refuse.Invalid
	}
	seen := map[string]bool{}
	for i := range b.Filters {
		f := &b.Filters[i]
		// Compare names exactly like the editor does. A stricter rule here would
		// keep the service from starting with names that it accepted before.
		taken := slices.ContainsFunc(b.Filters[:i], func(old SavedFilter) bool { return strings.EqualFold(old.Name, f.Name) })
		if !system.Digest.MatchString(f.ID) || !system.Digest.MatchString(f.Version) || seen[f.ID] || taken || f.Prepare() != nil {
			return Book{}, refuse.Invalid
		}
		seen[f.ID] = true
	}
	for i := range b.Jobs {
		g := &b.Jobs[i]
		id := g.Plan.ID
		taken := slices.ContainsFunc(b.Jobs[:i], func(old GroupJob) bool { return strings.EqualFold(old.Plan.Name, g.Plan.Name) })
		if g.Enrol != "" && (!system.Username.MatchString(g.Enrol) || !system.Digest.MatchString(g.Profile) || g.Filter.Status == "suspended") || g.Enrol == "" && g.Profile != "" {
			return Book{}, refuse.Invalid
		}
		if !g.ValidClone() || !system.Digest.MatchString(id) || !system.Digest.MatchString(g.Version) || seen[id] || taken || g.Filter.Bind(b.Filters) != nil {
			return Book{}, refuse.Invalid
		}
		if _, err := plan.ChangePlan([]plan.BackupPlan{g.Plan}, g.Plan, false); err != nil {
			return Book{}, refuse.Invalid
		}
		seen[id] = true
	}
	if !validLinks(b.Jobs) {
		return Book{}, refuse.Invalid
	}
	return b, nil
}
func (b Book) Save(dir string) error {
	path := filepath.Join(dir, groupsFile)
	if b.Jobs == nil {
		b.Jobs = []GroupJob{}
	}
	if len(b.Filters) == 0 {
		return system.WriteJSON(path, b.Jobs)
	}
	return system.WriteJSON(path, b)
}
func (f *SavedFilter) Prepare() error {
	if f.Name == "" || strings.TrimSpace(f.Name) != f.Name || utf8.RuneCountInString(f.Name) > 80 ||
		strings.IndexFunc(f.Name, func(r rune) bool { return r == utf8.RuneError || unicode.IsControl(r) || unicode.In(r, unicode.Cf) }) >= 0 || f.Filter.Prepare() != nil {
		return filterInvalid
	}
	return nil
}

func (f GroupFilter) Uses(id string) bool {
	if id == "" {
		return false
	}
	for _, row := range f.Rows {
		for _, r := range row {
			if r.Field == "saved" && len(r.Values) == 1 && r.Values[0] == id {
				return true
			}
		}
	}
	return false
}

func (b Book) EditFilter(item SavedFilter, remove bool, now time.Time) (Book, error) {
	idx := slices.IndexFunc(b.Filters, func(v SavedFilter) bool { return v.ID == item.ID })
	if item.ID != "" && (idx < 0 || b.Filters[idx].Version != item.Version) || item.ID == "" && item.Version != "" {
		return b, FilterChanged
	}
	if remove {
		if idx < 0 {
			return b, refuse.Missing
		}
		for _, job := range b.Jobs {
			if job.Filter.Uses(item.ID) {
				return b, FilterInUse
			}
		}
		b.Filters = slices.Delete(slices.Clone(b.Filters), idx, idx+1)
		return b, nil
	}
	item.Name = strings.TrimSpace(item.Name)
	if err := item.Prepare(); err != nil {
		return b, err
	}
	for i, v := range b.Filters {
		if i != idx && strings.EqualFold(v.Name, item.Name) {
			return b, FilterNameTaken
		}
	}
	item.Version = system.Token()
	b.Filters = slices.Clone(b.Filters)
	if idx < 0 {
		item.ID = system.Token()
		b.Filters = append(b.Filters, item)
		return b, nil
	}
	old := b.Filters[idx]
	changed := system.ReviewDigest(old.Filter) != system.ReviewDigest(item.Filter)
	if !changed && old.Name == item.Name {
		return b, nil
	}
	b.Filters[idx] = item
	b.Jobs = slices.Clone(b.Jobs)
	for i := range b.Jobs {
		g := &b.Jobs[i]
		if !g.Filter.Uses(item.ID) {
			continue
		}
		g.Filter.Rows = slices.Clone(g.Filter.Rows)
		for n, row := range g.Filter.Rows {
			row = slices.Clone(row)
			for k, r := range row {
				if r.Field == "saved" && r.Values[0] == item.ID {
					row[k].Version = item.Version
					row[k].Linked = &b.Filters[idx].Filter
				}
			}
			g.Filter.Rows[n] = row
		}
		if changed {
			// Invalidate queued and in-flight selections while preserving Last
			// on each trigger. An edit must not cause the same slot to run twice.
			g.Version = system.Token()
			g.Report = nil
			if !g.Plan.Disabled {
				g.Plan.MonitorSince = plan.MonitorStart(plan.BackupMonitor{}, g.Plan.Monitor, time.Time{}, now)
			}
		}
	}
	return b, nil
}

type FilterChange struct {
	Job, Name, Version, Enrol        string
	Paused                           bool
	Before, After                    int
	Added, Removed, New, Unavailable []string
}
type FilterImpact struct {
	RulesChanged bool
	Approval     string
	Selection    Preview
	Jobs         []FilterChange
}
type LibraryEntry struct {
	SavedFilter
	UsedBy []string
}

func (b Book) Entries() []LibraryEntry {
	links := make(map[string][]string)
	for _, job := range b.Jobs {
		for _, row := range job.Filter.Rows {
			for _, rule := range row {
				if rule.Field == "saved" {
					id := rule.Values[0]
					links[id] = append(links[id], job.Plan.Name)
				}
			}
		}
	}
	var entries []LibraryEntry
	for _, f := range b.Filters {
		names := links[f.ID]
		slices.Sort(names)
		entries = append(entries, LibraryEntry{f, slices.Compact(names)})
	}
	slices.SortFunc(entries, func(a, b LibraryEntry) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return entries
}
func (b Book) DefinitionVersion() string {
	var versions []string
	for _, f := range b.Filters {
		versions = append(versions, f.Version)
	}
	for _, g := range b.Jobs {
		versions = append(versions, g.Version)
	}
	return system.ReviewDigest(versions)
}
