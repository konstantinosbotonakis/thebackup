package service

import (
	"time"

	"thebackup/internal/access"
	"thebackup/internal/clone"
	"thebackup/internal/cron"
	"thebackup/internal/database"
	"thebackup/internal/dns"
	"thebackup/internal/files"
	"thebackup/internal/ftp"
	"thebackup/internal/groups"
	"thebackup/internal/history"
	"thebackup/internal/hooks"
	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/monitor"
	"thebackup/internal/plan"
	"thebackup/internal/recovery"
	"thebackup/internal/ssl"
	"thebackup/internal/storage"
)

// Result is the answer to every action. Each action fills in its own part.
type Result struct {
	Deleted           *deletedView            `json:",omitempty"`
	Choices           *choiceView             `json:",omitempty"`
	Others            int                     `json:",omitempty"` // cPanel accounts never switched on.
	Protection        *storage.Protection     `json:",omitempty"`
	Orphan            *orphanReview           `json:",omitempty"`
	OrphanRules       []history.OrphanStatus  `json:",omitempty"`
	Activity          *activityView           `json:",omitempty"`
	RecentJobs        *recentPage             `json:",omitempty"`
	HistoryRows       []historyRow            `json:",omitempty"`
	GroupRuns         []groupRun              `json:",omitempty"`
	Histories         *history.View           `json:",omitempty"`
	HistoryPoints     []storage.Point         `json:",omitempty"`
	Routing           *mail.RouteReview       `json:",omitempty"`
	ClonePeers        []clone.Choice          `json:",omitempty"`
	Swap              *database.SwapReview    `json:",omitempty"`
	Filters           []groups.LibraryEntry   `json:",omitempty"`
	FilterImpact      *groups.FilterImpact    `json:",omitempty"`
	SecurityEnabled   bool                    `json:",omitempty"`
	SessionExpires    *time.Time              `json:",omitempty"`
	DBUndo            []database.GrantChange  `json:",omitempty"`
	DBUsers           database.Logins         `json:",omitempty"`
	DBReview          *database.UserReview    `json:",omitempty"`
	HoldApproval      string                  `json:",omitempty"`
	SettingsVersion   string                  `json:",omitempty"`
	AccountPoints     *accountCatalog         `json:",omitempty"`
	Privacy           *access.NoticeReview    `json:",omitempty"`
	PrivacyEnabled    bool                    `json:",omitempty"`
	Reseller          *access.ResellerAccess  `json:",omitempty"`
	Rights            map[string]bool         `json:",omitempty"`
	Monitoring        *monitor.Report         `json:",omitempty"`
	Hooks             *hooks.View             `json:",omitempty"`
	Conditions        *access.ConditionView   `json:",omitempty"`
	CopyPoints        []storage.Point         `json:",omitempty"`
	Storage           *storage.View           `json:",omitempty"`
	Found             []foundAccount          `json:",omitempty"`
	Protected         *storage.LockReport     `json:",omitempty"`
	StorageCheck      *storage.Check          `json:",omitempty"`
	LocationCheck     *storage.LocationCheck  `json:",omitempty"`
	Capacity          *storage.CapacityReport `json:",omitempty"`
	Forward           *mail.ForwardReview     `json:",omitempty"`
	ResellerApprovals map[string]string       `json:",omitempty"`
	GroupProfiles     map[string]string       `json:",omitempty"`
	Groups            []groups.GroupJob       `json:",omitempty"`
	GroupPreview      *groups.Preview         `json:",omitempty"`
	Databases         []plan.DatabaseInfo     `json:",omitempty"`
	Mailbox           *mail.MailboxReview     `json:",omitempty"`
	FTP               *ftp.Review             `json:",omitempty"`
	SSLSites          []string                `json:",omitempty"`
	SSL               *ssl.Review             `json:",omitempty"`
	Cron              *cron.Review            `json:",omitempty"`
	Zones             []string                `json:",omitempty"`
	DNS               *dns.Review             `json:",omitempty"`
	Queue             *queueView              `json:",omitempty"`
	Vault             *recovery.VaultStatus   `json:",omitempty"`
	Recovery          *recovery.Summary       `json:",omitempty"`
	PlanTargets       []PlanTarget            `json:",omitempty"`
	Page              *mail.MessagePage       `json:",omitempty"`
	Mailboxes         []string                `json:",omitempty"`
	Mail              *mail.Review            `json:",omitempty"`
	Review            *files.Review           `json:",omitempty"`
	Candidates        []Candidate
	Destinations      []Destination
	RunID             string `json:",omitempty"`
	Batch             []BatchResult
	Accounts          []Overview
	Account           string
	State             *job.State
	Entries           []storage.Node
	Changes           []storage.Change
}
