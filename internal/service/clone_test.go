package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/clone"
	"thebackup/internal/groups"
	"thebackup/internal/hooks"
	"thebackup/internal/job"
	"thebackup/internal/monitor"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestCloneQueueAndRecovery(t *testing.T) {
	g := groups.GroupJob{Plan: plan.BackupPlan{ID: system.Token(), Name: "Clone", Scope: plan.CaptureScope{Parts: []string{"account"}}}, Version: system.Token(), Clone: &groups.CloneSpec{Peer: "standby", Version: system.Token()}, Filter: groups.GroupFilter{Status: "active", All: true}}
	if !g.ValidClone() {
		t.Fatal("valid definition")
	}
	b, err := json.Marshal([]groups.GroupJob{g})
	testkit.Must(t, err)
	_, err = groups.ParseGroupBook(b)
	testkit.Must(t, err)
	for _, skip := range [][]string{{"mailconfig"}, {"--users"}, {"ftp", "ftp"}} {
		g.Clone.Skip = skip
		if g.ValidClone() {
			t.Fatal("bad skip list")
		}
	}
	g.Clone.Skip = nil
	tenant, err := openTenant(storage.Repository{Work: t.TempDir()})
	testkit.Must(t, err)
	testkit.Must(t, tenant.queueGroup(g, groups.Member{}, "daily", time.Now(), groupRun{}))
	testkit.Must(t, tenant.queueGroup(g, groups.Member{}, "daily", time.Now(), groupRun{}))
	state := tenant.view()
	if len(state.Jobs) != 1 {
		t.Fatal("duplicate scheduled clone")
	}
	j := &state.Jobs[0]
	if !j.UsesBackupWorker() || j.Capture() || hooks.Event(*j) != "clone" || j.RetryLimit != 0 {
		t.Fatal("wrong queue policy")
	}
	j.Stage = "applyClone"
	j.State = "Running"
	if !committing(*j) {
		t.Fatal("cancellable transfer")
	}
	testkit.Must(t, tenant.save(state))
	reopened, err := openTenant(tenant.repo)
	testkit.Must(t, err)
	after := reopened.view().Jobs[0]
	if after.State != "Interrupted" || !after.Unconfirmed || after.Problem != clone.Unconfirmed.Error() {
		t.Fatal("ambiguous transfer lost")
	}
}

func TestCloneMonitor(t *testing.T) {
	now := time.Now().UTC()
	tnt := &Tenant{repo: storage.Repository{Account: account.Account{ID: system.Token()}}}
	g := groups.GroupJob{Version: system.Token(), Plan: plan.BackupPlan{ID: system.Token(), Name: "Standby", Monitor: plan.BackupMonitor{GapMinutes: 60}}, Clone: &groups.CloneSpec{Peer: "standby"}}
	g.Report = &groups.GroupReport{Members: []groups.MonitoredMember{{Account: "alice", Binding: tnt.repo.ID, Since: now.Add(-time.Hour)}}}
	tnt.state.Points = []storage.Point{{PlanID: g.Plan.ID, Time: now}}
	view := func() monitor.View { return monitorJobs(map[string]*Tenant{"alice": tnt}, []groups.GroupJob{g}, now) }
	v := view()
	if v.Critical != 1 || !v.Rows[0].Clone || v.Rows[0].Alerts[0] != "missingClone" {
		t.Fatal("a backup hid a missing clone", v)
	}
	j := monitor.Journal{Open: v.Active}
	_, notice := j.Reserve(monitor.Delivery{Frequency: "immediate", Revision: system.Token(), Email: "ops@example.test", Changed: now.Add(-time.Hour)}, now)
	if notice.Missing != 0 || notice.MissingClones != 1 || notice.Count() != 1 {
		t.Fatal("incorrect clone notice", notice)
	}
	tnt.state.LastClone = map[string]job.CloneStamp{g.Plan.ID: {Version: g.Version, Time: now}}
	if view().Critical != 0 {
		t.Fatal("successful handoff did not clear monitor")
	}
	g.Version = system.Token()
	if view().Critical != 1 {
		t.Fatal("edited job inherited an old destination's result")
	}
}

// The destination is full. The message must not send the administrator to look
// for space on this server.
func TestCloneNamesTheFullServer(t *testing.T) {
	here := problem(job.Job{Action: "clone", Stage: "sendClone"}, refuse.LowSpace)
	there := problem(job.Job{Action: "clone", Stage: "sendClone"}, clone.NoRoom)
	if there == here || !strings.Contains(there, "receiving server") {
		t.Fatal("wrong server", there)
	}
}
