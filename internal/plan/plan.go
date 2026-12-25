// Package plan describes what to back up, when, and how long to keep it.
package plan

import (
	"net/http"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"thebackup/internal/refuse"
)

type ArchiveFormat string

const (
	PlainTar ArchiveFormat = "tar"
	GzipTar  ArchiveFormat = "tar.gz"
)

func (f ArchiveFormat) Valid() bool { return f == "" || f == PlainTar || f == GzipTar }

// These are cpmove paths, never shell arguments supplied by the panel.
// A missing requested component fails the capture before promotion.
var ComponentPaths = map[string][]string{
	"mysqlUsers": {MySQLIndexName}, "postgresUsers": {PostgresIndexName},
	"mysql":                  {"mysql", "mysql.sql", "mysql-timestamps"},
	"postgres":               {"psql", "pgsql", "psql.sql", "pgsql.sql"},
	"dns":                    {"dnszones"},
	"cron":                   {"cron"},
	"forwarders":             {ForwardIndexName},
	string(DefaultAddresses): {DefaultAddresses.File()}, string(GlobalFilters): {GlobalFilters.File()}, string(MailboxFilters): {MailboxFilters.File()},
	"mailboxes": {MailboxIndexName},
	"ftp":       {"proftpdpasswd", "proftpd", "ftppasswd", "ftpquota", FTPIndexName},
	"ssl":       {"ssl", "sslkeys", "sslcerts", "apache_tls", "sslhosts"},
	"settings":  {"cp", "userdata", "quota", "homedir_paths", "locale"},
}

const MySQLIndexName = "thebackup-mysql-users.json"
const PostgresIndexName = "thebackup-postgres-users.json"

func ZoneName(name string) bool { return len(name) <= 253 && MailDomain.MatchString(name) }

const ForwardIndexName = "thebackup-forwarders.json"

const FTPIndexName = "thebackup-ftp.json"

func ValidLabels(values []string) bool {
	for _, v := range values {
		if v == "" || len(v) > 128 || !utf8.ValidString(v) || strings.TrimSpace(v) != v || strings.IndexFunc(v, unicode.IsControl) >= 0 || strings.Contains(v, ",") {
			return false
		}
	}
	return true
}

var ScheduleInUse = refuse.New(http.StatusConflict, "Another job runs after this one. Remove that schedule before deleting the job.")
var MailDomain = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

type RouteKind string

const (
	DefaultAddresses RouteKind = "defaultAddresses"
	GlobalFilters    RouteKind = "globalFilters"
	MailboxFilters   RouteKind = "mailboxFilters"
)

var RouteKinds = []RouteKind{DefaultAddresses, GlobalFilters, MailboxFilters}

type RouteFlags struct{ Defaults, Global, Mailbox bool }

func (k RouteKind) Valid() bool  { return slices.Contains(RouteKinds, k) }
func (k RouteKind) File() string { return "thebackup-" + string(k) + ".json" }
func (g *RouteFlags) Set(k RouteKind, on bool) {
	switch k {
	case DefaultAddresses:
		g.Defaults = on
	case GlobalFilters:
		g.Global = on
	case MailboxFilters:
		g.Mailbox = on
	}
}

const MailboxIndexName = "thebackup-mailboxes.json"

const DefaultAttemptMinutes = 12 * 60
const MaxMonitorMinutes = 366 * 24 * 60

var InvalidMonitor = refuse.New(http.StatusBadRequest, "Use whole minutes up to 366 days. The running alert must be earlier than the backup time limit.")

type BackupMonitor struct {
	GapMinutes, RunMinutes, WaitMinutes, LimitMinutes int
}

func (m BackupMonitor) limit() int {
	if m.LimitMinutes > 0 {
		return m.LimitMinutes
	}
	return DefaultAttemptMinutes
}
func (m BackupMonitor) Valid() bool {
	for _, v := range []int{m.GapMinutes, m.RunMinutes, m.WaitMinutes, m.LimitMinutes} {
		if v < 0 || v > MaxMonitorMinutes {
			return false
		}
	}
	return m.RunMinutes < m.limit()
}

func MonitorStart(old, current BackupMonitor, since, now time.Time) time.Time {
	if current.GapMinutes == 0 {
		return time.Time{}
	}
	if old.GapMinutes > 0 && !since.IsZero() {
		return since
	}
	return now.UTC()
}

func ValidRecipient(to string) bool {
	if to == "" {
		return true
	}
	if len(to) > 254 || strings.ContainsAny(to, "\r\n\x00") || strings.HasPrefix(to, "-") {
		return false
	}
	address, err := mail.ParseAddress(to)
	return err == nil && address.Address == to && address.Name == ""
}

// A zero value keeps the behaviour of existing installations.
type Priority string

const (
	High   Priority = "high"
	Normal Priority = "normal"
	Low    Priority = "low"
)

func (p Priority) Valid() bool { return p == "" || p == Normal || p == High || p == Low }

type QueuePolicy struct {
	Backup, Restore, Download, Maintenance Priority
	Retries, DelaySeconds                  int
	SlowMinutes, StaleHours                int
}

func (p QueuePolicy) Valid() bool {
	return p.Backup.Valid() && p.Restore.Valid() && p.Download.Valid() && p.Maintenance.Valid() &&
		p.Retries >= 0 && p.Retries <= 3 && (p.DelaySeconds == 0 || p.DelaySeconds >= 5 && p.DelaySeconds <= 3600) &&
		p.SlowMinutes >= 0 && p.SlowMinutes <= 10080 && p.StaleHours >= 0 && p.StaleHours <= 8760
}

type QueueLimits struct {
	Workers, BackupWorkers int
	Paused                 bool
}

const MaxWorkers = 16

func (l QueueLimits) Valid() bool {
	return l.Workers >= 1 && l.Workers <= MaxWorkers && l.BackupWorkers >= 1 && l.BackupWorkers <= l.Workers
}

var (
	LockWindow = refuse.New(http.StatusBadRequest, "An Object Lock period cannot decrease and must cover the calendar retention window plus 20%.")
)
