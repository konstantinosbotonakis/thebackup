package main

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
)

type CaptureScope struct {
	// Resolved at execution only. Keep the saved scope and retention key unchanged.
	ownedDumps  map[databaseEngine]*DatabaseFilter
	ExcludeJunk bool          `json:",omitempty"`
	Format      archiveFormat `json:",omitempty"`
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
	Monitor      backupMonitor `json:",omitzero"`
	MonitorSince time.Time     `json:",omitzero"`
	Priority     Priority      `json:",omitempty"`
	NoRetry      bool          `json:",omitempty"`
	ID, Name     string
	Disabled     bool
	Scope        CaptureScope
	Times        []Trigger
	Retention    Retention
}

func (s State) plan(id string) (BackupPlan, error) {
	if id == "" {
		return BackupPlan{LockDays: s.LockDays, Scope: CaptureScope{Format: s.Format}, Retention: s.Retention, Monitor: s.Monitor, MonitorSince: s.MonitorSince}, nil
	}
	for _, p := range s.Plans {
		if p.ID == id {
			return p, nil
		}
	}
	return BackupPlan{}, missing
}

func (s CaptureScope) has(part string) bool { return slices.Contains(s.Parts, part) }

func normalized(list []string) []string {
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
	return normalized(out)
}

func validRule(name string, pattern bool) bool {
	if !validPath(name) || name != strings.TrimSpace(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 || strings.ContainsAny(name, "!$\\") {
		return false
	}
	if !pattern {
		return !strings.ContainsAny(name, "*?[]")
	}
	_, err := path.Match(name, "")
	return err == nil
}

func (s CaptureScope) valid(directory bool) bool {
	if !s.Format.valid() || len(s.Parts) == 0 {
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
		if part != "home" && part != "mail" && len(componentPaths[part]) == 0 {
			return false
		}
	}
	for _, engine := range databaseEngines {
		if filter := s.filter(engine); filter != nil && (!s.has(string(engine)) || !filter.valid(engine)) {
			return false
		}
	}
	if s.ExcludeJunk && (directory || !s.has("mail") && !s.has("account")) {
		return false
	}
	if len(s.Include) > 0 && !directory && !s.has("home") {
		return false
	}
	if len(s.Exclude) > 0 && !directory && !s.has("home") && !s.has("mail") && !s.has("account") {
		return false
	}
	for _, name := range s.Include {
		if !validRule(name, false) || !directory && inside("mail", name) {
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

func (p BackupPlan) group() string {
	if p.ID == "" {
		if p.Scope.Format != "" {
			return "default:" + string(p.Scope.Format)
		}
		return ""
	}
	if p.Scope.filteredDB() {
		// Different membership must not expire a former selection's history.
		parts := []any{p.Scope}
		for _, e := range databaseEngines {
			if f := p.Scope.filter(e); f != nil {
				parts = append(parts, f.selected)
			}
		}
		return p.ID + ":" + reviewDigest(parts)
	}
	b, _ := json.Marshal(p.Scope)
	sum := sha256.Sum256(b)
	return p.ID + ":" + hex.EncodeToString(sum[:])
}

func (p BackupPlan) tag() string {
	filter := "all"
	if len(p.Scope.Include)+len(p.Scope.Exclude) > 0 || p.Scope.filteredDB() || p.Scope.ExcludeJunk {
		filter = "filtered"
	}
	return "tb-job:" + p.group() + ":" + strings.Join(p.Scope.Parts, "+") + ":" + filter
}

func removePlan(plans []BackupPlan, id string) ([]BackupPlan, error) {
	i := slices.IndexFunc(plans, func(p BackupPlan) bool { return p.ID == id })
	if i < 0 {
		return plans, missing
	}
	return slices.Delete(slices.Clone(plans), i, i+1), nil
}

// changePlan adds a job, or replaces the one with the same ID.
func changePlan(plans []BackupPlan, p BackupPlan, directory bool) ([]BackupPlan, error) {
	plans = slices.Clone(plans)
	i := slices.IndexFunc(plans, func(old BackupPlan) bool { return old.ID == p.ID })
	if i < 0 && p.ID != "" {
		return plans, invalid
	}
	if !p.Retention.validLock(p.LockDays) || i >= 0 && p.LockDays < plans[i].LockDays {
		return plans, lockWindow
	}
	if !p.Monitor.valid() {
		return plans, invalidMonitor
	}
	var old BackupPlan
	if i >= 0 && !plans[i].Disabled {
		old = plans[i]
	}
	p.MonitorSince = monitorStart(old.Monitor, p.Monitor, old.MonitorSince, time.Now())
	if p.Disabled {
		p.MonitorSince = time.Time{}
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" || utf8.RuneCountInString(p.Name) > 80 || strings.IndexFunc(p.Name, unicode.IsControl) >= 0 || !p.Retention.valid() || !p.Priority.valid() {
		return plans, invalid
	}
	for n, other := range plans {
		if n != i && strings.EqualFold(p.Name, other.Name) {
			return plans, invalid
		}
	}
	p.Scope.Parts = normalized(p.Scope.Parts)
	p.Scope.Include, p.Scope.Exclude = normalizePaths(p.Scope.Include), normalizePaths(p.Scope.Exclude)
	p.Scope.MySQL, p.Scope.Postgres = p.Scope.MySQL.normalized(), p.Scope.Postgres.normalized()
	if !p.Scope.valid(directory) {
		return plans, invalid
	}
	p.Times = slices.Clone(p.Times)
	for n := range p.Times {
		rule := &p.Times[n]
		ts, err := time.Parse("15:04", rule.At)
		if err != nil || ts.Format("15:04") != rule.At || !rule.Calendar.valid() {
			return plans, invalid
		}
		if rule.Calendar.Zone == "" {
			rule.Calendar.Zone = "UTC"
		}
		rule.Last = ""
		for _, prev := range p.Times[:n] {
			if rule.At == prev.At && rule.Calendar == prev.Calendar {
				return plans, invalid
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
		p.ID = token()
		plans = append(plans, p)
	} else {
		plans[i] = p
	}
	return plans, nil
}

// Coalesce overlapping schedules within a plan. The next worker pass
// picks up any other plans due at the same time. Only save slot markers
// in the same durable state update as the queued job.
func (s *State) due(now time.Time) (string, bool) {
	if s.Off {
		return "", false
	}
	// Rotate after admission so an hourly job that runs for over an hour
	// cannot monopolise an account with several due schedules.
	start := slices.IndexFunc(s.Plans, func(p BackupPlan) bool { return p.ID == s.NextSchedule }) + 1
	for step := 0; step <= len(s.Plans); step++ {
		pos := (start + step) % (len(s.Plans) + 1)
		id := ""
		if pos > 0 {
			id = s.Plans[pos-1].ID
		}
		if slices.ContainsFunc(s.Jobs, func(j Job) bool { return j.active() && j.capture() && j.PlanID == id }) {
			continue
		}
		if pos == 0 {
			slot := s.Calendar.slot(now, s.Schedule)
			if slot == "" || s.LastScheduled >= slot {
				continue
			}
			s.LastScheduled = slot
		} else {
			p := s.Plans[pos-1]
			if p.Disabled {
				continue
			}
			due := false
			for k, tr := range p.Times {
				slot := tr.Calendar.slot(now, tr.At)
				if slot == "" || tr.Last >= slot {
					continue
				}
				if !due {
					p.Times = slices.Clone(p.Times)
					due = true
				}
				p.Times[k].Last = slot
			}
			if !due {
				continue
			}
			s.Plans = slices.Clone(s.Plans)
			s.Plans[pos-1] = p
		}
		s.NextSchedule = ""
		if pos < len(s.Plans) {
			s.NextSchedule = s.Plans[pos].ID
		}
		return id, true
	}
	return "", false
}

func (p Point) supports(part string) bool {
	return !p.Partial || slices.Contains(p.Parts, "account") || slices.Contains(p.Parts, part)
}

func (p Point) files() bool {
	return p.supports("home") || p.supports("mail") || p.supports("directory")
}

func (p Point) comparable(other Point) bool {
	return p.files() && other.files() && p.Partial == other.Partial && (!p.Partial || p.Group == other.Group)
}

func findPoint(points []Point, id string) (Point, bool) {
	if digest.MatchString(id) {
		for _, p := range points {
			if p.ID == id {
				return p, true
			}
		}
	}
	return Point{}, false
}

func (t *Tenant) visiblePoints(uid uint32, s State) []Point {
	if uid == 0 {
		return s.Points
	}
	access := map[string]bool{
		"home": true, "mail": true, "directory": true, "account": true,
		"mysqlUsers": t.dbUserAccess(uid, s, mysqlEngine), "postgresUsers": t.dbUserAccess(uid, s, postgresEngine),
		"mailboxes":  t.mailboxAccess(uid, s),
		"forwarders": t.forwardAccess(uid, s) != (forwardGrants{}),
		"mysql":      t.databaseAccess(uid, s, mysqlEngine), "postgres": t.databaseAccess(uid, s, postgresEngine),
		"dns": t.dnsAccess(uid, s), "cron": t.cronAccess(uid, s), "ssl": t.sslAccess(uid, s), "ftp": t.ftpAccess(uid, s),
	}
	for _, k := range routeKinds {
		access[string(k)] = t.routeAccess(uid, s, k)
	}
	if t.grantStamp(uid) != "" {
		access["home"] = t.permits(uid, "browse", true)
		access["mail"] = access["home"] || t.mailAccess(uid, s)
	}
	var out []Point
	for _, p := range s.Points {
		if p.Partial {
			p.Parts = slices.DeleteFunc(slices.Clone(p.Parts), func(part string) bool {
				return !access[part] || routeKind(part).valid() && !p.MailRules.has(routeKind(part)) || part == "mysqlUsers" && !p.MySQLUserIndex || part == "postgresUsers" && !p.PostgresUserIndex || part == "mailboxes" && !p.MailboxIndex || part == "ftp" && !p.FTPIndex || part == "forwarders" && !p.ForwardIndex
			})
			if len(p.Parts) == 0 {
				continue
			}
		}
		// Comparison needs a stable identifier within this account only.
		if p.Group != "" {
			p.Group = reviewDigest([]string{t.repo.ID, p.Group})
		}
		p.Archive = nil
		p.LockDays = 0
		p.PlanID, p.Original, p.Tree, p.RunID = "", "", "", ""
		p.SelectedDatabases, p.SkippedDatabases = 0, 0
		p.MySQLUserIndex = p.MySQLUserIndex && access["mysqlUsers"]
		p.PostgresUserIndex = p.PostgresUserIndex && access["postgresUsers"]
		p.MailboxIndex = p.MailboxIndex && access["mailboxes"]
		for _, k := range routeKinds {
			p.MailRules.set(k, p.MailRules.has(k) && access[string(k)])
		}
		p.ForwardIndex = p.ForwardIndex && access["forwarders"]
		p.FTPIndex = p.FTPIndex && t.ftpAccess(uid, s)
		out = append(out, p)
	}
	return out
}
