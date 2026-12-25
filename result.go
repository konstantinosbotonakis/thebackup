package main

import "time"

// Result is the answer to every action. Each action fills in its own part.
type Result struct {
	Deleted           *deletedView      `json:",omitempty"`
	Choices           *choiceView       `json:",omitempty"`
	Others            int               `json:",omitempty"` // cPanel accounts never switched on.
	Protection        *protection       `json:",omitempty"`
	Orphan            *orphanReview     `json:",omitempty"`
	OrphanRules       []orphanStatus    `json:",omitempty"`
	Activity          *activityView     `json:",omitempty"`
	RecentJobs        *recentPage       `json:",omitempty"`
	HistoryRows       []historyRow      `json:",omitempty"`
	GroupRuns         []groupRun        `json:",omitempty"`
	Histories         *historyView      `json:",omitempty"`
	HistoryPoints     []Point           `json:",omitempty"`
	Routing           *routeReview      `json:",omitempty"`
	ClonePeers        []cloneChoice     `json:",omitempty"`
	Swap              *swapReview       `json:",omitempty"`
	Filters           []libraryEntry    `json:",omitempty"`
	FilterImpact      *filterImpact     `json:",omitempty"`
	SecurityEnabled   bool              `json:",omitempty"`
	SessionExpires    *time.Time        `json:",omitempty"`
	DBUndo            []dbGrantChange   `json:",omitempty"`
	DBUsers           dbLogins          `json:",omitempty"`
	DBReview          *dbUserReview     `json:",omitempty"`
	HoldApproval      string            `json:",omitempty"`
	AccountPoints     *accountCatalog   `json:",omitempty"`
	Privacy           *noticeReview     `json:",omitempty"`
	PrivacyEnabled    bool              `json:",omitempty"`
	Reseller          *resellerAccess   `json:",omitempty"`
	Rights            map[string]bool   `json:",omitempty"`
	Monitoring        *monitorReport    `json:",omitempty"`
	Hooks             *hookView         `json:",omitempty"`
	Conditions        *conditionView    `json:",omitempty"`
	CopyPoints        []Point           `json:",omitempty"`
	Storage           *storageView      `json:",omitempty"`
	Found             []foundAccount    `json:",omitempty"`
	Protected         *lockReport       `json:",omitempty"`
	StorageCheck      *storageCheck     `json:",omitempty"`
	LocationCheck     *locationCheck    `json:",omitempty"`
	Capacity          *capacityReport   `json:",omitempty"`
	Forward           *forwardReview    `json:",omitempty"`
	ResellerApprovals map[string]string `json:",omitempty"`
	GroupProfiles     map[string]string `json:",omitempty"`
	Groups            []GroupJob        `json:",omitempty"`
	GroupPreview      *groupPreview     `json:",omitempty"`
	Databases         []databaseInfo    `json:",omitempty"`
	Mailbox           *mailboxReview    `json:",omitempty"`
	FTP               *ftpReview        `json:",omitempty"`
	SSLSites          []string          `json:",omitempty"`
	SSL               *sslReview        `json:",omitempty"`
	Cron              *cronReview       `json:",omitempty"`
	Zones             []string          `json:",omitempty"`
	DNS               *dnsReview        `json:",omitempty"`
	Queue             *queueView        `json:",omitempty"`
	Vault             *vaultStatus      `json:",omitempty"`
	Recovery          *recoverySummary  `json:",omitempty"`
	PlanTargets       []PlanTarget      `json:",omitempty"`
	Page              *messagePage      `json:",omitempty"`
	Mailboxes         []string          `json:",omitempty"`
	Mail              *mailReview       `json:",omitempty"`
	Review            *fileReview       `json:",omitempty"`
	Candidates        []Candidate
	Destinations      []Destination
	RunID             string `json:",omitempty"`
	Batch             []BatchResult
	Accounts          []Overview
	Account           string
	State             *State
	Entries           []Node
	Changes           []Change
}
