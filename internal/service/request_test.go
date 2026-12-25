package service

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/groups"
	"thebackup/internal/hooks"
	"thebackup/internal/job"
	"thebackup/internal/mfa"
	"thebackup/internal/monitor"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
)

// Request has the fields that the tests send. Each action reads its own ones
// from the JSON, as in the service.
type Request struct {
	Action, Account string `json:"-"`
	lease           *mfa.Session

	Acceptance                                                            *access.ConditionAcceptance `json:",omitempty"`
	Activity                                                              *job.ActivityPolicy         `json:",omitempty"`
	Agree, Enqueue, Merge, OnDemand, Overwrite, Paged, PrepareSwap        bool                        `json:",omitempty"`
	CronRecovery, DNSRecovery, DatabaseRecovery, FTPRecovery              bool                        `json:",omitempty"`
	Approval, Before, Confirmation, Destination, Folder, HistoryID, ID    string                      `json:",omitempty"`
	LockSet, MessageKey, Path, PlanID, Reviewed, Schedule, Search, Target string                      `json:",omitempty"`
	Annotation                                                            plan.Annotation             `json:",omitzero"`
	Choices                                                               []historyChoice             `json:",omitempty"`
	Condition                                                             *access.RestoreCondition    `json:",omitempty"`
	Cron                                                                  *job.CronSelection          `json:",omitempty"`
	Cursor                                                                uint32                      `json:",omitempty"`
	DBUser                                                                *job.DBUserSelection        `json:",omitempty"`
	Delivery                                                              *monitor.Delivery           `json:",omitempty"`
	DNS                                                                   *job.DNSSelection           `json:",omitempty"`
	Engine                                                                plan.DatabaseEngine         `json:",omitempty"`
	Format                                                                plan.ArchiveFormat          `json:",omitempty"`
	Forward                                                               *job.ForwardSelection       `json:",omitempty"`
	FTP                                                                   *job.FTPSelection           `json:",omitempty"`
	Group                                                                 *groups.GroupJob            `json:",omitempty"`
	Hook                                                                  *hooks.Definition           `json:",omitempty"`
	Mailbox                                                               *job.MailboxSelection       `json:",omitempty"`
	Monitor                                                               plan.BackupMonitor          `json:",omitzero"`
	Plan                                                                  *plan.BackupPlan            `json:",omitempty"`
	Retention                                                             plan.Retention              `json:",omitzero"`
	Routing                                                               *job.RouteSelection         `json:",omitempty"`
	SavedFilter                                                           *groups.SavedFilter         `json:",omitempty"`
	SSL                                                                   *job.SSLSelection           `json:",omitempty"`
	Tags, Targets                                                         []string                    `json:",omitempty"`

	SSLRecovery, MailRecovery, MailboxRecovery, MailboxRestrictions, ForwardRecovery, DomainForwardRecovery, PostgresRecovery, OriginalRestore bool                    `json:",omitempty"`
	MySQLUsers, PostgresUsers, MySQLReplace, PostgresReplace, Encrypted, Rebind, Reseller, AcknowledgeMissingPins, AcknowledgePolicy           bool                    `json:",omitempty"`
	AlertEmail, Key, ResellerApproval                                                                                                          string                  `json:",omitempty"`
	LockDays, OrphanDays, PinDays                                                                                                              int                     `json:",omitempty"`
	Calendar                                                                                                                                   plan.Calendar           `json:",omitzero"`
	Deleted                                                                                                                                    *deletedRule            `json:",omitempty"`
	Limits                                                                                                                                     *plan.QueueLimits       `json:",omitempty"`
	Location                                                                                                                                   *storage.Location       `json:",omitempty"`
	MailRules                                                                                                                                  plan.RouteFlags         `json:",omitzero"`
	Notices                                                                                                                                    *access.ProviderNotices `json:",omitempty"`
	PreviousMark                                                                                                                               *plan.Annotation        `json:",omitempty"`
	Priority                                                                                                                                   plan.Priority           `json:",omitempty"`
	Profile                                                                                                                                    *storage.Policy         `json:",omitempty"`
	QueuePolicy                                                                                                                                plan.QueuePolicy        `json:",omitzero"`
	Rules                                                                                                                                      account.ResellerRules   `json:",omitempty"`
}

// callFor is the request as the middleware hands it to a handler.
func callFor(q Request, uid uint32) *call {
	body, err := json.Marshal(q)
	if err != nil {
		panic(err)
	}
	return &call{uid: uid, action: q.Action, account: q.Account, body: body, lease: q.lease, common: common{Enqueue: q.Enqueue, Acceptance: q.Acceptance}}
}

func input[In any](c *call) In {
	var in In
	if err := json.Unmarshal(c.body, &in); err != nil {
		panic(err)
	}
	return in
}

// request asks for one change of an account or one job. A restore starts
// after its review here, because the review needs cPanel.
func (t *Tenant) request(q Request, uid uint32, role string, now time.Time) error {
	c := callFor(q, uid)
	c.tenant, c.role, c.grant, c.at = t, role, t.grantStamp(uid), now
	s := &Service{wake: make(chan struct{}, 1), reads: make(chan struct{}, 1)}
	table := s.routes()
	if uid != 0 && table.stepsOf(q.Action)["onlyAdministrator"] {
		return refuse.Denied
	}
	switch q.Action {
	case "scheduled":
		return c.scheduled()
	case "restoreDNS":
		return c.queueZone(input[zoneRestore](c))
	case "restoreCron":
		return c.queueCron(input[cronRestore](c))
	case "restoreSSL":
		return c.queueSite(input[siteRestore](c))
	case "restoreFTP":
		return c.queueFTP(input[loginRestore](c))
	case "restoreMail":
		return c.queueMessages(input[messageRestore](c))
	case "restoreMailbox":
		return c.queueMailbox(input[mailboxRestore](c))
	case "restoreForwarders", "undoForwarders":
		return c.queueForwarders(input[forwardChange](c), q.Action == "undoForwarders")
	case "restoreMailRules", "undoMailRules":
		return c.queueMailRules(input[ruleReview](c), q.Action == "undoMailRules")
	case "restoreDBUser":
		return c.queueDBUser(input[dbUserRestore](c))
	}
	if table.actions[q.Action] == nil {
		return refuse.Invalid
	}
	_, err := table.actions[q.Action].run(context.Background(), c)
	return err
}

// stepsOf names the middleware of the route of an action.
func (t *table) stepsOf(action string) map[string]bool {
	steps := map[string]bool{}
	for _, route := range t.router.Routes() {
		if route.URI == "/accounts/{account}/"+action {
			for _, name := range route.Middleware {
				steps[name[strings.LastIndex(name, ".")+1:]] = true
			}
		}
	}
	return steps
}

// dispatch asks the whole service, without the two-step verification and the
// notices, and returns the error itself instead of its text.
func (s *Service) dispatch(ctx context.Context, q Request, uid uint32) (Result, error) {
	c, table := callFor(q, uid), s.routes()
	steps := table.stepsOf(q.Action)
	if uid != 0 && (steps["onlyAdministrator"] || len(steps) == 0) {
		return Result{}, refuse.Denied
	}
	if len(steps) == 0 {
		return Result{}, refuse.Invalid
	}
	if steps["reaches"] {
		if err := s.reach(c); err != nil {
			return Result{}, err
		}
		if steps["inUse"] && c.tenant.repo.Held != nil {
			return Result{}, account.OnHold
		}
	}
	return table.actions[q.Action].run(ctx, c)
}
