package service

import (
	"context"
	"encoding/json"

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/groups"
	"thebackup/internal/hooks"
	"thebackup/internal/job"
	"thebackup/internal/mfa"
	"thebackup/internal/monitor"
	"thebackup/internal/plan"
	"thebackup/internal/storage"
)

// Request is what a page or a program sends. Only the fields of its action matter.
type Request struct {
	OrphanDays                                 int                 `json:",omitempty"`
	Deleted                                    *deletedRule        `json:",omitempty"`
	PreviousMark                               *plan.Annotation    `json:",omitempty"`
	PinDays                                    int                 `json:",omitempty"`
	Activity                                   *job.ActivityPolicy `json:",omitempty"`
	Choices                                    []historyChoice     `json:",omitempty"`
	lease                                      *mfa.Session
	HistoryID                                  string              `json:",omitempty"`
	MailRules                                  plan.RouteFlags     `json:",omitzero"`
	Routing                                    *job.RouteSelection `json:",omitempty"`
	MySQLReplace, PostgresReplace, PrepareSwap bool
	LockDays                                   int    `json:",omitempty"`
	LockSet                                    string `json:",omitempty"`
	Encrypted                                  bool   `json:",omitempty"`
	Key                                        string `json:",omitempty"`
	comingBack                                 bool
	SavedFilter                                *groups.SavedFilter `json:",omitempty"`
	DBUser                                     *job.DBUserSelection
	MySQLUsers, PostgresUsers                  bool
	Confirmation, Reviewed                     string
	Notices                                    *access.ProviderNotices
	Agree, AcknowledgePolicy                   bool
	Rules                                      account.ResellerRules
	grant                                      string
	Delivery                                   *monitor.Delivery
	Monitor                                    plan.BackupMonitor
	Hook                                       *hooks.Definition
	Condition                                  *access.RestoreCondition
	Acceptance                                 *access.ConditionAcceptance
	Profile                                    *storage.Policy
	Location                                   *storage.Location `json:",omitempty"`
	Format                                     plan.ArchiveFormat
	Forward                                    *job.ForwardSelection
	ForwardRecovery, DomainForwardRecovery     bool
	Group                                      *groups.GroupJob
	Tags                                       []string
	Engine                                     plan.DatabaseEngine
	Mailbox                                    *job.MailboxSelection
	FTP                                        *job.FTPSelection
	FTPRecovery, MailboxRecovery               bool
	MailboxRestrictions                        bool
	SSL                                        *job.SSLSelection
	SSLRecovery                                bool
	Cron                                       *job.CronSelection
	CronRecovery                               bool
	DNS                                        *job.DNSSelection
	DNSRecovery                                bool
	Enqueue                                    bool
	Priority                                   plan.Priority
	QueuePolicy                                plan.QueuePolicy
	Limits                                     plan.QueueLimits
	AcknowledgeMissingPins                     bool
	Approval                                   string
	Rebind                                     bool
	Plan                                       *plan.BackupPlan
	PlanID                                     string
	Paged                                      bool
	Search, MessageKey                         string
	Cursor                                     uint32
	Merge                                      bool
	MailRecovery                               bool
	Target, Folder                             string
	OriginalRestore, Overwrite                 bool
	DatabaseRecovery                           bool
	PostgresRecovery                           bool
	Destination                                string
	Reseller                                   bool
	ResellerApproval                           string
	AlertEmail                                 string
	Targets                                    []string
	Calendar                                   plan.Calendar
	Retention                                  plan.Retention
	Annotation                                 plan.Annotation
	ID, Path, Schedule, Before                 string
	Action, Account                            string `json:"-"`
	OnDemand                                   bool
}

// legacy runs an action that has no handler of its own yet.
func (s *Service) legacy(ctx context.Context, c *call, _ Request) (Result, error) {
	var q Request
	if err := json.Unmarshal(c.body, &q); err != nil {
		return Result{}, err
	}
	q.Action, q.Account, q.lease = c.action, c.account, c.lease
	return s.dispatchLegacy(ctx, q, c.uid)
}
