package service

import (
	"path/filepath"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/groups"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/recovery"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestSwitchAccount(t *testing.T) {
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	tenant := &Tenant{repo: storage.Repository{Work: t.TempDir()}}
	nightly := backupStart{Schedule: "04:00", Retention: plan.Retention{Last: 2, Daily: 7}}
	testkit.Must(t, nightly.validate())
	for _, bad := range []backupStart{{Schedule: "4:00"}, {Schedule: "24:00"}, {Retention: plan.Retention{Last: 1}}, {Calendar: plan.Calendar{EveryHours: 5}}} {
		if bad.validate() == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	first := job.State{Retention: nightly.Retention}
	testkit.Must(t, nightly.begin(&first, now))
	testkit.Must(t, tenant.save(first))
	s := tenant.view()
	if len(s.Jobs) != 1 || s.Jobs[0].Action != "backup" || s.Schedule != "04:00" || s.Retention != nightly.Retention {
		t.Fatalf("first start: %+v", s)
	}
	// The first backup covers this morning's slot, not tomorrow's.
	if _, due := s.Due(now.Add(time.Hour)); due {
		t.Fatal("this morning's slot ran again")
	}
	if tenant.start(nightly, now) != accountOn {
		t.Fatal("switched on twice")
	}
	stopped := false
	tenant.cancel = func() { stopped = true }
	testkit.Must(t, tenant.switchOff(now))
	s = tenant.view()
	if !s.Off || s.Jobs[0].State != "Cancelled" || stopped {
		t.Fatalf("switch off: %+v stopped=%v", s.Jobs[0], stopped)
	}
	if _, due := s.Due(now.AddDate(0, 0, 3)); due || len(groups.Schedules(s, nil)) != 0 {
		t.Fatal("a schedule survives while the account is off")
	}
	if tenant.request(Request{Action: "backup"}, 0, "Administrator", now) != accountOff {
		t.Fatal("a manual backup ran while the account was off")
	}
	several := Service{tenants: map[string]*Tenant{"alice": tenant}, wake: make(chan struct{}, 1)}
	if res, err := several.dispatch(t.Context(), Request{Action: "batchBackup", Targets: []string{"alice"}}, 0); err != nil || res.Batch[0].Reason != accountOff.Error() {
		t.Fatal("wrong reason among several accounts", res.Batch, err)
	}
	tenant.state.QueuePolicy.StaleHours = 1
	if w := queueWarnings(map[string]*Tenant{"alice": tenant}, now.AddDate(0, 0, 3)); len(w) != 0 {
		t.Fatal("overdue although nobody wants a backup", w)
	}
	if member, usage, err := sampleAccount(t.Context(), "alice", tenant); usage != nil || err != nil || member.Name != "" {
		t.Fatal("a shared job reaches an account that is off")
	}
	if !job.Portable(s).Off || !recovery.Resume(job.Portable(s), now, nil, system.Token()).Off {
		t.Fatal("a recovered configuration switches the account on")
	}
	// The alarm for an old backup waits for the first new one.
	old := now.AddDate(0, 0, -20)
	tenant.state.Monitor, tenant.state.MonitorSince = plan.BackupMonitor{GapMinutes: 1560}, old
	tenant.state.Points = []storage.Point{{ID: system.Token(), Time: old, Files: 1}}
	alarms := func() int {
		n := 0
		for _, row := range monitorJobs(map[string]*Tenant{"alice": tenant}, nil, now.Add(time.Minute)).Rows {
			n += len(row.Alerts)
		}
		return n
	}
	// Coming back changes the schedule and leaves retention alone.
	testkit.Must(t, tenant.start(backupStart{Schedule: "02:00", Retention: plan.Retention{Last: 2}}, now))
	s = tenant.view()
	if s.Off || s.Schedule != "02:00" || s.Retention != nightly.Retention || !s.Jobs[0].Active() {
		t.Fatalf("back on: %+v", s)
	}
	if n := alarms(); n != 0 {
		t.Fatal("an alarm before the first new backup", n)
	}
	tenant.suspension.resumed = time.Time{}
	if alarms() == 0 {
		t.Fatal("this test would not notice the alarm")
	}
	if _, due := s.Due(now.AddDate(0, 0, 1)); due {
		t.Fatal("a second backup was queued while the first one waits")
	}
	s.Jobs[0].State = "Running"
	tenant.state = s
	testkit.Must(t, tenant.switchOff(now))
	if !stopped || tenant.view().Jobs[0].State != "Running" {
		t.Fatal("a running backup was not asked to stop")
	}
}

func TestReadUsage(t *testing.T) {
	sizes, err := readUsage([]byte(`{"metadata":{"result":1,"reason":"OK"},"data":{"accounts":[
		{"user":"alice","blocks_used":820,"blocks_limit":"524288"},{"user":"bob","blocks_used":"2048"},
		{"user":"none","blocks_used":null},{"user":"odd","blocks_used":"unlimited"},{"user":"zero","blocks_used":0}]}}`))
	testkit.Must(t, err)
	if len(sizes) != 2 || sizes["alice"] != 820<<10 || sizes["bob"] != 2048<<10 {
		t.Fatalf("sizes: %v", sizes)
	}
	if _, err = readUsage([]byte(`{"metadata":{"result":0,"reason":"no"}}`)); err == nil {
		t.Fatal("a refused call looked like an empty server")
	}
}

// The disk is full when an account comes back. It stays off, says so, and the
// next attempt works.
func TestSwitchOnWithFullDisk(t *testing.T) {
	now := time.Now()
	work := t.TempDir()
	tenant := &Tenant{repo: storage.Repository{Work: work}, state: job.State{Off: true, Retention: plan.Retention{Last: 5}}}
	tenant.repo.Work = filepath.Join(work, "full")
	if tenant.start(backupStart{Schedule: "04:00"}, now) == nil {
		t.Fatal("reported as saved")
	}
	if s := tenant.view(); !s.Off || len(s.Jobs) != 0 || s.Schedule != "" {
		t.Fatal("looks switched on", s.Off, s.Schedule)
	}
	tenant.repo.Work = work
	testkit.Must(t, tenant.start(backupStart{Schedule: "04:00"}, now))
	if s := tenant.view(); s.Off || len(s.Jobs) != 1 || s.Schedule != "04:00" || s.Retention.Last != 5 {
		t.Fatal("second attempt", s)
	}
}

func TestAddressInUse(t *testing.T) {
	old := account.PriorAccount{Repo: "sftp:box:/b/earlier"}
	a := account.Account{Repo: "sftp:box:/b/alice", Copies: []account.Replica{{Repo: "s3:https://s3.example.test/b/alice"}}, History: []account.PriorAccount{old}}
	s := Service{tenants: map[string]*Tenant{"alice": {repo: storage.Repository{Account: a}}}}
	for repo, want := range map[string]bool{a.Repo: true, a.Copies[0].Repo: true, old.Repo: true, "sftp:box:/b/alic": false, "sftp:box:/b/alice2": false} {
		if s.usesAddress(repo) != want {
			t.Error(repo)
		}
	}
}
