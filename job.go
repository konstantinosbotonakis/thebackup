package main

import (
	"sync/atomic"
	"time"
)

type Job struct {
	GroupRun                               string `json:",omitempty"`
	GroupBytes, GroupFiles                 int64  `json:",omitempty"`
	groupGate                              *atomic.Uint32
	RouteKind                              routeKind         `json:",omitempty"`
	Routing                                *routeSelection   `json:",omitempty"`
	Routes                                 int               `json:",omitempty"`
	CloneBinding                           string            `json:",omitempty"`
	Clone                                  *cloneStats       `json:",omitempty"`
	PrepareSwap, CanSwap                   bool              `json:",omitempty"`
	DBStamp                                string            `json:",omitempty"`
	LockSet                                string            `json:",omitempty"`
	DBUser                                 *dbUserSelection  `json:",omitempty"`
	DBEngine                               databaseEngine    `json:",omitempty"`
	DBCreated                              bool              `json:",omitempty"`
	DBGrants                               int               `json:",omitempty"`
	Grant                                  string            `json:",omitempty"`
	LimitMinutes                           int               `json:",omitempty"`
	Hooks                                  []hookReport      `json:",omitempty"`
	Conditions                             *conditionReceipt `json:",omitempty"`
	Format                                 archiveFormat     `json:",omitempty"`
	Forward                                *forwardSelection `json:",omitempty"`
	ForwardKinds                           forwardGrants     `json:",omitzero"`
	Forwarded                              int               `json:",omitempty"`
	GroupVersion                           string            `json:",omitempty"`
	Mailbox                                *mailboxSelection `json:",omitempty"`
	RestrictionsApplied                    bool              `json:",omitempty"`
	MailboxCreated                         bool              `json:",omitempty"`
	FTP                                    *ftpSelection     `json:",omitempty"`
	FTPUndoHash                            string            `json:",omitempty"`
	FTPCreated, FTPReset                   bool              `json:",omitempty"`
	SSL                                    *sslSelection     `json:",omitempty"`
	SSLUndoHash                            string            `json:",omitempty"`
	Cron                                   *cronSelection    `json:",omitempty"`
	DNS                                    *dnsSelection     `json:",omitempty"`
	DNSUndoHash                            string            `json:",omitempty"`
	DNSChanges                             int               `json:",omitempty"`
	Priority                               Priority          `json:",omitempty"`
	Attempt, RetryLimit, DelaySeconds      int               `json:",omitempty"`
	Paused                                 bool              `json:",omitempty"`
	Unconfirmed                            bool              `json:",omitempty"`
	Return                                 bool              `json:",omitempty"` // Activate after creation.
	Started, RetryAt                       time.Time
	Stage, Problem                         string      `json:",omitempty"`
	PlanID, PlanName                       string      `json:",omitempty"`
	MessageKey                             string      `json:",omitempty"`
	Merge                                  bool        `json:",omitempty"`
	Target, Folder                         string      `json:",omitempty"`
	Messages                               int         `json:",omitempty"`
	Reused, CanRestoreMail                 bool        `json:",omitempty"`
	Parent                                 string      `json:",omitempty"`
	Overwrite, CanReview, CanUndo          bool        `json:",omitempty"`
	Totals                                 *fileTotals `json:",omitempty"`
	Tables                                 int         `json:",omitempty"`
	CleanupUser                            string      `json:",omitempty"`
	CanCancel, CanFetch                    bool        `json:",omitempty"`
	ID, Action, Point, Path, State, Result string
	UID                                    uint32
	Created, Finished                      time.Time
}

type cloneStamp struct {
	Version string
	Time    time.Time
}

type State struct {
	Off                                    bool                  `json:",omitempty"` // No new backups.
	Copied                                 map[string]time.Time  `json:",omitempty"`
	RoutingEpoch                           map[routeKind]string  `json:",omitempty"`
	MailRules                              routeFlags            `json:",omitzero"`
	LastClone                              map[string]cloneStamp `json:",omitempty"`
	MySQLReplace, PostgresReplace          bool                  `json:",omitempty"`
	LockDays                               int                   `json:",omitempty"`
	MySQLUsers, PostgresUsers              bool
	Monitor                                backupMonitor `json:",omitzero"`
	MonitorSince                           time.Time     `json:",omitzero"`
	Format                                 archiveFormat `json:",omitempty"`
	ForwardRecovery, DomainForwardRecovery bool
	GroupSlots                             map[string]string `json:",omitempty"`
	Tags                                   []string          `json:",omitempty"`
	FTPRecovery, MailboxRecovery           bool
	MailboxRestrictions                    bool
	SSLRecovery                            bool
	CronRecovery                           bool
	DNSRecovery                            bool
	QueuePolicy                            QueuePolicy
	RecoveredFrom                          string       `json:",omitempty"`
	ExpiryHold                             bool         `json:",omitempty"`
	NextSchedule                           string       `json:",omitempty"`
	Plans                                  []BackupPlan `json:",omitempty"`
	MailRecovery                           bool
	OriginalRestore                        bool
	DatabaseRecovery                       bool
	PostgresRecovery                       bool
	AlertEmail                             string
	LastAlert                              time.Time
	Calendar                               Calendar
	Retention                              Retention
	Notes                                  map[string]Annotation
	Points                                 []Point
	Jobs                                   []Job
	Schedule, LastScheduled                string
	OnDemand                               bool
	LastRequest, Checked, Indexed          time.Time
}
