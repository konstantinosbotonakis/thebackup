// Package job holds the state of an account and its jobs, and decides which
// backups expire.
package job

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

const ActivityFile = "activity-retention"

// This policy never opens a backup repository. Recent jobs are a filtered
// view of retained activity, not a second copy of the account journal.
type ActivityPolicy struct {
	Revision                       string
	LogDays, AlertDays, QueueHours int
	Paused                         bool
}

func (p ActivityPolicy) Valid() bool {
	return p.LogDays >= 0 && p.LogDays <= 36500 && p.AlertDays >= 0 && p.AlertDays <= 36500 && p.QueueHours >= 0 && p.QueueHours <= 8760
}
func LoadActivity(dir string) (ActivityPolicy, error) {
	var p ActivityPolicy
	err := system.ReadPrivateJSON(filepath.Join(dir, ActivityFile), &p)
	if errors.Is(err, os.ErrNotExist) {
		return ActivityPolicy{QueueHours: 48}, nil
	}
	if err != nil || !p.Valid() || !system.Digest.MatchString(p.Revision) {
		return ActivityPolicy{}, refuse.ActivityInvalid
	}
	return p, nil
}
func ImportActivity(src, dst string) error {
	p, err := LoadActivity(src)
	if err != nil || p.Revision == "" {
		return err
	}
	p.Revision = system.Token()
	p.Paused = p.LogDays > 0 || p.AlertDays > 0
	return system.WriteJSON(filepath.Join(dst, ActivityFile), p)
}

type CloneStats struct {
	Bytes, Sent, Skipped int64
	Refresh              bool
}
type ConditionReceipt struct {
	Version, Role string
	Count         int
}

type CronSelection struct {
	Revision string
	Selected []int
	Confirm  bool
}
type DBUserSelection struct {
	Revision         string
	Confirm, Replace bool
	Targets          map[string]string
}

type DNSSelection struct {
	Revision string
	Groups   []int
}

func (j Job) Slow(p plan.QueuePolicy, now time.Time) bool {
	return j.State == "Running" && !j.Started.IsZero() && p.SlowMinutes > 0 && now.Sub(j.Started) >= time.Duration(p.SlowMinutes)*time.Minute
}

// Retry only known pre-publication failures or the idempotent copy phase.
// Never rerun a restore, a delete, an integrity failure or a cancelled job.
func (j Job) Retryable(err error) bool {
	if j.RetryLimit < 1 || j.RetryLimit > 3 || j.Attempt < 1 || j.Attempt > j.RetryLimit || j.DelaySeconds < 5 || j.DelaySeconds > 3600 {
		return false
	}
	if !(j.Capture() && (j.Stage == "capture" || j.Stage == "replicate") || j.Action == "sync" && j.Stage == "replicate") {
		return false
	}
	if errors.Is(err, refuse.PublicationUnknown) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var failure *exec.ExitError
	if !errors.As(err, &failure) {
		return false
	}
	switch failure.ExitCode() {
	case 1, 3, 11:
		return true
	default:
		return false
	}
}

func Published(pts []storage.Point, j Job) bool {
	return slices.ContainsFunc(pts, func(pt storage.Point) bool {
		return pt.RunID == j.ID && pt.PlanID == j.PlanID && (pt.Archive == nil || pt.Archive.Snapshot != "")
	})
}

type ForwardGrants struct{ Address, Domain bool }
type ForwardSelection struct {
	Revision                  string
	Selected                  []int
	Confirm, External, Domain bool
}

type FTPSelection struct {
	Revision              string
	Confirm, KeepPassword bool
}

// Each shared invocation has a separate ID. Account attempts retain that
// ID across retries. A gate releases the workers only after the before
// results are durable, and pins their receipts until totals are durable.
const (
	gateClosed uint32 = iota
	GateOpen
	GateSettled
)

func (j Job) PinnedRun() bool { return j.GroupGate != nil && j.GroupGate.Load() != GateSettled }

type HookReport struct {
	Name, When, Status, Version string
	Attempt                     int
	Millis                      int64
}

type Job struct {
	GroupRun                               string              `json:",omitempty"`
	GroupBytes, GroupFiles                 int64               `json:",omitempty"`
	GroupGate                              *atomic.Uint32      `json:"-"`
	RouteKind                              plan.RouteKind      `json:",omitempty"`
	Routing                                *RouteSelection     `json:",omitempty"`
	Routes                                 int                 `json:",omitempty"`
	CloneBinding                           string              `json:",omitempty"`
	Clone                                  *CloneStats         `json:",omitempty"`
	PrepareSwap, CanSwap                   bool                `json:",omitempty"`
	LiveName                               string              `json:",omitempty"` // What cPanel calls the saved database after a rename of the account.
	DBStamp                                string              `json:",omitempty"`
	LockSet                                string              `json:",omitempty"`
	DBUser                                 *DBUserSelection    `json:",omitempty"`
	DBEngine                               plan.DatabaseEngine `json:",omitempty"`
	DBCreated                              bool                `json:",omitempty"`
	DBGrants                               int                 `json:",omitempty"`
	Grant                                  string              `json:",omitempty"`
	LimitMinutes                           int                 `json:",omitempty"`
	Hooks                                  []HookReport        `json:",omitempty"`
	Conditions                             *ConditionReceipt   `json:",omitempty"`
	Format                                 plan.ArchiveFormat  `json:",omitempty"`
	Forward                                *ForwardSelection   `json:",omitempty"`
	ForwardKinds                           ForwardGrants       `json:",omitzero"`
	Forwarded                              int                 `json:",omitempty"`
	GroupVersion                           string              `json:",omitempty"`
	Mailbox                                *MailboxSelection   `json:",omitempty"`
	RestrictionsApplied                    bool                `json:",omitempty"`
	MailboxCreated                         bool                `json:",omitempty"`
	FTP                                    *FTPSelection       `json:",omitempty"`
	FTPUndoHash                            string              `json:",omitempty"`
	FTPCreated, FTPReset                   bool                `json:",omitempty"`
	SSL                                    *SSLSelection       `json:",omitempty"`
	SSLUndoHash                            string              `json:",omitempty"`
	Cron                                   *CronSelection      `json:",omitempty"`
	DNS                                    *DNSSelection       `json:",omitempty"`
	DNSUndoHash                            string              `json:",omitempty"`
	DNSChanges                             int                 `json:",omitempty"`
	Priority                               plan.Priority       `json:",omitempty"`
	Attempt, RetryLimit, DelaySeconds      int                 `json:",omitempty"`
	Paused                                 bool                `json:",omitempty"`
	Unconfirmed                            bool                `json:",omitempty"`
	Return                                 bool                `json:",omitempty"` // Activate after creation.
	Started, RetryAt                       time.Time
	Stage, Problem                         string      `json:",omitempty"`
	Warning                                string      `json:",omitempty"` // The backup is saved, but not everything is in it.
	Databases                              []string    `json:",omitempty"` // Those that are not complete in this backup.
	PlanID, PlanName                       string      `json:",omitempty"`
	MessageKey                             string      `json:",omitempty"`
	Merge                                  bool        `json:",omitempty"`
	Target, Folder                         string      `json:",omitempty"`
	Messages                               int         `json:",omitempty"`
	Reused, CanRestoreMail                 bool        `json:",omitempty"`
	Parent                                 string      `json:",omitempty"`
	Overwrite, CanReview, CanUndo          bool        `json:",omitempty"`
	Totals                                 *FileTotals `json:",omitempty"`
	Tables                                 int         `json:",omitempty"`
	CleanupUser                            string      `json:",omitempty"`
	CanCancel, CanFetch                    bool        `json:",omitempty"`
	ID, Action, Point, Path, State, Result string
	UID                                    uint32
	Created, Finished                      time.Time
}

type CloneStamp struct {
	Version string
	Time    time.Time
}

type State struct {
	Seen                                   time.Time                 `json:"-"`          // The last look at the schedules.
	Off                                    bool                      `json:",omitempty"` // No new backups.
	Copied                                 map[string]time.Time      `json:",omitempty"`
	RoutingEpoch                           map[plan.RouteKind]string `json:",omitempty"`
	MailRules                              plan.RouteFlags           `json:",omitzero"`
	LastClone                              map[string]CloneStamp     `json:",omitempty"`
	MySQLReplace, PostgresReplace          bool                      `json:",omitempty"`
	LockDays                               int                       `json:",omitempty"`
	MySQLUsers, PostgresUsers              bool
	Monitor                                plan.BackupMonitor `json:",omitzero"`
	MonitorSince                           time.Time          `json:",omitzero"`
	Format                                 plan.ArchiveFormat `json:",omitempty"`
	ForwardRecovery, DomainForwardRecovery bool
	GroupSlots                             map[string]string `json:",omitempty"`
	Tags                                   []string          `json:",omitempty"`
	FTPRecovery, MailboxRecovery           bool
	MailboxRestrictions                    bool
	SSLRecovery                            bool
	CronRecovery                           bool
	DNSRecovery                            bool
	QueuePolicy                            plan.QueuePolicy
	RecoveredFrom                          string            `json:",omitempty"`
	ExpiryHold                             bool              `json:",omitempty"`
	NextSchedule                           string            `json:",omitempty"`
	Plans                                  []plan.BackupPlan `json:",omitempty"`
	MailRecovery                           bool
	OriginalRestore                        bool
	DatabaseRecovery                       bool
	PostgresRecovery                       bool
	AlertEmail                             string
	LastAlert                              time.Time
	Calendar                               plan.Calendar
	Retention                              plan.Retention
	Notes                                  map[string]plan.Annotation
	Points                                 []storage.Point
	Jobs                                   []Job
	Schedule, LastScheduled                string
	OnDemand                               bool
	LastRequest, Checked, Indexed          time.Time
	Compacted                              time.Time `json:",omitzero"`
}

type RouteSelection struct {
	Kind                             plan.RouteKind
	Revision                         string
	Selected                         []int
	Confirm, External, Loss, Replace bool
}

type MailboxSelection struct {
	Revision     string
	Confirm      bool
	Restrictions bool `json:",omitempty"`
}

func (j Job) UsesBackupWorker() bool { return j.Capture() || j.Action == "clone" }
func (j Job) Capture() bool          { return j.Action == "backup" || j.Action == "scheduled" }
func (j Job) Pending() bool          { return j.State == "Queued" || j.State == "Retrying" }
func (j Job) Active() bool           { return j.Pending() || j.State == "Running" }
func (s State) JobIndex(id string) int {
	return slices.IndexFunc(s.Jobs, func(j Job) bool { return j.ID == id })
}

// copied runs after each secondary holds every recovery point.
func Replicate(ctx context.Context, r storage.Repository, capture *Job, copied func(keyID string)) error {
	var failures []error
	if err := ProtectCurrent(ctx, r, capture); err != nil {
		failures = append(failures, err)
	}
	if len(r.Copies) > 0 {
		if err := r.VerifyIdentity(ctx); err != nil {
			return errors.Join(storage.IncompleteCopy, err, errors.Join(failures...))
		}
	}
	for _, cp := range r.Copies {
		dst := r.SourceForCopy(cp)
		if err := system.Private(dst.Key, false); err != nil {
			failures = append(failures, fmt.Errorf("%w: %s key unavailable", storage.IncompleteCopy, cp.Label))
			continue
		}
		if err := dst.Run(ctx, dst.Work, nil, "copy", "--host", r.ID, "--tag", "ready"); err != nil {
			failures = append(failures, fmt.Errorf("%w: %s: %w", storage.IncompleteCopy, cp.Label, err))
			continue
		}
		if err := ProtectCurrent(ctx, dst, capture); err != nil {
			failures = append(failures, errors.Join(storage.IncompleteCopy, err))
			continue
		}
		copied(cp.KeyID)
	}
	return errors.Join(failures...)
}

type FileTotals struct {
	Create, Replace, Folders, Same, Skipped int
}

type SSLSelection struct {
	Revision, Fingerprint string
	Confirm               bool
}

const Lifetime = 30 * time.Minute

func Portable(s State) account.SavedPolicy {
	p := account.SavedPolicy{Off: s.Off, MailRules: s.MailRules, MySQLReplace: s.MySQLReplace, PostgresReplace: s.PostgresReplace, LockDays: s.LockDays, Monitor: s.Monitor, Format: s.Format, ForwardRecovery: s.ForwardRecovery, DomainForwardRecovery: s.DomainForwardRecovery, Tags: slices.Clone(s.Tags), QueuePolicy: s.QueuePolicy, HadPoints: len(s.Points) > 0, Calendar: s.Calendar, Schedule: s.Schedule, Retention: s.Retention, Notes: maps.Clone(s.Notes),
		OnDemand: s.OnDemand, OriginalRestore: s.OriginalRestore, DatabaseRecovery: s.DatabaseRecovery, PostgresRecovery: s.PostgresRecovery, MailRecovery: s.MailRecovery, AlertEmail: s.AlertEmail,
		DNSRecovery: s.DNSRecovery, CronRecovery: s.CronRecovery, SSLRecovery: s.SSLRecovery, FTPRecovery: s.FTPRecovery, MySQLUsers: s.MySQLUsers, PostgresUsers: s.PostgresUsers, MailboxRecovery: s.MailboxRecovery, MailboxRestrictions: s.MailboxRestrictions, Plans: slices.Clone(s.Plans)}
	for _, point := range s.Points {
		if _, ok := p.Notes[point.ID]; ok && point.Original != "" {
			if p.Origins == nil {
				p.Origins = map[string]string{}
			}
			p.Origins[point.ID] = point.Original
		}
	}
	for i := range p.Plans {
		p.Plans[i].MonitorSince = time.Time{}
		p.Plans[i].Times = slices.Clone(p.Plans[i].Times)
		for n := range p.Plans[i].Times {
			p.Plans[i].Times[n].Last = ""
		}
	}
	return p
}
