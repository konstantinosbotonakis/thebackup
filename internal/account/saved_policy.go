package account

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"time"

	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

// Allowlist the portable settings. A recovery must never requeue an
// interrupted operation or inherit a download, preview or temporary login.
type SavedPolicy struct {
	Off                                                       bool            `json:",omitempty"`
	MailRules                                                 plan.RouteFlags `json:",omitzero"`
	MySQLReplace, PostgresReplace                             bool            `json:",omitempty"`
	LockDays                                                  int             `json:",omitempty"`
	MySQLUsers, PostgresUsers                                 bool
	Monitor                                                   plan.BackupMonitor `json:",omitzero"`
	Format                                                    plan.ArchiveFormat `json:",omitempty"`
	ForwardRecovery, DomainForwardRecovery                    bool
	Tags                                                      []string `json:",omitempty"`
	QueuePolicy                                               plan.QueuePolicy
	HadPoints                                                 bool
	Origins                                                   map[string]string `json:",omitempty"`
	Plans                                                     []plan.BackupPlan
	Calendar                                                  plan.Calendar
	Schedule                                                  string
	Retention                                                 plan.Retention
	Notes                                                     map[string]plan.Annotation
	OnDemand, OriginalRestore, DatabaseRecovery, MailRecovery bool
	PostgresRecovery                                          bool
	DNSRecovery, CronRecovery, SSLRecovery, FTPRecovery       bool
	MailboxRecovery, MailboxRestrictions                      bool
	AlertEmail                                                string
}

type RecoveryHold struct {
	LocalState string `json:",omitempty"`
	Rebuilt    bool   `json:",omitempty"`
	Snapshot   string
	Policy     SavedPolicy
}

func (p SavedPolicy) Validate(a Account) error {
	if p.MySQLReplace && !p.DatabaseRecovery || p.PostgresReplace && !p.PostgresRecovery {
		return refuse.Invalid
	}
	if p.MailboxRestrictions && !p.MailboxRecovery {
		return refuse.Invalid
	}
	if !p.Retention.ValidLock(p.LockDays) || !p.Monitor.Valid() || !p.Format.Valid() || len(p.Tags) > 64 || !plan.ValidLabels(p.Tags) || a.Directory != "" && len(p.Tags) > 0 || !p.QueuePolicy.Valid() || !p.Calendar.Valid() || !p.Retention.Valid() || !plan.ValidRecipient(p.AlertEmail) {
		return refuse.Invalid
	}
	if p.Schedule != "" {
		clock, err := time.Parse("15:04", p.Schedule)
		if err != nil || clock.Format("15:04") != p.Schedule {
			return refuse.Invalid
		}
	}
	if a.Directory != "" && (p.MailRules != (plan.RouteFlags{}) || p.OnDemand || p.MySQLUsers || p.PostgresUsers || p.DatabaseRecovery || p.PostgresRecovery || p.MailRecovery || p.OriginalRestore || p.DNSRecovery || p.CronRecovery || p.SSLRecovery || p.MailboxRecovery || p.FTPRecovery || p.ForwardRecovery || p.DomainForwardRecovery) {
		return refuse.Invalid
	}
	for id, origin := range p.Origins {
		if _, ok := p.Notes[id]; !ok || !system.Digest.MatchString(origin) {
			return refuse.Invalid
		}
	}
	for id, note := range p.Notes {
		if !system.Digest.MatchString(id) || !note.Valid() {
			return refuse.Invalid
		}
	}
	ids := map[string]bool{}
	for _, item := range p.Plans {
		if !system.Digest.MatchString(item.ID) || ids[item.ID] {
			return refuse.Invalid
		}
		ids[item.ID] = true
		for _, tr := range item.Times {
			if tr.Last != "" {
				return refuse.Invalid
			}
		}
		// Exercise the same component, filter, schedule and uniqueness
		// validation as the WHM editor without applying any changes.
		if _, err := plan.ChangePlan(p.Plans, item, a.Directory != ""); err != nil {
			return refuse.Invalid
		}
	}
	return nil
}

func FileDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
