package cron

import (
	"crypto/sha256"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

var (
	BadCron        = refuse.New(http.StatusBadRequest, "unsupported cron table. Check the file format and schedule syntax")
	Changed        = refuse.New(http.StatusConflict, "the cron table has changed. Compare the schedules again")
	Unverified     = errors.New("cron update could not be verified")
	Shell          = refuse.New(http.StatusBadRequest, "The saved schedule runs its commands with a different shell. Add the missing jobs instead, or ask the server administrator.")
	cronAssignment = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]*[ \\t]*=")
	cronJobLine    = regexp.MustCompile("^(@[a-zA-Z]+|[a-zA-Z0-9*,/~\\-]+(?:[ \\t]+[a-zA-Z0-9*,/~\\-]+){4})[ \\t]+(.+)$")
)

const maxCronBytes = 1 << 20
const maxCronJobs = 2000

// An absent crontab and an installed empty crontab have distinct undo actions.
type Table struct {
	Present bool
	Text    string
}

type cronEntry struct {
	Schedule, Command string
	Status            string
	line, shell       string
	environment       [32]byte
	insert            int
}

type Review struct {
	Revision        string
	Current, Backup Table
	Jobs            []cronEntry
	CurrentJobs     int
	OtherShell      bool `json:"-"`
}

type cronFile struct {
	jobs []cronEntry
	// Where a job can be inserted without inheriting different variables.
	slots map[[32]byte]int
}

func parseCron(table Table) (cronFile, error) {
	var f cronFile
	raw := table.Text
	if len(raw) > maxCronBytes {
		return f, refuse.TooLarge
	}
	if raw != "" && (!table.Present || !strings.HasSuffix(raw, "\n")) || !utf8.ValidString(raw) {
		return f, BadCron
	}
	for _, r := range raw {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)) {
			return f, BadCron
		}
	}
	f.slots = make(map[[32]byte]int)
	var env [32]byte
	shell := defaultShell
	hash := sha256.New()
	offset := 0
	for line := range strings.SplitSeq(strings.TrimSuffix(raw, "\n"), "\n") {
		trimmed := strings.TrimLeft(line, " \t")
		if len(line) > 8192 {
			return f, BadCron
		}
		switch {
		case trimmed == "" || strings.HasPrefix(trimmed, "#"):
		case cronAssignment.MatchString(trimmed):
			f.slots[env] = offset
			hash.Write([]byte(trimmed + "\n"))
			hash.Sum(env[:0])
			if next, ok := cronShell(trimmed); ok {
				shell = next
			}
		default:
			parts := cronJobLine.FindStringSubmatch(trimmed)
			if parts == nil || strings.TrimSpace(parts[2]) == "" || len(f.jobs) >= maxCronJobs {
				return f, BadCron
			}
			schedule := strings.Join(strings.Fields(parts[1]), " ")
			f.jobs = append(f.jobs, cronEntry{Schedule: schedule, Command: parts[2], line: line, shell: shell, environment: env})
		}
		offset += len(line) + 1
	}
	f.slots[env] = len(raw)
	return f, nil
}

func (e cronEntry) key() string {
	s := strings.ToLower(e.Schedule)
	switch s {
	case "@annually", "@yearly":
		s = "0 0 1 1 *"
	case "@monthly":
		s = "0 0 1 * *"
	case "@weekly":
		s = "0 0 * * 0"
	case "@daily", "@midnight":
		s = "0 0 * * *"
	case "@hourly":
		s = "0 * * * *"
	}
	return s + "\x00" + e.Command
}

func CompareCron(account, point string, uid uint32, current, backup Table) (Review, error) {
	var review Review
	if !backup.Present {
		return review, refuse.Missing
	}
	live, err := parseCron(current)
	if err != nil {
		return review, err
	}
	saved, err := parseCron(backup)
	if err != nil {
		return review, err
	}
	scheduled := map[string]bool{}
	seen := map[string]bool{}
	commands := map[string]bool{}
	for _, e := range live.jobs {
		scheduled[e.key()] = true
		commands[e.Command] = true
	}
	for i := range saved.jobs {
		e := &saved.jobs[i]
		pos, compatible := live.slots[e.environment]
		e.insert = pos
		switch {
		case scheduled[e.key()]:
			e.Status = "present"
		case seen[e.key()]:
			e.Status = "duplicate"
		case !compatible:
			e.Status = "environment"
		case commands[e.Command]:
			e.Status = "rescheduled"
		default:
			e.Status = "missing"
		}
		if compatible {
			seen[e.key()] = true
		}
	}
	review = Review{Revision: system.ReviewDigest([]any{account, point, uid, current, backup}), Current: current, Backup: backup, Jobs: saved.jobs, CurrentJobs: len(live.jobs)}
	return review, nil
}

// defaultShell runs the jobs above the first SHELL line.
const defaultShell = "/bin/sh"

// cronShell reads the shell out of a line that sets one.
func cronShell(line string) (string, bool) {
	name, value, _ := strings.Cut(line, "=")
	return strings.Trim(strings.TrimSpace(value), `"'`), strings.TrimSpace(name) == "SHELL"
}

// cronShells returns the shell of every job.
func cronShells(table Table) map[string]bool {
	shells := map[string]bool{}
	shell := defaultShell
	for line := range strings.SplitSeq(table.Text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		if !cronAssignment.MatchString(line) {
			shells[shell] = true
		} else if next, ok := cronShell(line); ok {
			shell = next
			shells[shell] = true
		}
	}
	return shells
}

// allowedShells are those that a customer can bring back jobs for. The
// administrator may have put the account in a jail since the backup, and an
// old job would lead out of it.
func allowedShells(live Table, login string) map[string]bool {
	allowed := cronShells(live)
	if len(allowed) == 0 {
		allowed[defaultShell] = true
	}
	allowed[login] = true
	// Nothing holds back somebody who may use an ordinary shell, so a job
	// without a setting of its own is no way out.
	if slices.Contains([]string{"/bin/bash", "/usr/bin/bash", "/bin/sh", "/usr/bin/sh"}, login) {
		allowed[defaultShell] = true
	}
	for _, shell := range jails {
		allowed[shell] = true
	}
	return allowed
}

// jails are the login shells of cPanel that hold an account back.
var jails = []string{"/usr/local/cpanel/bin/jailshell", "/usr/local/cpanel/bin/noshell"}

// LeavesJail tells that an undo would lead a customer out of a jail that the
// administrator chose after the restore.
func LeavesJail(live, previous Table, login string) bool {
	return slices.Contains(jails, login) && !KeepsShell(live, previous, login)
}

// KeepsShell tells if a customer can bring the whole saved table back.
func KeepsShell(live, saved Table, login string) bool {
	allowed := allowedShells(live, login)
	for shell := range cronShells(saved) {
		if !allowed[shell] {
			return false
		}
	}
	return true
}

// Restrict leaves a customer only the jobs and tables that keep the shell. A
// single job can also lead out of the jail: without a setting above it, it goes
// above the line that sets the shell of the current jobs.
func (v *Review) Restrict(login string) {
	v.OtherShell = !KeepsShell(v.Current, v.Backup, login)
	allowed := allowedShells(v.Current, login)
	for i := range v.Jobs {
		if e := &v.Jobs[i]; !allowed[e.shell] && (e.Status == "missing" || e.Status == "rescheduled") {
			e.Status = "environment"
		}
	}
}

// Reconstruct the approved table from trusted records. Only row numbers,
// a comparison fingerprint and the chosen mode cross the write boundary.
func (v Review) Selected(pick *job.CronSelection, replace bool) (Table, error) {
	if pick == nil || !pick.Confirm {
		return Table{}, refuse.Denied
	}
	if pick.Revision != v.Revision {
		return Table{}, Changed
	}
	if replace {
		if len(pick.Selected) > 0 || v.Current == v.Backup {
			return Table{}, refuse.Invalid
		}
		if v.OtherShell {
			return Table{}, Shell
		}
		return v.Backup, nil
	}
	if len(pick.Selected) == 0 || len(pick.Selected)+v.CurrentJobs > maxCronJobs {
		return Table{}, refuse.Invalid
	}
	chosen := make([]bool, len(v.Jobs))
	for _, i := range pick.Selected {
		if i < 0 || i >= len(v.Jobs) || chosen[i] || (v.Jobs[i].Status != "missing" && v.Jobs[i].Status != "rescheduled") {
			return Table{}, refuse.Invalid
		}
		chosen[i] = true
	}
	var b strings.Builder
	start := 0
	for i, e := range v.Jobs {
		if !chosen[i] {
			continue
		}
		// The environment hash is cumulative. Matching prefixes occur in the
		// same order in both tables, even when the caller selects rows out of order.
		if e.insert < start || e.insert > len(v.Current.Text) {
			return Table{}, refuse.Invalid
		}
		b.WriteString(v.Current.Text[start:e.insert])
		b.WriteString(e.line)
		b.WriteByte('\n')
		start = e.insert
	}
	b.WriteString(v.Current.Text[start:])
	if b.Len() > maxCronBytes {
		return Table{}, refuse.TooLarge
	}
	return Table{true, b.String()}, nil
}
