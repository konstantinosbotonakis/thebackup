package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/groups"
	"thebackup/internal/job"
	"thebackup/internal/monitor"
	"thebackup/internal/plan"
	"thebackup/internal/recovery"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestMonitorPolicy(t *testing.T) {
	for _, bad := range []plan.BackupMonitor{{GapMinutes: -1}, {RunMinutes: -1}, {WaitMinutes: -1}, {LimitMinutes: -1}, {LimitMinutes: 60, RunMinutes: 60}, {GapMinutes: plan.MaxMonitorMinutes + 1}, {RunMinutes: 720}} {
		if bad.Valid() {
			t.Fatal("invalid limit accepted", bad)
		}
	}
	now := time.Now().UTC()
	m := plan.BackupMonitor{GapMinutes: 2880, RunMinutes: 1440, WaitMinutes: 45, LimitMinutes: 2160}
	p := plan.BackupPlan{Name: "Daily", Monitor: m, MonitorSince: now.Add(-time.Hour), Scope: plan.CaptureScope{Parts: []string{"account"}}}
	plans, err := plan.ChangePlan(nil, p, false)
	testkit.Must(t, err)
	saved := plans[0]
	if saved.Monitor != m || saved.MonitorSince.Before(now) {
		t.Fatal("trusted client baseline or lost monitor")
	}
	plans, err = plan.ChangePlan(plans, saved, false)
	testkit.Must(t, err)
	if plans[0].MonitorSince != saved.MonitorSince {
		t.Fatal("harmless edit reset monitoring")
	}
	v := job.Portable(job.State{Plans: plans, Monitor: m})
	testkit.Must(t, v.Validate(account.Account{}))
	if !v.Plans[0].MonitorSince.IsZero() {
		t.Fatal("live baseline in vault")
	}
	resumed := recovery.Resume(v, now, nil, system.Token())
	if resumed.Monitor != m || resumed.Plans[0].Monitor != m || resumed.MonitorSince != now || resumed.Plans[0].MonitorSince != now {
		t.Fatal("monitor import")
	}
	v.Monitor.LimitMinutes = 1
	if v.Validate(account.Account{}) == nil {
		t.Fatal("invalid timeout imported")
	}
	for _, action := range []string{"monitoring", "saveMonitorDelivery"} {
		if _, err := new(Service).dispatch(t.Context(), Request{Action: action}, 1042); err != refuse.Denied {
			t.Fatal("user saw monitor data")
		}
	}
	tenant, err := openTenant(storage.Repository{Work: t.TempDir()})
	testkit.Must(t, err)
	testkit.Must(t, tenant.request(Request{Action: "policy", Monitor: m}, 0, "Administrator", now))
	testkit.Must(t, tenant.request(Request{Action: "backup"}, 0, "Administrator", now))
	if tenant.view().Jobs[0].LimitMinutes != 2160 {
		t.Fatal("default job limit missing")
	}
}

func TestMonitorCoverage(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	due := now.Add(-24 * time.Hour)
	p := plan.BackupPlan{Name: "Nightly", ID: system.Token(), MonitorSince: due, Monitor: plan.BackupMonitor{GapMinutes: 1440, RunMinutes: 90}}
	q := plan.BackupPlan{Name: "Other", ID: system.Token(), MonitorSince: due, Monitor: plan.BackupMonitor{WaitMinutes: 15}}
	tenant := &Tenant{state: job.State{Plans: []plan.BackupPlan{p, q}, Jobs: []job.Job{
		{ID: system.Token(), Action: "scheduled", PlanID: p.ID, State: "Running", Started: now.Add(-90 * time.Minute)},
		{ID: system.Token(), Action: "backup", PlanID: q.ID, State: "Queued", Created: now.Add(-15 * time.Minute), Paused: true},
		{ID: system.Token(), Action: "backup", PlanID: p.ID, State: "Failed", Finished: now},
	}, Points: []storage.Point{
		{PlanID: q.ID, Time: now}, {Time: now}, {PlanID: p.ID, Time: now, Archive: &storage.ArchiveInfo{}}, {PlanID: p.ID, Time: now.Add(time.Hour)},
	}}}
	inspect := func(at time.Time) monitor.View { return monitorJobs(map[string]*Tenant{"alice": tenant}, nil, at) }
	if inspect(now.Add(-time.Nanosecond)).Critical != 0 {
		t.Fatal("premature alert")
	}
	got := inspect(now)
	if got.Critical != 2 || len(got.Active) != 3 || !slices.Equal(got.Rows[0].Alerts, []string{"missing", "running"}) || got.Rows[1].Status != "Paused" {
		t.Fatal(got)
	}
	tenant.state.Points = append(tenant.state.Points, storage.Point{PlanID: p.ID, Time: now, Partial: true})
	tenant.state.Jobs = nil
	if inspect(now).Critical != 0 {
		t.Fatal("valid matching partial point ignored")
	}
	tenant.state.Monitor = plan.BackupMonitor{GapMinutes: 1}
	tenant.state.MonitorSince = due
	tenant.state.Points = []storage.Point{{Partial: true, Time: now}, {PlanID: q.ID, Time: now}}
	tenant.state.Plans[0].Disabled = true
	if got = inspect(now); got.Critical != 1 || got.Rows[0].Name != "Default backup" {
		t.Fatal("unrelated or partial point reset default clock")
	}
	tenant.repo.Held = &account.RecoveryHold{}
	if len(inspect(now).Rows) > 0 {
		t.Fatal("monitoring held account")
	}
}

func TestMonitorGroupMembers(t *testing.T) {
	now := time.Now().UTC()
	id := system.Token()
	g := groups.GroupJob{Plan: plan.BackupPlan{ID: system.Token(), Name: "Fleet", Monitor: plan.BackupMonitor{GapMinutes: 60}, MonitorSince: now}}
	tenants := map[string]*Tenant{"alice": {repo: storage.Repository{Account: account.Account{ID: id}}}}
	preview := groups.Preview{Members: []groups.Member{{Name: "alice"}, {Name: "bob"}}}
	g.Report = &groups.GroupReport{Members: monitorMembers(g, tenants, preview, now)}
	g.Report.Members = monitorMembers(g, tenants, preview, now.Add(time.Hour))
	tenants["alice"].state.Points = []storage.Point{{PlanID: g.Plan.ID, Time: now.Add(50 * time.Minute)}}
	view := func() monitor.View { return monitorJobs(tenants, []groups.GroupJob{g}, now.Add(time.Hour)) }
	if v := view(); v.Critical != 1 || v.Rows[0].Account != "bob" {
		t.Fatal(v)
	}
	// A night without an answer from cPanel must not end the watch.
	g.Report.Members = monitorMembers(g, tenants, groups.Preview{Unavailable: []string{"alice", "bob", "carol"}}, now.Add(time.Hour))
	if v := view(); v.Critical != 1 || v.Rows[0].Account != "bob" || len(v.Rows) != 2 {
		t.Fatal("unavailable accounts are not watched", v)
	}
	tenants["alice"].repo.ID = system.Token()
	if view().Critical != 2 {
		t.Fatal("replacement account hid missing backup")
	}
	g.Plan.Disabled = true
	if len(view().Rows) != 0 {
		t.Fatal("monitored paused shared job")
	}
}

// Saving a shared job forgets its last run, and with it every account that has a
// recent backup. That must not look as if nobody had one since the rule began.
func TestMonitorAfterEditOfSharedJob(t *testing.T) {
	g := sampleGroup()
	g.Plan.Monitor = plan.BackupMonitor{GapMinutes: 1500}
	jobs, err := groups.ChangeGroup(nil, g, false)
	testkit.Must(t, err)
	now := time.Now().UTC()
	month := now.AddDate(0, -1, 0)
	tenant := &Tenant{repo: storage.Repository{Account: account.Account{ID: system.Token()}}}
	jobs[0].Plan.MonitorSince = month
	jobs[0].Report = &groups.GroupReport{Members: []groups.MonitoredMember{{Account: "alice", Binding: tenant.repo.ID, Since: month}}}
	tenant.state.Points = []storage.Point{{PlanID: jobs[0].Plan.ID, Time: now.Add(-time.Hour)}}
	critical := func(at time.Time) int {
		return monitorJobs(map[string]*Tenant{"alice": tenant}, jobs, at).Critical
	}
	if critical(now) != 0 {
		t.Fatal("late before the edit")
	}
	renamed := jobs[0]
	renamed.Plan.Name = "Shop sites at night"
	jobs, err = groups.ChangeGroup(jobs, renamed, false)
	testkit.Must(t, err)
	if critical(now.Add(time.Minute)) != 0 {
		t.Fatal("a new name raised an alert")
	}
	if critical(now.Add(1501*time.Minute)) != 1 {
		t.Fatal("nobody watches the job after an edit")
	}
}

// Somebody deleted an account in cPanel and then its backups. The next run of
// the shared job forgets it, and until then nobody has to hear about it.
func TestMonitorAfterRemovalOfAccount(t *testing.T) {
	now := time.Now().UTC()
	since := now.AddDate(0, -1, 0)
	g := groups.GroupJob{Plan: plan.BackupPlan{ID: system.Token(), Name: "Fleet", Monitor: plan.BackupMonitor{GapMinutes: 60}}}
	g.Report = &groups.GroupReport{Members: []groups.MonitoredMember{{Account: "alice", Binding: system.Token(), Since: since}, {Account: "bob", Since: since}}}
	v := monitorJobs(map[string]*Tenant{}, []groups.GroupJob{g}, now)
	if v.Critical != 1 || len(v.Rows) != 1 || v.Rows[0].Account != "bob" {
		t.Fatal("only bob could not be added and has no backup", v.Rows)
	}
}

func TestMonitorDelivery(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	cfg := monitor.Delivery{Revision: system.Token(), Changed: now.Add(-time.Hour), Email: "operator@example.invalid", Frequency: "immediate"}
	runtime := monitorService{config: cfg}
	file := filepath.Join(t.TempDir(), "state")
	incident := monitor.Incident{Reason: "waiting", Since: now, Account: "alice", Name: "Private"}
	var attempts int
	send := func(_ context.Context, to string, n monitor.Notice) error {
		attempts++
		if to != cfg.Email || n.Waiting != 1 || n.Count() != 1 {
			t.Fatal("incorrect summary")
		}
		if attempts == 1 {
			return errors.New("failed local handoff")
		}
		return nil
	}
	check := func(at time.Time, active bool) error {
		v := monitor.View{Checked: at, Active: map[string]monitor.Incident{}}
		if active {
			v.Active["wait"] = incident
		}
		return runtime.evaluate(t.Context(), v, file, send)
	}
	if check(now, true) == nil || runtime.journal.Last.Status != "Failed" {
		t.Fatal("failure hidden")
	}
	testkit.Must(t, check(now.Add(time.Minute), true))
	if attempts != 1 {
		t.Fatal("no backoff")
	}
	testkit.Must(t, check(now.Add(5*time.Minute), true))
	if runtime.journal.Last.Status != "Accepted" || attempts != 2 {
		t.Fatal("no retry")
	}
	data, err := os.ReadFile(file)
	testkit.Must(t, err)
	var journal monitor.Journal
	testkit.Must(t, json.Unmarshal(data, &journal))
	if strings.Contains(string(data), cfg.Email) {
		t.Fatal("recipient copied to history")
	}
	runtime.journal = journal
	testkit.Must(t, check(now.Add(6*time.Minute), true))
	if attempts != 2 {
		t.Fatal("duplicate delivery after restart")
	}
	testkit.Must(t, check(now.Add(7*time.Minute), false))
	if len(runtime.journal.Recent) != 1 || len(runtime.journal.Open) > 0 {
		t.Fatal("incident not closed")
	}
	testkit.Must(t, check(now.Add(8*time.Minute), true))
	if attempts != 3 {
		t.Fatal("new incident suppressed")
	}
}

func TestMonitorScale(t *testing.T) {
	if os.Getenv("TEST_PERFORMANCE") != "1" {
		t.Skip("set TEST_PERFORMANCE=1")
	}
	now := time.Now().UTC()
	tenants := map[string]*Tenant{}
	for i := range 1000 {
		s := job.State{Monitor: plan.BackupMonitor{GapMinutes: 1440}, MonitorSince: now.Add(-48 * time.Hour)}
		for n := range 100 {
			s.Points = append(s.Points, storage.Point{Time: now.Add(-time.Duration(n+i%48) * time.Hour)})
		}
		tenants[fmt.Sprintf("site%d", i)] = &Tenant{state: s}
	}
	start := time.Now()
	v := monitorJobs(tenants, nil, now)
	if len(v.Rows) != 1000 || v.Critical != 496 {
		t.Fatalf("jobs %d, critical %d", len(v.Rows), v.Critical)
	}
	t.Logf("1,000 monitors over 100,000 points in %v", time.Since(start))
}

func TestMonitorReceiptCrashAndWriteFailure(t *testing.T) {
	now := time.Now().UTC()
	m := monitorService{config: monitor.Delivery{Revision: system.Token(), Email: "ops@example.invalid", Frequency: "immediate", Changed: now}}
	look := func(at time.Time) monitor.View {
		return monitor.View{Checked: at, Active: map[string]monitor.Incident{"test": {Reason: "running", Since: now}}}
	}
	sent := 0
	dir := t.TempDir()
	// A full disk is when alerts matter most. The running service sends each
	// one once and saves its history as soon as it can.
	full := filepath.Join(dir, "missing", "state")
	send := func(context.Context, string, monitor.Notice) error { sent++; return nil }
	for range 3 {
		if m.evaluate(t.Context(), look(now), full, send) == nil || !m.writeFailed || sent != 1 || m.journal.Last.Status != "Accepted" {
			t.Fatal("alerts on a full disk", sent, m.journal.Last)
		}
	}
	testkit.Must(t, os.Mkdir(filepath.Dir(full), 0700))
	testkit.Must(t, m.evaluate(t.Context(), look(now), full, send))
	saved, err := os.ReadFile(full)
	testkit.Must(t, err)
	var history monitor.Journal
	testkit.Must(t, json.Unmarshal(saved, &history))
	if m.writeFailed || sent != 1 || history.Last.Status != "Accepted" || len(history.Open) != 1 {
		t.Fatal("the history was not saved later", sent, history)
	}
	// A mail service that refuses is tried again after five minutes, also then.
	m = monitorService{config: m.config}
	refused := func(context.Context, string, monitor.Notice) error { sent++; return errors.New("spool is full") }
	gone := filepath.Join(dir, "gone", "state")
	for _, wait := range []time.Duration{0, time.Minute, 5 * time.Minute} {
		_ = m.evaluate(t.Context(), look(now.Add(wait)), gone, refused)
	}
	if sent != 3 {
		t.Fatal("a refused message on a full disk", sent)
	}
	m, sent = monitorService{config: m.config}, 0
	ctx, cancel := context.WithCancel(t.Context())
	send = func(context.Context, string, monitor.Notice) error { sent++; cancel(); return context.Canceled }
	file := filepath.Join(dir, "state")
	if !errors.Is(m.evaluate(ctx, look(now), file, send), context.Canceled) || sent != 1 || m.journal.Last.Status != "Unconfirmed" {
		t.Fatal("lost ambiguous receipt")
	}
	var restored monitor.Journal
	b, err := os.ReadFile(file)
	testkit.Must(t, err)
	testkit.Must(t, json.Unmarshal(b, &restored))
	restarted := monitorService{config: m.config, journal: restored}
	testkit.Must(t, restarted.evaluate(t.Context(), look(now), file, send))
	if sent != 1 {
		t.Fatal("replayed unconfirmed mail")
	}
}
