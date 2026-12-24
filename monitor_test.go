package main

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
)

func TestMonitorPolicy(t *testing.T) {
	for _, bad := range []backupMonitor{{GapMinutes: -1}, {RunMinutes: -1}, {WaitMinutes: -1}, {LimitMinutes: -1}, {LimitMinutes: 60, RunMinutes: 60}, {GapMinutes: maxMonitorMinutes + 1}, {RunMinutes: 720}} {
		if bad.valid() {
			t.Fatal("invalid limit accepted", bad)
		}
	}
	now := time.Now().UTC()
	m := backupMonitor{GapMinutes: 2880, RunMinutes: 1440, WaitMinutes: 45, LimitMinutes: 2160}
	p := BackupPlan{Name: "Daily", Monitor: m, MonitorSince: now.Add(-time.Hour), Scope: CaptureScope{Parts: []string{"account"}}}
	s, err := (State{}).changePlan(Request{Plan: &p}, false)
	must(t, err)
	saved := s.Plans[0]
	if saved.Monitor != m || saved.MonitorSince.Before(now) {
		t.Fatal("trusted client baseline or lost monitor")
	}
	s, err = s.changePlan(Request{Plan: &saved, PlanID: saved.ID}, false)
	must(t, err)
	if s.Plans[0].MonitorSince != saved.MonitorSince {
		t.Fatal("harmless edit reset monitoring")
	}
	s.Monitor = m
	v := portable(s)
	must(t, v.validate(Account{}))
	if !v.Plans[0].MonitorSince.IsZero() {
		t.Fatal("live baseline in vault")
	}
	resumed := v.resume(now, nil, token())
	if resumed.Monitor != m || resumed.Plans[0].Monitor != m || resumed.MonitorSince != now || resumed.Plans[0].MonitorSince != now {
		t.Fatal("monitor import")
	}
	v.Monitor.LimitMinutes = 1
	if v.validate(Account{}) == nil {
		t.Fatal("invalid timeout imported")
	}
	for _, action := range []string{"monitoring", "saveMonitorDelivery"} {
		if _, err := new(Service).dispatch(t.Context(), Request{Action: action}, 1042); err != denied {
			t.Fatal("user saw monitor data")
		}
	}
	tenant, err := openTenant(Repository{Work: t.TempDir()})
	must(t, err)
	must(t, tenant.request(Request{Action: "policy", Monitor: m}, 0, "Administrator", now))
	must(t, tenant.request(Request{Action: "backup"}, 0, "Administrator", now))
	if tenant.view().Jobs[0].LimitMinutes != 2160 {
		t.Fatal("default job limit missing")
	}
}

func TestMonitorCoverage(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	due := now.Add(-24 * time.Hour)
	p := BackupPlan{Name: "Nightly", ID: token(), MonitorSince: due, Monitor: backupMonitor{GapMinutes: 1440, RunMinutes: 90}}
	q := BackupPlan{Name: "Other", ID: token(), MonitorSince: due, Monitor: backupMonitor{WaitMinutes: 15}}
	tenant := &Tenant{state: State{Plans: []BackupPlan{p, q}, Jobs: []Job{
		{ID: token(), Action: "scheduled", PlanID: p.ID, State: "Running", Started: now.Add(-90 * time.Minute)},
		{ID: token(), Action: "backup", PlanID: q.ID, State: "Queued", Created: now.Add(-15 * time.Minute), Paused: true},
		{ID: token(), Action: "backup", PlanID: p.ID, State: "Failed", Finished: now},
	}, Points: []Point{
		{PlanID: q.ID, Time: now}, {Time: now}, {PlanID: p.ID, Time: now, Archive: &archiveInfo{}}, {PlanID: p.ID, Time: now.Add(time.Hour)},
	}}}
	inspect := func(at time.Time) monitorView { return monitorJobs(map[string]*Tenant{"alice": tenant}, nil, at) }
	if inspect(now.Add(-time.Nanosecond)).Critical != 0 {
		t.Fatal("premature alert")
	}
	got := inspect(now)
	if got.Critical != 2 || len(got.active) != 3 || !slices.Equal(got.Rows[0].Alerts, []string{"missing", "running"}) || got.Rows[1].Status != "Paused" {
		t.Fatal(got)
	}
	tenant.state.Points = append(tenant.state.Points, Point{PlanID: p.ID, Time: now, Partial: true})
	tenant.state.Jobs = nil
	if inspect(now).Critical != 0 {
		t.Fatal("valid matching partial point ignored")
	}
	tenant.state.Monitor = backupMonitor{GapMinutes: 1}
	tenant.state.MonitorSince = due
	tenant.state.Points = []Point{{Partial: true, Time: now}, {PlanID: q.ID, Time: now}}
	tenant.state.Plans[0].Disabled = true
	if got = inspect(now); got.Critical != 1 || got.Rows[0].Name != "Default backup" {
		t.Fatal("unrelated or partial point reset default clock")
	}
	tenant.repo.Held = &recoveryHold{}
	if len(inspect(now).Rows) > 0 {
		t.Fatal("monitoring held account")
	}
}

func TestMonitorGroupMembers(t *testing.T) {
	now := time.Now().UTC()
	id := token()
	g := GroupJob{Plan: BackupPlan{ID: token(), Name: "Fleet", Monitor: backupMonitor{GapMinutes: 60}, MonitorSince: now}}
	tenants := map[string]*Tenant{"alice": {repo: Repository{Account: Account{ID: id}}}}
	preview := groupPreview{Members: []groupMember{{Name: "alice"}, {Name: "bob"}}}
	g.Report = &GroupReport{Members: monitorMembers(g, tenants, preview, now)}
	g.Report.Members = monitorMembers(g, tenants, preview, now.Add(time.Hour))
	tenants["alice"].state.Points = []Point{{PlanID: g.Plan.ID, Time: now.Add(50 * time.Minute)}}
	view := func() monitorView { return monitorJobs(tenants, []GroupJob{g}, now.Add(time.Hour)) }
	if v := view(); v.Critical != 1 || v.Rows[0].Account != "bob" {
		t.Fatal(v)
	}
	tenants["alice"].repo.ID = token()
	if view().Critical != 2 {
		t.Fatal("replacement account hid missing backup")
	}
	g.Plan.Disabled = true
	if len(view().Rows) != 0 {
		t.Fatal("monitored paused shared job")
	}
}

func TestMonitorDelivery(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	cfg := monitorDelivery{Revision: token(), Changed: now.Add(-time.Hour), Email: "operator@example.invalid", Frequency: "immediate"}
	runtime := monitorService{config: cfg}
	file := filepath.Join(t.TempDir(), "state")
	incident := monitorIncident{Reason: "waiting", Since: now, Account: "alice", Name: "Private"}
	var attempts int
	send := func(_ context.Context, to string, n monitorNotice) error {
		attempts++
		if to != cfg.Email || n.Waiting != 1 || n.count() != 1 {
			t.Fatal("incorrect summary")
		}
		if attempts == 1 {
			return errors.New("failed local handoff")
		}
		return nil
	}
	check := func(at time.Time, active bool) error {
		v := monitorView{Checked: at, active: map[string]monitorIncident{}}
		if active {
			v.active["wait"] = incident
		}
		return runtime.evaluate(t.Context(), v, file, send)
	}
	if check(now, true) == nil || runtime.journal.Last.Status != "Failed" {
		t.Fatal("failure hidden")
	}
	must(t, check(now.Add(time.Minute), true))
	if attempts != 1 {
		t.Fatal("no backoff")
	}
	must(t, check(now.Add(5*time.Minute), true))
	if runtime.journal.Last.Status != "Accepted" || attempts != 2 {
		t.Fatal("no retry")
	}
	data, err := os.ReadFile(file)
	must(t, err)
	var journal monitorJournal
	must(t, json.Unmarshal(data, &journal))
	if strings.Contains(string(data), cfg.Email) {
		t.Fatal("recipient copied to history")
	}
	runtime.journal = journal
	must(t, check(now.Add(6*time.Minute), true))
	if attempts != 2 {
		t.Fatal("duplicate delivery after restart")
	}
	must(t, check(now.Add(7*time.Minute), false))
	if len(runtime.journal.Recent) != 1 || len(runtime.journal.Open) > 0 {
		t.Fatal("incident not closed")
	}
	must(t, check(now.Add(8*time.Minute), true))
	if attempts != 3 {
		t.Fatal("new incident suppressed")
	}
}

func TestMonitorDaily(t *testing.T) {
	at := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	d := monitorDelivery{Revision: token(), Changed: at.Add(-time.Hour), Frequency: "daily", Email: "operator@example.invalid", HourUTC: 9}
	j := monitorJournal{}
	j, n := j.reserve(d, at)
	if n.count() != 0 {
		t.Fatal("empty daily message")
	}
	j.Open = map[string]monitorIncident{"job": {Reason: "missing", Since: at.Add(time.Minute)}}
	j, n = j.reserve(d, at.Add(2*time.Minute))
	if n.count() != 0 {
		t.Fatal("an empty digest did not consume its slot")
	}
	j, n = j.reserve(d, at.Add(24*time.Hour))
	if n.Missing != 1 {
		t.Fatal("daily digest missed")
	}
	j, n = j.reserve(d, at.Add(25*time.Hour))
	if n.count() != 0 {
		t.Fatal("duplicate digest")
	}
	j, _ = j.reconcile(monitorView{Checked: at.Add(26 * time.Hour), active: map[string]monitorIncident{}})
	_, n = j.reserve(d, at.Add(48*time.Hour))
	if n.Cleared != 1 || n.count() != 0 {
		t.Fatal("missing recovery summary")
	}
}

func TestMonitorScale(t *testing.T) {
	if os.Getenv("TEST_PERFORMANCE") != "1" {
		t.Skip("set TEST_PERFORMANCE=1")
	}
	now := time.Now().UTC()
	tenants := map[string]*Tenant{}
	for i := range 1000 {
		s := State{Monitor: backupMonitor{GapMinutes: 1440}, MonitorSince: now.Add(-48 * time.Hour)}
		for n := range 100 {
			s.Points = append(s.Points, Point{Time: now.Add(-time.Duration(n+i%48) * time.Hour)})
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
	m := monitorService{config: monitorDelivery{Revision: token(), Email: "ops@example.invalid", Frequency: "immediate", Changed: now}}
	view := monitorView{Checked: now, active: map[string]monitorIncident{"test": {Reason: "running", Since: now}}}
	writes := 0
	ctx, cancel := context.WithCancel(t.Context())
	send := func(context.Context, string, monitorNotice) error { writes++; cancel(); return context.Canceled }
	dir := t.TempDir()
	if m.evaluate(ctx, view, filepath.Join(dir, "missing", "state"), send) == nil || !m.writeFailed || writes > 0 {
		t.Fatal("sent mail without recording the reservation")
	}
	file := filepath.Join(dir, "state")
	if !errors.Is(m.evaluate(ctx, view, file, send), context.Canceled) || writes != 1 || m.journal.Last.Status != "Unconfirmed" {
		t.Fatal("lost ambiguous receipt")
	}
	var restored monitorJournal
	b, err := os.ReadFile(file)
	must(t, err)
	must(t, json.Unmarshal(b, &restored))
	restarted := monitorService{config: m.config, journal: restored}
	must(t, restarted.evaluate(t.Context(), view, file, send))
	if writes != 1 {
		t.Fatal("replayed unconfirmed mail")
	}
}

func TestMonitorDayBoundaryAndHistoryLimit(t *testing.T) {
	now := time.Date(2026, 12, 24, 17, 0, 0, 0, time.UTC)
	cfg := monitorDelivery{Revision: token(), Changed: now.Add(-time.Hour), Frequency: "daily", Email: "ops@example.invalid", HourUTC: 17}
	j := monitorJournal{Open: map[string]monitorIncident{}}
	for n := range 137 {
		j.Open[fmt.Sprint(n)] = monitorIncident{Reason: "missing", Since: now.Add(-time.Minute)}
	}
	j, first := j.reserve(cfg, now.Add(-time.Second))
	if first.count() != 0 {
		t.Fatal("early digest")
	}
	j, _ = j.reconcile(monitorView{Checked: now, active: map[string]monitorIncident{}})
	if len(j.Recent) != monitorHistoryLimit {
		t.Fatal("history limit lost")
	}
	j, n := j.reserve(cfg, now.Add(time.Hour))
	if n.Cleared != 137 || n.count() != 0 {
		t.Fatal("summary truncated to recent history", n)
	}
	_, n = j.reserve(cfg, now.Add(8*time.Hour))
	if n.Cleared != 0 || n.count() != 0 {
		t.Fatal("digest replayed after UTC midnight")
	}
	for _, invalid := range []monitorDelivery{{Frequency: "daily"}, {Frequency: "immediate", Email: "malformed"}, {HourUTC: 24}, {HourUTC: -1}, {Frequency: "unsupported", Email: "ops@example.invalid"}} {
		if invalid.valid() {
			t.Fatal("invalid notification configuration accepted")
		}
	}
}
