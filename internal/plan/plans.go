package plan

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

type CaptureScope struct {
	// Resolved at execution only. Keep the saved scope and retention key unchanged.
	OwnedDumps  map[DatabaseEngine]*DatabaseFilter `json:"-"`
	ExcludeJunk bool                               `json:",omitempty"`
	Format      ArchiveFormat                      `json:",omitempty"`
	Parts       []string
	Include     []string
	Exclude     []string
	MySQL       *DatabaseFilter `json:",omitempty"`
	Postgres    *DatabaseFilter `json:",omitempty"`
}

type Trigger struct {
	At       string
	Calendar Calendar
	Last     string `json:",omitempty"`
}

type BackupPlan struct {
	LockDays     int           `json:",omitempty"`
	Monitor      BackupMonitor `json:",omitzero"`
	MonitorSince time.Time     `json:",omitzero"`
	Priority     Priority      `json:",omitempty"`
	NoRetry      bool          `json:",omitempty"`
	ID, Name     string
	Disabled     bool
	Scope        CaptureScope
	Times        []Trigger
	Retention    Retention
}

func (s CaptureScope) Has(part string) bool { return slices.Contains(s.Parts, part) }

func Normalized(list []string) []string {
	if len(list) == 0 {
		return nil
	}
	result := slices.Clone(list)
	slices.Sort(result)
	return slices.Compact(result)
}

func normalizePaths(paths []string) []string {
	out := slices.Clone(paths)
	for i, p := range out {
		out[i] = strings.TrimSuffix(p, "/")
	}
	return Normalized(out)
}

func validRule(name string, pattern bool) bool {
	if !system.ValidPath(name) || name != strings.TrimSpace(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 || strings.ContainsAny(name, "!$\\") {
		return false
	}
	if !pattern {
		return !strings.ContainsAny(name, "*?[]")
	}
	_, err := path.Match(name, "")
	return err == nil
}

func (s CaptureScope) Valid(directory bool) bool {
	if !s.Format.Valid() || len(s.Parts) == 0 {
		return false
	}
	for _, part := range s.Parts {
		if directory != (part == "directory") {
			return false
		}
		if part == "account" || part == "directory" {
			if len(s.Parts) != 1 {
				return false
			}
			continue
		}
		if part != "home" && part != "mail" && len(ComponentPaths[part]) == 0 {
			return false
		}
	}
	for _, engine := range DatabaseEngines {
		if filter := s.Filter(engine); filter != nil && (!s.Has(string(engine)) || !filter.valid(engine)) {
			return false
		}
	}
	if s.ExcludeJunk && (directory || !s.Has("mail") && !s.Has("account")) {
		return false
	}
	if len(s.Include) > 0 && !directory && !s.Has("home") {
		return false
	}
	if len(s.Exclude) > 0 && !directory && !s.Has("home") && !s.Has("mail") && !s.Has("account") {
		return false
	}
	for _, name := range s.Include {
		if !validRule(name, false) || !directory && system.Inside("mail", name) {
			return false
		}
	}
	for _, name := range s.Exclude {
		if !validRule(name, true) {
			return false
		}
	}
	return true
}

func (p BackupPlan) Group() string {
	if p.ID == "" {
		if p.Scope.Format != "" {
			return "default:" + string(p.Scope.Format)
		}
		return ""
	}
	if p.Scope.FilteredDB() {
		// Different membership must not expire a former selection's history.
		parts := []any{p.Scope}
		for _, e := range DatabaseEngines {
			if f := p.Scope.Filter(e); f != nil {
				parts = append(parts, f.Selected)
			}
		}
		return p.ID + ":" + system.ReviewDigest(parts)
	}
	b, _ := json.Marshal(p.Scope)
	sum := sha256.Sum256(b)
	return p.ID + ":" + hex.EncodeToString(sum[:])
}

func (p BackupPlan) Tag() string {
	filter := "all"
	if len(p.Scope.Include)+len(p.Scope.Exclude) > 0 || p.Scope.FilteredDB() || p.Scope.ExcludeJunk {
		filter = "filtered"
	}
	return "tb-job:" + p.Group() + ":" + strings.Join(p.Scope.Parts, "+") + ":" + filter
}

func RemovePlan(plans []BackupPlan, id string) ([]BackupPlan, error) {
	i := slices.IndexFunc(plans, func(p BackupPlan) bool { return p.ID == id })
	if i < 0 {
		return plans, refuse.Missing
	}
	return slices.Delete(slices.Clone(plans), i, i+1), nil
}

// ChangePlan adds a job, or replaces the one with the same ID.
func ChangePlan(plans []BackupPlan, p BackupPlan, directory bool) ([]BackupPlan, error) {
	plans = slices.Clone(plans)
	i := slices.IndexFunc(plans, func(old BackupPlan) bool { return old.ID == p.ID })
	if i < 0 && p.ID != "" {
		return plans, refuse.Invalid
	}
	if !p.Retention.ValidLock(p.LockDays) || i >= 0 && p.LockDays < plans[i].LockDays {
		return plans, LockWindow
	}
	if !p.Monitor.Valid() {
		return plans, InvalidMonitor
	}
	var old BackupPlan
	if i >= 0 && !plans[i].Disabled {
		old = plans[i]
	}
	p.MonitorSince = MonitorStart(old.Monitor, p.Monitor, old.MonitorSince, time.Now())
	if p.Disabled {
		p.MonitorSince = time.Time{}
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" || utf8.RuneCountInString(p.Name) > 80 || strings.IndexFunc(p.Name, unicode.IsControl) >= 0 || !p.Retention.Valid() || !p.Priority.Valid() {
		return plans, refuse.Invalid
	}
	for n, other := range plans {
		if n != i && strings.EqualFold(p.Name, other.Name) {
			return plans, refuse.Invalid
		}
	}
	p.Scope.Parts = Normalized(p.Scope.Parts)
	p.Scope.Include, p.Scope.Exclude = normalizePaths(p.Scope.Include), normalizePaths(p.Scope.Exclude)
	p.Scope.MySQL, p.Scope.Postgres = p.Scope.MySQL.Normalized(), p.Scope.Postgres.Normalized()
	if !p.Scope.Valid(directory) {
		return plans, refuse.Invalid
	}
	p.Times = slices.Clone(p.Times)
	for n := range p.Times {
		rule := &p.Times[n]
		ts, err := time.Parse("15:04", rule.At)
		if err != nil || ts.Format("15:04") != rule.At || !rule.Calendar.Valid() {
			return plans, refuse.Invalid
		}
		if rule.Calendar.Zone == "" {
			rule.Calendar.Zone = "UTC"
		}
		rule.Last = ""
		for _, prev := range p.Times[:n] {
			if rule.At == prev.At && rule.Calendar == prev.Calendar {
				return plans, refuse.Invalid
			}
		}
		if i >= 0 {
			for _, prev := range plans[i].Times {
				if rule.At == prev.At && rule.Calendar == prev.Calendar {
					rule.Last = prev.Last
					break
				}
			}
		}
	}
	if i < 0 {
		p.ID = system.Token()
		plans = append(plans, p)
	} else {
		plans[i] = p
	}
	return plans, nil
}
