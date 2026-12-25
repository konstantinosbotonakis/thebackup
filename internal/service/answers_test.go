package service

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/database"
	"thebackup/internal/job"
	"thebackup/internal/mfa"
	"thebackup/internal/plan"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// Who may do what, as the service answers it: the status, then the text of a
// refusal or the filled parts of a reply. The file changes only when a right,
// a status or a text is meant to change. Read every changed line.
//
//go:embed testdata/answers.txt
var savedAnswers string

// The administrator's actions. Those of accounts are in forAccounts.
var forAdministrator = strings.Fields(`
	accountChoices switchOn switchOff newAccountsOn newAccountsOff discover enrol queue queueLimits recentJobs
	activityRetention previewActivityRetention saveActivityRetention monitoring saveMonitorDelivery hooks saveHook disableHook removeHook
	restoreConditions saveCondition removeCondition vaultStatus vaultSchedule vaultBackup
	resellerDefaults resellerPermissions saveResellerDefaults saveReseller revokeReseller
	batchBackup batchCheck copyPlan planTargets groupRuns groupProfiles groupJobs saveGroup removeGroup previewGroup runGroup
	accountFilters saveAccountFilter removeAccountFilter previewAccountFilter clonePeers
	storage storageCapacity saveStorage removeStorage attachStorage encryptStorage checkStorage
	probeLocation saveLocation removeLocation copyPoints lockedSets findAccounts readFound bringBack
	deletedAccounts saveDeletedRule keepDeleted releaseDeleted removeDeleted orphanRules previewOrphan saveOrphan pauseOrphan
	histories separateHistory selectHistory historyPoints historyBrowse historyCandidates historyDates holdHistories activateHistories
	policy queuePolicy savePlan removePlan accountTags annotate resumeExpiry databaseInventory
	scheduled check index compact sync priority pauseJob resumeJob retryNow holdMissing accountPoints restoreMissing activateRecovery`)

// Actions that are answered before the rights of an account matter.
var forEverybody = strings.Fields(`
	fetch historyDownload privacy acceptPrivacy savePrivacy
	mfaStatus mfaLock mfaUnlock mfaBegin mfaCancel mfaConfirm mfaManage mfaInvite mfaRelease mfaSignOut mfaPolicy mfaCodes mfaRemove`)

// Fields that make sense for an action. $point, $older and $job are filled in,
// $job with a finished job of each caller in turn.
var usefulFields = map[string]string{
	"switchOn": `"Destination":"local","Schedule":"02:30","Retention":{"Last":3}`, "newAccountsOn": `"Destination":"local","Approval":"x"`,
	"enrol": `"Destination":"local"`, "queueLimits": `"Limits":{"Workers":3,"BackupWorkers":1}`, "recentJobs": `"Search":"alice","Target":"completed"`,
	"previewActivityRetention": `"Activity":{"LogDays":30,"AlertDays":30,"QueueHours":24}`, "saveActivityRetention": `"Activity":{"LogDays":30},"Approval":"x"`,
	"saveMonitorDelivery": `"Delivery":{"Email":"a@example.test","Frequency":"daily","HourUTC":4}`,
	"saveHook":            `"Hook":{"Name":"note","Event":"backup","When":"after","Script":"note.sh","Timeout":5}`,
	"disableHook":         `"Hook":{"ID":"$point"}`, "removeHook": `"Hook":{"ID":"$point"}`,
	"saveCondition": `"Condition":{"Text":"Ask first"}`, "removeCondition": `"Condition":{"ID":"$point"}`,
	"vaultSchedule": `"Schedule":"03:00"`, "saveResellerDefaults": `"Rules":{"dns":"allow"}`,
	"saveReseller": `"Target":"partner","Rules":{"dns":"allow"},"Approval":"x"`, "revokeReseller": `"Approval":"x"`,
	"batchBackup": `"Targets":["alice","bob"]`, "batchCheck": `"Targets":["bob","alice"]`, "copyPlan": `"PlanID":"$plan","Targets":["bob"]`, "planTargets": `"PlanID":"$plan"`,
	"saveGroup":    `"Group":{"Plan":{"Name":"Nightly","Scope":{"Parts":["home"]},"Times":[{"At":"01:00"}]},"Filter":{"Status":"active"}}`,
	"removeGroup":  `"Group":{"Plan":{"ID":"$point"},"Version":"x"}`,
	"previewGroup": `"Group":{"Filter":{"Status":"active"}}`, "runGroup": `"Group":{"Plan":{"ID":"$point"}},"Approval":"x"`,
	"saveAccountFilter": `"SavedFilter":{"Name":"Active","Filter":{"Status":"active"}}`, "removeAccountFilter": `"SavedFilter":{"ID":"$point"}`,
	"previewAccountFilter": `"SavedFilter":{"Name":"Active","Filter":{"Status":"active"}}`,
	"storageCapacity":      `"Destination":"offsite","Approval":"x"`, "saveStorage": `"Profile":{"Name":"cold","Root":"local","Mode":"active"},"Approval":"x"`,
	"removeStorage": `"Profile":{"Name":"cold"},"Approval":"x"`, "attachStorage": `"Destination":"local","Target":"second","Approval":"x"`,
	"encryptStorage": `"Encrypted":true`, "checkStorage": `"Target":"none"`, "probeLocation": `"Location":{"Name":"disk","Type":"local","Path":"/tmp/store"}`,
	"saveLocation": `"Location":{"Name":"disk","Type":"local","Path":"/tmp/store"}`, "removeLocation": `"Destination":"offsite","Approval":"x"`,
	"copyPoints": `"Target":"mirror"`, "lockedSets": `"Approval":"x"`, "findAccounts": `"Destination":"local"`,
	"readFound": `"Destination":"local","Path":"dora"`, "bringBack": `"Destination":"local","Path":"alice","ID":"$point"`,
	"saveDeletedRule": `"Deleted":{"Mode":"ask","Email":"a@example.test"},"Reviewed":"x"`, "keepDeleted": `"Approval":"$account"`, "releaseDeleted": `"Approval":"$account"`,
	"removeDeleted": `"Approval":"$account","Confirmation":"alice"`, "previewOrphan": `"HistoryID":"$point","OrphanDays":5`,
	"saveOrphan": `"HistoryID":"$point","OrphanDays":5,"Approval":"x"`, "pauseOrphan": `"HistoryID":"$point"`,
	"separateHistory": `"ID":"$point","Confirmation":"alice","Approval":"$point","Destination":"local"`, "selectHistory": `"ID":"$point","Confirmation":"alice","Approval":"$point"`,
	"historyPoints": `"HistoryID":"$account","Approval":"$point"`, "historyBrowse": `"HistoryID":"$account","Approval":"$point","ID":"$point"`,
	"historyDownload": `"HistoryID":"$account","Approval":"$point","ID":"$point"`, "historyCandidates": `"Targets":["alice","bob"]`, "historyDates": `"Approval":"x"`,
	"holdHistories":     `"Choices":[{"Account":"alice","ID":"$point","Approval":"x"}],"Confirmation":"HOLD 1"`,
	"activateHistories": `"Choices":[{"Account":"alice","ID":"$point","Approval":"x"}],"Confirmation":"ACTIVATE 1"`,
	"policy":            `"Schedule":"01:15","OnDemand":true,"DNSRecovery":true,"Retention":{"Last":2}`, "queuePolicy": `"QueuePolicy":{"Backup":"high","Retries":1}`,
	"savePlan": `"Plan":{"Name":"Site","Scope":{"Parts":["home"]},"Times":[{"At":"05:00"}]}`, "removePlan": `"PlanID":"$plan"`, "accountTags": `"Tags":["vip"]`,
	"annotate": `"ID":"$point","Annotation":{"Pinned":true,"Note":"keep"}`, "resumeExpiry": `"ID":"alice"`, "databaseInventory": `"Engine":"mysql"`,
	"scheduled": `"Enqueue":true`, "check": `"Enqueue":true`, "sync": `"Enqueue":true`, "compact": `"Enqueue":true`, "index": `"Enqueue":true`,
	"priority": `"ID":"$waiting","Priority":"high"`, "pauseJob": `"ID":"$waiting"`, "resumeJob": `"ID":"$waiting"`, "retryNow": `"ID":"$waiting"`, "cancel": `"ID":"$waiting"`,
	"holdMissing": `"Confirmation":"alice","Approval":"x"`, "restoreMissing": `"ID":"$point","Confirmation":"carol","Approval":"x"`, "activateRecovery": `"ID":"carol","Approval":"x"`,
	"browse": `"ID":"$point","Path":"homedir"`, "compare": `"ID":"$point","Before":"$older"`, "copy": `"ID":"$point","Path":"homedir/site"`,
	"download": `"ID":"$point","Path":"homedir/site"`, "downloadArchive": `"ID":"$point","Path":"homedir","Format":"tar.gz"`, "previewFiles": `"ID":"$point","Path":"homedir/site"`,
	"fileReview": `"ID":"$files"`, "applyFiles": `"ID":"$files","Overwrite":true`, "undoFiles": `"ID":"$applied"`,
	"mailboxes": `"ID":"$point"`, "prepareMail": `"ID":"$point","Path":"homedir/mail/example.test/shop"`, "mailReview": `"ID":"$mail"`,
	"mailMessages": `"ID":"$mail","Folder":"INBOX"`, "restoreMail": `"ID":"$mail","Target":"shop@example.test","Folder":"INBOX"`,
	"mailboxReview": `"ID":"$point","Paged":true`, "restoreMailbox": `"ID":"$point","Target":"shop@example.test","Mailbox":{"Revision":"$point","Confirm":true}`,
	"forwardReview": `"ID":"$point"`, "restoreForwarders": `"ID":"$point","Forward":{"Revision":"$point","Selected":[0],"Confirm":true}`,
	"routingReview": `"ID":"$point","Routing":{"Kind":"defaultAddresses"}`, "restoreMailRules": `"ID":"$point","Routing":{"Kind":"defaultAddresses","Revision":"$point","Selected":[0],"Confirm":true}`,
	"routingUndoReview": `"ID":"$undo-restoreMailRules","Routing":{"Kind":"defaultAddresses"}`, "undoMailRules": `"ID":"$undo-restoreMailRules","Routing":{"Kind":"defaultAddresses","Revision":"$point","Selected":[0],"Confirm":true}`,
	"forwardUndoReview": `"ID":"$undo-restoreForwarders"`, "undoForwarders": `"ID":"$undo-restoreForwarders","Forward":{"Revision":"$point","Selected":[0],"Confirm":true}`,
	"databases": `"ID":"$point","Engine":"mysql"`, "downloadDatabase": `"ID":"$point","Path":"mysql/alice_shop.sql"`, "restoreDatabase": `"ID":"$point","Path":"mysql/alice_shop.sql","PrepareSwap":true`,
	"databaseSwapReview": `"ID":"$undo-restoreDatabase"`, "restoreDatabaseInPlace": `"ID":"$undo-restoreDatabase","Confirmation":"alice_shop","Approval":"$point","Overwrite":true`,
	"databaseUndoReview": `"ID":"$undo-restoreDatabaseInPlace"`, "undoDatabase": `"ID":"$undo-restoreDatabaseInPlace","Confirmation":"alice_shop","Approval":"$point","Overwrite":true`,
	"databaseUsers": `"ID":"$point","Engine":"mysql"`, "dbUserReview": `"ID":"$point","Engine":"mysql","Target":"alice_web"`,
	"restoreDBUser": `"ID":"$point","Engine":"mysql","Target":"alice_web","DBUser":{"Revision":"$point","Confirm":true}`, "dbUserUndoReview": `"ID":"$undo-restoreDBUser"`, "undoDBUser": `"ID":"$undo-restoreDBUser"`,
	"zones": `"ID":"$point"`, "dnsReview": `"ID":"$point","Target":"example.test"`, "restoreDNS": `"ID":"$point","Target":"example.test","DNS":{"Revision":"$point","Groups":[0]}`, "undoDNS": `"ID":"$undo-restoreDNS"`,
	"cronReview": `"ID":"$point"`, "restoreCron": `"ID":"$point","Overwrite":true,"Cron":{"Revision":"$point","Confirm":true}`, "undoCron": `"ID":"$undo-restoreCron"`,
	"sslSites": `"ID":"$point"`, "sslReview": `"ID":"$point","Target":"example.test"`, "restoreSSL": `"ID":"$point","Target":"example.test","SSL":{"Revision":"$point","Fingerprint":"$point","Confirm":true}`, "undoSSL": `"ID":"$undo-restoreSSL"`,
	"ftpReview": `"ID":"$point"`, "restoreFTP": `"ID":"$point","Target":"web@example.test","FTP":{"Revision":"$point","Confirm":true}`, "undoFTP": `"ID":"$undo-restoreFTP"`,
	"undoMailbox": `"ID":"$undo-restoreMailbox"`, "fetch": `"ID":"$download"`,
	"savePrivacy": `"Notices":{"Agreement":"Be kind"}`, "acceptPrivacy": `"Approval":"x","Agree":true`,
	"mfaUnlock": `"Auth":{"Code":"123456"}`, "mfaConfirm": `"Auth":{"Code":"123456","Ticket":"x"}`, "mfaBegin": `"Auth":{"Code":"123456"}`,
	"mfaPolicy": `"Auth":{"Mode":"optional","Minutes":15},"Confirmation":"root"`, "mfaInvite": `"Target":"alice","Confirmation":"alice"`,
}

// Requests that the page never sends.
var oddRequests = []string{
	``, `{`, `null`, `[]`, `"list"`, `7`, `{}`, `{"Action":""}`, `{"Account":"alice"}`, `{"Action":"list"}{}`, `{"Action":"list"} x`,
	`{"Action":7}`, `{"Action":null}`, `{"Action":"list","Account":7}`, `{"Action":"list","Session":7}`, `{"action":"list"}`, `{"ACTION":"list","account":"alice"}`,
	`{"Action":"list","Action":"status","Account":"alice"}`, `{"Action":"status","Account":"bob","Account":"alice"}`, `{"Action":"status","Account":"alice","Account":null}`,
	`{"Action":"list","UID":0}`, `{"Action":"list","grant":"x"}`, `{"Action":"list","lease":{}}`, `{"Action":"list","comingBack":true}`,
	`{"Action":"status","Account":"alice","Overwrite":"yes"}`, `{"Action":"status","Account":"alice","Plan":{"Owner":1}}`, `{"Action":"status","Account":"alice","Tags":["a"],"Search":"b"}`,
	`{"Action":"status","Account":"alice","ID":"x","ID":7}`, `{"Action":"browse","Account":"alice","ID":"x","id":"$point","PATH":"homedir"}`,
	`{"Action":"unknown"}`, `{"Action":"unknown","Account":"alice"}`, `{"Action":"List"}`, `{"Action":"list "}`, `{"Action":"list/"}`, `{"Action":"/list"}`,
	`{"Action":"../list"}`, `{"Action":".."}`, `{"Action":"."}`, `{"Action":"accounts/alice/status"}`, `{"Action":"{action}"}`, `{"Action":"accounts"}`, `{"Action":"li\u0000st"}`,
	`{"Action":"status","Account":"../alice"}`, `{"Action":"status","Account":".."}`, `{"Action":"status","Account":"."}`, `{"Action":"status","Account":"alice/"}`, `{"Action":"status","Account":"/alice"}`,
	`{"Action":"status","Account":"alice%2f"}`, `{"Action":"status","Account":"Alice"}`, `{"Action":"status","Account":" alice"}`, `{"Action":"status","Account":"alice\u0000"}`, `{"Action":"status","Account":"αλίκη"}`,
	`{"Action":"list","Account":"../alice"}`, `{"Action":"queue","Account":"no body"}`,
	`{"Action":"status","Account":"` + strings.Repeat("a", 9000) + `"}`, `{"Action":"` + strings.Repeat("a", 9000) + `"}`, `{"Action":"list","Search":"` + strings.Repeat("a", 17000) + `"}`,
	`{"Action":"list","Session":"$point"}`, `{"Action":"list","Session":"x\ny"}`, `{"Action":"list","Auth":{"Code":"123456"}}`, `{"Action":"list","Auth":{"Code":"123456"},"Session":"x"}`, `{"Action":"list","Auth":{"Bogus":1}}`,
	`{"Action":"downloadArchive","Account":"alice","ID":"$point","LockSet":"$point","Format":"tar"}`, `{"Action":"download","Account":"alice","ID":"$point","Path":"homedir","LockSet":"$point"}`,
	`{"Action":"downloadArchive","Account":"alice","ID":"$point","Target":"mirror","Format":"tar"}`, `{"Action":"downloadArchive","Account":"alice","ID":"$point","Format":"tar"}`,
	`{"Action":"copy","Account":"alice","ID":"$point","Path":"homedir/../etc"}`, `{"Action":"download","Account":"alice","ID":"$point","Path":"cp/alice"}`, `{"Action":"browse","Account":"alice","ID":"$point","Path":""}`,
	`{"Action":"copy","Account":"alice","ID":"$point","Path":"homedir","PrepareSwap":true}`, `{"Action":"backup","Account":"alice","PlanID":"$plan"}`, `{"Action":"backup","Account":"alice","PlanID":"none"}`,
	`{"Action":"status","Account":"alice","HistoryID":"x"}`, `{"Action":"status","Account":"alice","Targets":["bob"]}`,
	`{"Action":"copy","Account":"alice","ID":"$point","Path":"homedir","Acceptance":{"Ticket":"x","Accepted":[]}}`,
}

// The page names the open account for every action, also for one that concerns
// the whole server. There the name has no meaning, whatever it is.
var oddAccounts = []string{"", ".", "..", "...", "a/b", "/a", "a/", "a//b", "../queue", "%2F", "%2f..", "%", "?x=1", "#x", "a b", "+", ";", "{account}", "ALICE", "accounts", "a\\u0000b", "a\\nb", "a\\\\b", "é", strings.Repeat("a", 499), strings.Repeat("a", 501), strings.Repeat("é", 700), strings.Repeat("/", 900), strings.Repeat("a", 9000)}

func label(name string) string { return system.ReviewDigest(name) }

// answerLab is one server with a customer, a neighbour, a reseller, a folder
// and an account on hold. Every request gets a new one.
type answerLab struct {
	server *Service
	ids    map[string]account.Identity
}

const labRestic = `#!/bin/sh
case "$1" in
 cat) echo '{"id":"` + "$ID" + `"}';;
 snapshots) echo '[{"ID":"$POINT","Hostname":"'"$4"'","Tree":"$POINT","Tags":["ready","account"],"Time":"2026-01-02T03:04:05Z"}]';;
 ls) touch /tmp/reading; while test -e /tmp/hold; do sleep .02; done; cat <<'NODES'
{"name":"homedir","type":"dir","path":"/homedir"}
{"name":"site","type":"dir","path":"/homedir/site"}
{"name":"mail","type":"dir","path":"/homedir/mail"}
{"name":"example.test","type":"dir","path":"/homedir/mail/example.test"}
{"name":"shop","type":"dir","path":"/homedir/mail/example.test/shop"}
{"name":"mysql","type":"dir","path":"/mysql"}
{"name":"alice_shop.sql","type":"file","path":"/mysql/alice_shop.sql","size":9}
{"name":"dnszones","type":"dir","path":"/dnszones"}
{"name":"example.test.db","type":"file","path":"/dnszones/example.test.db","size":9}
NODES
 ;;
 diff) echo '{"message_type":"change","path":"/site/index.php","modifier":"M"}';;
 *) exit 1;;
esac
`

// labCpanel stands in for whmapi1 and for uapi, which is the only way to a
// batch. The hosting plan includes every feature. cPanel refuses the rest.
const labCpanel = `#!/bin/sh
case "${0##*/} $* $(cat)" in
 'whmapi1 --output=json --input=json uapi_cpanel '*'"has_feature"'*) echo '{"metadata":{"result":1},"data":{"uapi":{"status":1,"errors":null,"data":1}}}';;
 whmapi1*) echo '{"metadata":{"result":0,"reason":"rejected"}}';;
 *) echo '{"result":{"status":0,"errors":["rejected"],"data":null}}';;
esac
`

func newAnswerLab(t *testing.T) *answerLab {
	lab := &answerLab{server: new(Service), ids: map[string]account.Identity{}}
	for _, dir := range []string{"/usr/local/cpanel/bin", "/usr/local/thebackup", "/var/cpanel/users", "/var/cpanel/suspended", "/run/thebackup"} {
		testkit.Must(t, os.MkdirAll(dir, 0755))
	}
	for _, dir := range []string{system.ConfigDir, system.DataDir} {
		testkit.Must(t, os.MkdirAll(dir, 0700))
		testkit.Must(t, os.Chmod(dir, 0700))
	}
	// An empty list denies cron to nobody.
	testkit.Must(t, os.WriteFile("/etc/cron.deny", nil, 0644))
	users, err := os.OpenFile("/etc/passwd", os.O_APPEND|os.O_WRONLY, 0)
	testkit.Must(t, err)
	defer users.Close()
	for i, name := range []string{"alice", "bob", "partner", "stranger"} {
		id := account.Identity{Name: name, UID: uint32(5001 + i), GID: uint32(5001 + i), Home: "/home/" + name, Created: "123"}
		lab.ids[name] = id
		_, err = fmt.Fprintf(users, "%s:x:%d:%d::%s:/bin/sh\n", name, id.UID, id.GID, id.Home)
		testkit.Must(t, err)
		if name != "stranger" {
			testkit.Must(t, os.MkdirAll(id.Home, 0755))
			testkit.Must(t, os.WriteFile("/var/cpanel/users/"+name, []byte("STARTDATE=123\nOWNER=partner\nDNS=example.test\n"), 0600))
		}
	}
	program := strings.NewReplacer("$ID", label("repository"), "$POINT", label("point")).Replace(labRestic)
	testkit.Must(t, os.WriteFile(system.ResticBin, []byte(program), 0755))
	for _, program := range []string{"whmapi1", "uapi"} {
		testkit.Must(t, os.WriteFile("/usr/local/cpanel/bin/"+program, []byte(labCpanel), 0755))
	}
	return lab
}

// Finished jobs of one caller, so that every undo and every review has one.
func (lab *answerLab) finished(t *testing.T, work, owner string, uid uint32, grant string) []job.Job {
	var jobs []job.Job
	when := time.Now().Add(-time.Minute).Truncate(time.Minute)
	add := func(kind string, j job.Job, files ...string) {
		j.ID, j.UID, j.Grant, j.State, j.Finished = label(kind+owner), uid, grant, "Completed", when
		if j.Point == "" {
			j.Point = label("point")
		}
		for _, prefix := range files {
			testkit.Must(t, os.WriteFile(filepath.Join(work, prefix+"-"+j.ID), []byte("{}"), 0600))
		}
		jobs = append(jobs, j)
	}
	add("files", job.Job{Action: "previewFiles", Path: "homedir/site", Totals: &job.FileTotals{Create: 1, Replace: 1}}, "plan", "payload")
	add("applied", job.Job{Action: "applyFiles", Path: "homedir/site", Result: "x"}, "undo")
	add("mail", job.Job{Action: "prepareMail", Path: "homedir/mail/example.test/shop", Messages: 2}, "mailplan", "maildata")
	add("download", job.Job{Action: "download", Path: "homedir/site", Result: "site.tar"}, "download")
	for action, undo := range map[string]string{"restoreDNS": "dnsundo", "restoreCron": "cronundo", "restoreSSL": "sslundo", "restoreFTP": "ftpundo", "restoreMailbox": "mailboxundo", "restoreDBUser": "dbundo", "restoreForwarders": "forwardundo", "restoreMailRules": "routingundo", "restoreDatabase": "x", "restoreDatabaseInPlace": "x"} {
		j := job.Job{Action: action, Target: "example.test", SSLUndoHash: label("x"), FTPUndoHash: label("x")}
		switch action {
		case "restoreDBUser":
			j.DBEngine, j.DBGrants = plan.MySQLEngine, 1
		case "restoreForwarders":
			j.ForwardKinds.Address = true
		case "restoreMailRules":
			j.RouteKind, j.Routes = plan.DefaultAddresses, 1
		case "restoreDatabase", "restoreDatabaseInPlace":
			j.Path, j.Result, j.Target = "mysql/alice_shop.sql", "alice_tb0123456789ab", "alice_shop"
			j.Tables, j.DBStamp, j.PrepareSwap = 1, label("x"), action == "restoreDatabase"
			if !database.SwapPair(j).Valid() {
				t.Fatal("the name of the prepared copy is not valid any more")
			}
		}
		add("undo-"+action, j, undo)
	}
	slices.SortFunc(jobs, func(a, b job.Job) int { return strings.Compare(a.ID, b.ID) })
	return jobs
}

// prepare builds the server again. mode names what differs from a plain one.
func (lab *answerLab) prepare(t *testing.T, mode string) {
	for _, dir := range []string{system.ConfigDir, system.DataDir} {
		left, err := os.ReadDir(dir)
		testkit.Must(t, err)
		for _, f := range left {
			testkit.Must(t, os.RemoveAll(filepath.Join(dir, f.Name())))
		}
	}
	const suspension = "/var/cpanel/suspended/alice"
	if mode == "suspended" {
		testkit.Must(t, os.WriteFile(suspension, []byte("unpaid\n"), 0600))
	} else if err := os.Remove(suspension); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	testkit.Must(t, os.WriteFile(system.ConfigDir+"/destinations", []byte(`{"offsite":"sftp:lab:/backups"}`), 0600))
	s := lab.server
	*s = Service{deleted: deletedStore{wake: make(chan struct{}, 1)}, newAccounts: newAccountStore{wake: make(chan struct{}, 1)}, limits: plan.QueueLimits{Workers: 2, BackupWorkers: 2},
		vaultWake: make(chan struct{}, 1), tenants: map[string]*Tenant{}, wake: make(chan struct{}, 1), reads: make(chan struct{}, 3)}
	policy := mfa.DefaultFactorPolicy()
	if mode == "two-step" {
		policy.Mode = "required"
	}
	s.factors = newMFAStore(policy)
	notices := access.ProviderNotices{}
	if mode == "notices" {
		notices = access.ProviderNotices{Revision: label("notices"), Agreement: "Be kind"}
	}
	s.notices.current.Store(&notices)
	defaults := access.ResellerPolicy{}
	s.resellers.current.Store(&defaults)
	if mode == "conditions" {
		s.conditions.policy = access.ConditionPolicy{Revision: label("conditions"), Items: []access.RestoreCondition{{ID: label("condition"), Text: "Ask first"}}}
	}
	testkit.Must(t, s.monitors.start())
	testkit.Must(t, s.deleted.open(deletedPath))
	testkit.Must(t, s.orphans.open(orphanFile))
	testkit.Must(t, s.loadRuns(runPath))
	s.groups.wake = make(chan struct{}, 1)

	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	points := []storage.Point{
		{ID: label("point"), Tree: label("tree"), Original: label("point"), Account: true, Time: when, Files: 3, Bytes: 9, MySQLUserIndex: true, PostgresUserIndex: true, MailboxIndex: true, ForwardIndex: true, FTPIndex: true, MailRules: plan.RouteFlags{Defaults: true, Global: true, Mailbox: true}},
		{ID: label("older"), Tree: label("tree"), Original: label("older"), Account: true, Time: when.Add(-24 * time.Hour), Files: 3, Bytes: 9},
	}
	partner := lab.ids["partner"]
	for _, name := range []string{"alice", "bob", "reports", "carol"} {
		a := account.Account{Identity: lab.ids[name], ID: label(name), Repo: "/tmp/store/" + name, Open: true, Domain: "example.test"}
		switch name {
		case "alice":
			a.Reseller, a.ResellerVersion = &partner, label("version")
			if mode == "narrow" {
				a.ResellerRules = account.ResellerRules{"browse": "deny", "backup": "allow", "dns": "deny", "copy": "deny"}
			}
		case "reports":
			a.Identity, a.Directory, a.Domain = account.Identity{Name: name}, "/srv/reports", ""
		case "carol":
			a.Identity = account.Identity{Name: name, UID: 6001, GID: 6001, Home: "/home/carol", Created: "9"}
			a.Held = &account.RecoveryHold{Snapshot: label("hold"), Policy: job.Portable(job.State{})}
		}
		testkit.Must(t, system.WriteJSON(filepath.Join(system.ConfigDir, name+".json"), a))
		testkit.Must(t, os.WriteFile(account.KeyPath(a), []byte("key\n"), 0600))
		r, err := storage.For(a)
		testkit.Must(t, err)
		tenant, err := s.managedTenant(r)
		testkit.Must(t, err)
		s.tenants[name] = tenant
		if name == "carol" {
			continue
		}
		state := job.State{Points: points, Plans: []plan.BackupPlan{{ID: label("plan"), Name: "Site", Scope: plan.CaptureScope{Parts: []string{"home"}}, Times: []plan.Trigger{{At: "05:00"}}}}}
		if name == "alice" {
			state.Jobs = slices.Concat(lab.finished(t, r.Work, "root", 0, ""), lab.finished(t, r.Work, "alice", a.UID, ""), lab.finished(t, r.Work, "partner", partner.UID, tenant.grantStamp(partner.UID)))
			state.Schedule, state.AlertEmail, state.Tags = "02:00", "admin@example.test", []string{"old"}
			if mode != "closed" {
				state.OnDemand, state.OriginalRestore, state.DatabaseRecovery, state.PostgresRecovery, state.MailRecovery = true, true, true, true, true
				state.DNSRecovery, state.CronRecovery, state.SSLRecovery, state.FTPRecovery, state.MailboxRecovery, state.MailboxRestrictions = true, true, true, true, true, true
				state.ForwardRecovery, state.DomainForwardRecovery, state.MySQLUsers, state.PostgresUsers, state.MySQLReplace, state.PostgresReplace = true, true, true, true, true, true
				state.MailRules = plan.RouteFlags{Defaults: true, Global: true, Mailbox: true}
			}
			if mode == "busy" {
				for _, j := range []job.Job{{ID: label("waitingroot"), Action: "check"}, {ID: label("waitingalice"), Action: "download", UID: a.UID, Point: points[0].ID, Path: "homedir"}, {ID: label("waitingpartner"), Action: "copy", UID: partner.UID, Grant: tenant.grantStamp(partner.UID), Path: "homedir"}} {
					j.State, j.Created = "Queued", time.Now()
					state.Jobs = append([]job.Job{j}, state.Jobs...)
				}
			}
			if mode == "expiry" {
				state.ExpiryHold = true
			}
		}
		testkit.Must(t, tenant.save(state))
	}
	if mode == "damaged" {
		delete(s.tenants, "alice")
		s.damaged = map[string]bool{"alice": true}
		testkit.Must(t, os.WriteFile(system.ConfigDir+"/alice.json", []byte(`{"Name":"alice"`), 0600))
	}
	if mode == "pilot" {
		delete(s.tenants, "reports")
		delete(s.tenants, "carol")
		s.pilot = pilotAccounts{"alice": lab.ids["alice"], "bob": lab.ids["bob"]}
	}
}

var randomToken = regexp.MustCompile(`[0-9a-f]{64}|[0-9a-f]{32}`)
var recentTime = regexp.MustCompile(`20\d\d-\d\d-\d\dT[0-9:.]+(Z|[+-]\d\d:\d\d)`)

// steady replaces what differs from one run to the next.
func steady(text string, known map[string]string) string {
	text = randomToken.ReplaceAllStringFunc(text, func(id string) string {
		if name := known[id]; name != "" {
			return "<" + name + ">"
		}
		return "<random>"
	})
	return recentTime.ReplaceAllStringFunc(text, func(stamp string) string {
		if at, err := time.Parse(time.RFC3339Nano, stamp); err == nil && time.Since(at).Abs() < 72*time.Hour {
			return "<now>"
		}
		return stamp
	})
}

// brief is the line of the saved file for one answer.
func brief(status int, contentType string, body []byte) string {
	text := strings.TrimSpace(string(body))
	if contentType == "application/json" {
		var reply map[string]json.RawMessage
		if json.Unmarshal(body, &reply) != nil {
			return fmt.Sprint(status, " broken JSON")
		}
		maps.DeleteFunc(reply, func(_ string, part json.RawMessage) bool {
			return slices.Contains([]string{"null", `""`}, string(part))
		})
		text = "{" + strings.Join(slices.Sorted(maps.Keys(reply)), " ") + "}"
	}
	return fmt.Sprint(status, " ", text)
}

func TestAnswers(t *testing.T) {
	if os.Getenv("TEST_ANSWERS") == "" {
		t.Skip("requires a disposable container")
	}
	if _, err := os.Stat("/.dockerenv"); err != nil || os.Geteuid() != 0 {
		t.Fatal("not a disposable container")
	}
	lab := newAnswerLab(t)
	known := map[string]string{}
	places := []string{"$point", label("point"), "$older", label("older"), "$plan", label("plan"), "$account", label("alice")}
	for _, name := range []string{"point", "older", "tree", "plan", "alice", "bob", "carol", "reports", "repository", "condition", "notices", "version"} {
		known[label(name)] = name
	}
	owners := []string{"root", "alice", "partner"}
	kinds := []string{"files", "applied", "mail", "download", "waiting", "undo-restoreDNS", "undo-restoreCron", "undo-restoreSSL", "undo-restoreFTP", "undo-restoreMailbox", "undo-restoreDBUser", "undo-restoreForwarders", "undo-restoreMailRules", "undo-restoreDatabaseInPlace", "undo-restoreDatabase"}
	for _, kind := range kinds {
		for _, owner := range owners {
			known[label(kind+owner)] = kind + " of " + owner
		}
	}
	callers := []string{"root", "alice", "partner", "bob", "stranger"}
	uids := map[string]uint32{}
	for _, name := range callers {
		uids[name] = lab.ids[name].UID
	}

	var caller uint32
	entry := entryOf(t, lab.server)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entry.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), peerKey{}, caller)))
	}))
	defer server.Close()
	var out strings.Builder
	full := io.Discard
	if path := os.Getenv("TEST_ANSWERS_FULL"); path != "" {
		f, err := os.Create(path)
		testkit.Must(t, err)
		defer f.Close()
		full = f
	}
	ask := func(mode, request, transport string) {
		shown := request
		if len(shown) > 400 {
			shown = shown[:60] + fmt.Sprintf("... (%d bytes)", len(request))
		}
		fmt.Fprintf(&out, "%s %s%s\n", mode, transport, steady(shown, known))
		var last string
		var same []string
		flush := func() {
			if last != "" {
				fmt.Fprintf(&out, "  %s: %s\n", strings.Join(same, " "), last)
			}
		}
		for _, name := range callers {
			lab.prepare(t, mode)
			caller = uids[name]
			resp, err := sendTo(t, server.URL, request, transport)
			line := ""
			if err != nil {
				line = "not sent: " + err.Error()
			} else {
				body, err := io.ReadAll(resp.Body)
				testkit.Must(t, err)
				resp.Body.Close()
				line = steady(brief(resp.StatusCode, resp.Header.Get("Content-Type"), body), known)
				resp.Header.Del("Date")
				headers, err := json.Marshal(resp.Header)
				testkit.Must(t, err)
				fmt.Fprintf(full, "%s %s%s %s\n%d %s\n%s\n\n", mode, transport, steady(shown, known), name, resp.StatusCode, headers, steady(string(body), known))
			}
			if line != last {
				flush()
				last, same = line, nil
			}
			same = append(same, name)
		}
		flush()
	}
	everything := slices.Concat(forAccounts, forAdministrator, forEverybody)
	slices.Sort(everything)
	expand := func(action, name string) []string {
		q := `{"Action":"` + action + `"`
		if name != "" {
			q += `,"Account":"` + name + `"`
		}
		fields := usefulFields[action]
		if fields == "" {
			return nil
		}
		fields = strings.NewReplacer(places...).Replace(fields)
		at := slices.IndexFunc(kinds, func(kind string) bool { return strings.Contains(fields, `"$`+kind+`"`) })
		if at < 0 {
			return []string{q + "," + fields + "}"}
		}
		var all []string
		for _, owner := range owners {
			all = append(all, q+","+strings.ReplaceAll(fields, "$"+kinds[at], label(kinds[at]+owner))+"}")
		}
		return all
	}
	// The short form is what the repository keeps. A change of the entry of the
	// service is worth a comparison of all of it, before and after.
	names := []string{"", "alice", "carol"}
	thorough := os.Getenv("TEST_ANSWERS") == "all"
	if thorough {
		names = append(names, "bob", "reports", "nobody")
	}
	for _, action := range everything {
		for _, name := range names {
			q := `{"Action":"` + action + `"`
			if name != "" {
				q += `,"Account":"` + name + `"`
			}
			ask("open", q+"}", "")
			for _, request := range expand(action, name) {
				ask("open", request, "")
			}
		}
		for _, mode := range []string{"closed", "narrow", "busy", "expiry", "pilot", "two-step", "notices", "conditions", "suspended", "damaged"} {
			requests := append(expand(action, "alice"), `{"Action":"`+action+`","Account":"alice"}`)
			if !thorough {
				requests = requests[(len(requests)-1)/2:][:1] // The customer's own job, where it takes one.
			}
			for _, request := range requests {
				if mode != "busy" && mode != "expiry" || slices.Contains(forAccounts, action) || slices.Contains(forAdministrator, action) {
					ask(mode, request, "")
				}
			}
		}
	}
	for _, request := range oddRequests {
		request = strings.NewReplacer(places...).Replace(request)
		for _, mode := range []string{"open", "pilot", "two-step", "notices"} {
			ask(mode, request, "")
		}
		ask("open", request, "page ")
	}
	for _, name := range oddAccounts {
		for _, action := range []string{"storage", "groupJobs", "list", "privacy", "mfaStatus", "unknown"} {
			ask("open", `{"Action":"`+action+`","Account":"`+name+`"}`, "")
		}
	}
	// The only exception. An account named "/" cannot be a part of an address:
	// Go does not match it with a route. No account has this name, so refusing it
	// is safe. Before, an action for the whole server ignored it.
	for _, name := range callers {
		lab.prepare(t, "open")
		caller = uids[name]
		resp, err := sendTo(t, server.URL, `{"Action":"queue","Account":"/"}`, "")
		testkit.Must(t, err)
		body, err := io.ReadAll(resp.Body)
		testkit.Must(t, err)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || string(body) != "Access denied\n" {
			t.Errorf("account / for %s: %d %s", name, resp.StatusCode, body)
		}
	}
	if path := os.Getenv("TEST_ANSWERS_WRITE"); path != "" {
		testkit.Must(t, os.WriteFile(path, []byte(out.String()), 0644))
		return
	}
	got, want := strings.Split(out.String(), "\n"), strings.Split(savedAnswers, "\n")
	wrong := 0
	for i := range max(len(got), len(want)) {
		var a, b string
		if i < len(got) {
			a = got[i]
		}
		if i < len(want) {
			b = want[i]
		}
		if a != b {
			t.Errorf("line %d\n  now   %s\n  saved %s", i+1, a, b)
			if wrong++; wrong > 20 {
				t.Fatal("and more")
			}
		}
	}
}
