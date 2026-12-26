package service

import (
	"context"
	"maps"
	"net/http"
	"time"

	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/recovery"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func (s *Service) status(_ context.Context, c *call, _ noInput) (Result, error) {
	t := c.tenant
	if t.repo.Held != nil {
		return Result{Recovery: t.recoverySummary()}, nil
	}
	var res Result
	if c.uid == 0 && t.repo.MissingAccount() {
		res.HoldApproval = system.ReviewDigest(t.storageRepo().Account)
	}
	return s.accountStatus(t, c.uid, c.role, res), nil
}

// recoverySummary is all that an account on hold shows.
func (t *Tenant) recoverySummary() *recovery.Summary {
	info, _ := recovery.ReviewRecovery(t.repo.Account)
	info.Missing = t.repo.MissingAccount()
	for _, cp := range t.repo.Copies {
		info.Copies = append(info.Copies, cp.Label)
	}
	if jobs := t.view().Jobs; len(jobs) > 0 {
		j := jobs[0]
		j.Result = ""
		info.LastCreation = &j
	}
	return &info
}

// accountPolicy is what the administrator allows and how backups are kept.
type accountPolicy struct {
	Schedule                               string
	Calendar                               plan.Calendar
	Retention                              plan.Retention
	Format                                 plan.ArchiveFormat
	LockDays                               int
	Monitor                                plan.BackupMonitor
	AlertEmail                             string
	OnDemand, OriginalRestore              bool
	DatabaseRecovery, PostgresRecovery     bool
	MySQLReplace, PostgresReplace          bool
	MySQLUsers, PostgresUsers              bool
	MailRecovery                           bool
	MailboxRecovery, MailboxRestrictions   bool
	ForwardRecovery, DomainForwardRecovery bool
	MailRules                              plan.RouteFlags
	DNSRecovery, CronRecovery              bool
	SSLRecovery, FTPRecovery               bool
	Version                                string // Of the settings that the change starts from. Empty means any.
}

var settingsChanged = refuse.New(http.StatusConflict, "Somebody else changed these settings. Refresh the page and make your change again.")

func policyOf(s job.State) accountPolicy {
	p := accountPolicy{
		Schedule: s.Schedule, Calendar: s.Calendar, Retention: s.Retention, Format: s.Format, LockDays: s.LockDays,
		Monitor: s.Monitor, AlertEmail: s.AlertEmail,
		OnDemand: s.OnDemand, OriginalRestore: s.OriginalRestore,
		DatabaseRecovery: s.DatabaseRecovery, PostgresRecovery: s.PostgresRecovery,
		MySQLReplace: s.MySQLReplace, PostgresReplace: s.PostgresReplace,
		MySQLUsers: s.MySQLUsers, PostgresUsers: s.PostgresUsers,
		MailRecovery: s.MailRecovery, MailRules: s.MailRules,
		MailboxRecovery: s.MailboxRecovery, MailboxRestrictions: s.MailboxRestrictions,
		ForwardRecovery: s.ForwardRecovery, DomainForwardRecovery: s.DomainForwardRecovery,
		DNSRecovery: s.DNSRecovery, CronRecovery: s.CronRecovery, SSLRecovery: s.SSLRecovery, FTPRecovery: s.FTPRecovery,
	}
	p.Version = system.ReviewDigest(p)
	return p
}

// forFolder says whether the policy only has what a folder without an account can do.
func (p accountPolicy) forFolder() bool {
	return p.MailRules == (plan.RouteFlags{}) && !(p.OnDemand || p.DatabaseRecovery || p.PostgresRecovery || p.MySQLUsers || p.PostgresUsers || p.OriginalRestore || p.MailRecovery || p.DNSRecovery || p.CronRecovery || p.SSLRecovery || p.FTPRecovery || p.MailboxRecovery || p.ForwardRecovery || p.DomainForwardRecovery)
}

func (p accountPolicy) validate(folder bool, locked int) error {
	if p.Schedule != "" {
		if clock, err := time.Parse("15:04", p.Schedule); err != nil || clock.Format("15:04") != p.Schedule {
			return refuse.Invalid
		}
	}
	if p.MySQLReplace && !p.DatabaseRecovery || p.PostgresReplace && !p.PostgresRecovery || p.MailboxRestrictions && !p.MailboxRecovery || folder && !p.forFolder() {
		return refuse.Invalid
	}
	if !p.Retention.ValidLock(p.LockDays) || p.LockDays < locked {
		return plan.LockWindow
	}
	if !p.Format.Valid() || !p.Retention.Valid() || !p.Calendar.Valid() || !plan.ValidRecipient(p.AlertEmail) {
		return refuse.Invalid
	}
	return nil
}

func (c *call) savePolicy(p accountPolicy) error {
	return c.change(func(s *job.State, now time.Time) error {
		if err := p.validate(c.tenant.repo.Directory != "", s.LockDays); err != nil {
			return err
		}
		if active(*s) {
			return refuse.Busy
		}
		if p.Version != "" && p.Version != policyOf(*s).Version {
			return settingsChanged
		}
		if !p.Monitor.Valid() {
			return plan.InvalidMonitor
		}
		s.MonitorSince = plan.MonitorStart(s.Monitor, p.Monitor, s.MonitorSince, now)
		s.Monitor, s.AlertEmail = p.Monitor, p.AlertEmail
		s.Schedule, s.Calendar, s.Retention, s.Format, s.LockDays = p.Schedule, p.Calendar, p.Retention, p.Format, p.LockDays
		s.OnDemand, s.OriginalRestore = p.OnDemand, p.OriginalRestore
		s.DatabaseRecovery, s.PostgresRecovery = p.DatabaseRecovery, p.PostgresRecovery
		s.MySQLReplace, s.PostgresReplace = p.MySQLReplace, p.PostgresReplace
		s.MySQLUsers, s.PostgresUsers = p.MySQLUsers, p.PostgresUsers
		s.MailRecovery, s.MailRules = p.MailRecovery, p.MailRules
		s.MailboxRecovery, s.MailboxRestrictions = p.MailboxRecovery, p.MailboxRestrictions
		s.ForwardRecovery, s.DomainForwardRecovery = p.ForwardRecovery, p.DomainForwardRecovery
		s.DNSRecovery, s.CronRecovery, s.SSLRecovery, s.FTPRecovery = p.DNSRecovery, p.CronRecovery, p.SSLRecovery, p.FTPRecovery
		return nil
	})
}

func (s *Service) savePolicy(_ context.Context, c *call, in accountPolicy) (Result, error) {
	return s.done(c, c.savePolicy(in))
}

type queueChange struct{ QueuePolicy plan.QueuePolicy }

func (s *Service) saveQueuePolicy(_ context.Context, c *call, in queueChange) (Result, error) {
	return s.done(c, c.change(func(state *job.State, _ time.Time) error {
		if !in.QueuePolicy.Valid() {
			return refuse.Invalid
		}
		state.QueuePolicy = in.QueuePolicy
		return nil
	}))
}

type planChange struct {
	PlanID string
	Plan   *plan.BackupPlan
}

func (c *call) savePlan(in planChange) error {
	return c.change(func(s *job.State, _ time.Time) error {
		if active(*s) {
			return refuse.Busy
		}
		if in.Plan == nil || in.Plan.ID != in.PlanID {
			return refuse.Invalid
		}
		var err error
		s.Plans, err = plan.ChangePlan(s.Plans, *in.Plan, c.tenant.repo.Directory != "")
		return err
	})
}

func (s *Service) savePlan(ctx context.Context, c *call, in planChange) (Result, error) {
	if in.Plan != nil && in.Plan.Scope.FilteredDB() && !in.Plan.Disabled {
		if _, err := c.tenant.repo.ResolveDatabases(ctx, in.Plan.Scope, true); err != nil {
			return Result{}, err
		}
	}
	return s.done(c, c.savePlan(in))
}

type planName struct{ PlanID string }

func (s *Service) removePlan(_ context.Context, c *call, in planName) (Result, error) {
	return s.done(c, c.change(func(state *job.State, _ time.Time) error {
		if active(*state) {
			return refuse.Busy
		}
		var err error
		state.Plans, err = plan.RemovePlan(state.Plans, in.PlanID)
		return err
	}))
}

type tagChange struct{ Tags []string }

func (s *Service) saveTags(_ context.Context, c *call, in tagChange) (Result, error) {
	return s.done(c, c.change(func(state *job.State, _ time.Time) error {
		if c.tenant.repo.Directory != "" {
			return refuse.Denied
		}
		if len(in.Tags) > 64 || !plan.ValidLabels(in.Tags) {
			return refuse.Invalid
		}
		state.Tags = plan.Normalized(in.Tags)
		return nil
	}))
}

type noteChange struct {
	ID           string
	Annotation   plan.Annotation
	PreviousMark *plan.Annotation
	PinDays      int
}

func (s *Service) annotate(_ context.Context, c *call, in noteChange) (Result, error) {
	return s.done(c, c.change(func(state *job.State, now time.Time) error {
		if active(*state) {
			return refuse.Busy
		}
		if !storage.HasPoint(state.Points, in.ID) {
			return refuse.Invalid
		}
		next, err := job.Update(state.Notes[in.ID], in.Annotation, in.PreviousMark, in.PinDays, now)
		if err != nil {
			return err
		}
		if state.Notes = maps.Clone(state.Notes); state.Notes == nil {
			state.Notes = map[string]plan.Annotation{}
		}
		if next == (plan.Annotation{}) {
			delete(state.Notes, in.ID)
		} else {
			state.Notes[in.ID] = next
		}
		return nil
	}))
}

var protectionsMissing = refuse.New(http.StatusConflict, "Some protected recovery points are not in the list any more. Confirm that you have reviewed them, then try again.")

type expiryRelease struct {
	ID                     string
	AcknowledgeMissingPins bool
}

func (s *Service) resumeExpiry(_ context.Context, c *call, in expiryRelease) (Result, error) {
	return s.done(c, c.change(func(state *job.State, now time.Time) error {
		if !state.ExpiryHold || in.ID != c.tenant.repo.Name {
			return refuse.Invalid
		}
		if active(*state) {
			return refuse.Busy
		}
		if !in.AcknowledgeMissingPins {
			for id, note := range state.Notes {
				if note.At(now).Pinned && !storage.HasPoint(state.Points, id) {
					return protectionsMissing
				}
			}
		}
		state.ExpiryHold = false
		return nil
	}))
}

type engineInput struct{ Engine plan.DatabaseEngine }

func (s *Service) databaseInventory(ctx context.Context, c *call, in engineInput) (Result, error) {
	if c.tenant.repo.Directory != "" {
		return Result{}, refuse.Denied
	}
	select {
	case s.reads <- struct{}{}:
		defer func() { <-s.reads }()
	default:
		return Result{}, refuse.Busy
	}
	rows, err := c.tenant.repo.Databases(ctx, in.Engine)
	return Result{Databases: rows}, err
}

type holdRequest struct{ Confirmation, Approval string }

func (s *Service) holdAccount(_ context.Context, c *call, in holdRequest) (Result, error) {
	return Result{}, s.holdMissing(c.tenant, in)
}

type copyLabel struct{ Target string }

func (s *Service) accountPoints(ctx context.Context, c *call, in copyLabel) (Result, error) {
	if c.tenant.repo.Held == nil {
		return Result{}, refuse.Invalid
	}
	c.unnamed = true
	catalog, err := s.recoveryPoints(ctx, c.tenant, in.Target)
	return Result{AccountPoints: catalog}, err
}

type accountCreation struct {
	Target, ID, Confirmation, Approval, Reviewed string
	Overwrite                                    bool
}

func (s *Service) restoreMissing(ctx context.Context, c *call, in accountCreation) (Result, error) {
	if c.tenant.repo.Held == nil {
		return Result{}, refuse.Invalid
	}
	c.unnamed = true
	return Result{}, s.createMissing(ctx, c, in, false)
}

type activation struct {
	ID, Approval, Reviewed string
	Rebind                 bool
}

func (s *Service) activateRecovery(ctx context.Context, c *call, in activation) (Result, error) {
	if c.tenant.repo.Held == nil {
		return Result{}, refuse.Invalid
	}
	if in.ID != c.tenant.repo.Name {
		return Result{}, refuse.Denied
	}
	return Result{}, s.resumeHeld(ctx, c.tenant, in)
}
