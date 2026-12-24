package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestPlanScheduleIsolation(t *testing.T) {
	r := Repository{Work: t.TempDir()}
	tenant, err := openTenant(r)
	must(t, err)
	now := time.Date(2026, 12, 24, 1, 30, 0, 0, time.UTC)
	req := func(q Request) error { return tenant.request(q, 0, "Administrator", now) }
	makePlan := func(name string) BackupPlan {
		return BackupPlan{Name: name, Scope: CaptureScope{Parts: []string{"mysql"}}, Times: []Trigger{{At: "01:30", Last: "2099"}, {At: "00:30", Calendar: Calendar{EveryHours: 1}}, {At: "15:00"}}}
	}
	p := makePlan("SQL")
	if tenant.request(Request{Action: "savePlan", Plan: &p}, 1050, "Account", now) != denied {
		t.Fatal("user could change jobs")
	}
	must(t, req(Request{Action: "savePlan", Plan: &p}))
	if req(Request{Action: "savePlan", Plan: &p}) != invalid {
		t.Fatal("duplicate name allowed")
	}
	a := tenant.view().Plans[0]
	if !digest.MatchString(a.ID) || a.Times[0].Last != "" {
		t.Fatal("accepted forged schedule history")
	}
	p = makePlan("Weekly")
	must(t, req(Request{Action: "savePlan", Plan: &p}))
	b := tenant.view().Plans[1]
	if tenant.request(Request{Action: "backup", PlanID: a.ID}, 1050, "Account", now) != denied {
		t.Fatal("non-admin selected an internal job")
	}
	tick := Request{Action: "scheduled"}
	must(t, req(tick))
	if tenant.view().Jobs[0].PlanID != a.ID || tenant.view().Plans[0].Times[1].Last == "" {
		t.Fatal("matching schedules did not coalesce")
	}
	if req(Request{Action: "removePlan", PlanID: a.ID}) != busy {
		t.Fatal("removed a queued plan")
	}
	if req(tick) != busy || tenant.view().Plans[1].Times[0].Last != "" {
		t.Fatal("busy queue consumed another schedule")
	}
	cancel := func() { must(t, req(Request{Action: "cancel", ID: tenant.view().Jobs[0].ID})) }
	cancel()
	tenant, err = openTenant(r)
	must(t, err)
	must(t, req(tick))
	if tenant.view().Jobs[0].PlanID != b.ID {
		t.Fatal("overlapping job lost after restart")
	}
	cancel()
	a.Name = "Nightly"
	slices.Reverse(a.Times)
	must(t, req(Request{Action: "savePlan", PlanID: a.ID, Plan: &a}))
	must(t, req(tick))
	if tenant.view().active() {
		t.Fatal("editing replayed a completed time slot")
	}
	b.Disabled = true
	must(t, req(Request{Action: "savePlan", PlanID: b.ID, Plan: &b}))
	if req(Request{Action: "backup", PlanID: b.ID}) != invalid {
		t.Fatal("ran paused job")
	}
	now = now.Add(14 * time.Hour)
	must(t, req(tick))
	if tenant.view().Jobs[0].PlanID != a.ID {
		t.Fatal("second schedule did not run")
	}
	cancel()
	must(t, req(tick))
	if tenant.view().active() {
		t.Fatal("disabled job scheduled")
	}
	must(t, req(Request{Action: "removePlan", PlanID: a.ID}))
	if req(Request{Action: "backup", PlanID: a.ID}) != missing {
		t.Fatal("unknown job fell back to a full capture")
	}
}

func TestPlanInputValidation(t *testing.T) {
	for _, scope := range []CaptureScope{
		{}, {Parts: []string{"unrecognised"}}, {Parts: []string{"account", "dns"}},
		{Parts: []string{"directory"}}, {Parts: []string{"home"}, Include: []string{"../outside"}},
		{Parts: []string{"home"}, Include: []string{"mail/example.org"}},
		{Parts: []string{"home"}, Exclude: []string{"[bad"}}, {Parts: []string{"home"}, Exclude: []string{"/tmp"}},
		{Parts: []string{"mysql"}, Exclude: []string{"secret"}}, {Parts: []string{"home"}, Include: []string{"*"}},
	} {
		if scope.valid(false) {
			t.Errorf("accepted scope %+v", scope)
		}
	}
	for _, triggers := range [][]Trigger{{{At: "1:10"}}, {{At: "01:10", Calendar: Calendar{Zone: "Nonsense/Here"}}}, {{At: "12:00"}, {At: "12:00"}}} {
		_, err := (State{}).changePlan(Request{Plan: &BackupPlan{Name: "test", Scope: CaptureScope{Parts: []string{"home"}}, Times: triggers}}, false)
		if err != invalid {
			t.Fatal("invalid trigger accepted")
		}
	}
	dir := t.TempDir()
	must(t, os.Mkdir(filepath.Join(dir, "homedir"), 0700))
	must(t, os.Symlink(t.TempDir(), filepath.Join(dir, "homedir/link")))
	for _, name := range []string{"link", "link/file"} {
		_, err := (CaptureScope{Parts: []string{"home"}, Include: []string{name}}).sources(dir)
		if !errors.Is(err, denied) {
			t.Fatalf("symlink traversal accepted: %v", err)
		}
	}
}

func TestPartialCaptureRoundTrip(t *testing.T) {
	bin := os.Getenv("TEST_RESTIC")
	if bin == "" {
		t.Skip("requires restic")
	}
	root := t.TempDir()
	src := filepath.Join(root, "staging")
	r := Repository{Account: Account{Identity: Identity{Name: "sample"}, ID: token(), Repo: filepath.Join(root, "repo")}, Work: root, Restic: bin, Key: filepath.Join(root, "key")}
	must(t, os.WriteFile(r.Key, []byte(token()), 0600))
	ctx := t.Context()
	must(t, r.run(ctx, root, nil, "init"))
	for _, file := range []string{"homedir/public_html/index.php", "homedir/public_html/cache/temp", "homedir/public_html/dir/private.log", "homedir/hidden", "homedir/mail/user/inbox", "mysql/shop.sql", "cron/example", "cp/user"} {
		name := filepath.Join(src, file)
		must(t, os.MkdirAll(filepath.Dir(name), 0700))
		must(t, os.WriteFile(name, []byte(file), 0600))
	}
	must(t, r.backup(ctx, src))
	full, err := r.snapshots(ctx)
	must(t, err)
	if len(full) != 1 || !full[0].Account || full[0].Partial {
		t.Fatal("legacy full backup not recognised")
	}
	scoped := BackupPlan{ID: token(), Scope: CaptureScope{Parts: []string{"home"}, Include: []string{"public_html"}, Exclude: []string{"public_html/cache", "**/*.log"}}}
	must(t, r.storePlan(ctx, src, "account", scoped))
	pts, err := r.snapshots(ctx)
	must(t, err)
	current := pts[0]
	if !current.Partial || current.Account || current.PlanID != scoped.ID || current.Files != 1 {
		t.Fatalf("bad scope %+v", current)
	}
	if _, err = r.restoreTree(ctx, current.ID, "cpmove-sample", true); err == nil {
		t.Fatal("partial accepted by full account restore")
	}
	recovered, err := r.recover(ctx, current.ID)
	must(t, err)
	assertContent(t, filepath.Join(recovered, "homedir/public_html/index.php"), "homedir/public_html/index.php")
	for _, file := range []string{"homedir/public_html/cache", "homedir/public_html/dir/private.log", "homedir/hidden", "homedir/mail", "mysql", "cp", "cron"} {
		if _, err = os.Stat(filepath.Join(recovered, file)); !os.IsNotExist(err) {
			t.Fatalf("unexpected file %s", file)
		}
	}
	// Changing the components of an existing job must not make its old
	// snapshots eligible for expiry in the newly selected data set.
	sql := BackupPlan{ID: scoped.ID, Scope: CaptureScope{Parts: []string{"mysql"}}, Retention: Retention{Last: 2}}
	if _, err := sql.Scope.sources(src); err != databaseUnavailable {
		t.Fatal("unresolved database selection accepted")
	}
	sql.Scope.ownedDumps = map[databaseEngine]*DatabaseFilter{mysqlEngine: {Mode: "all", selected: []string{"shop"}}}
	for i := 0; i < 3; i++ {
		must(t, r.storePlan(ctx, src, "account", sql))
	}
	pts, err = r.retainPlan(ctx, State{}, sql)
	must(t, err)
	if len(pts) != 4 || !hasPoint(pts, full[0].ID) || !hasPoint(pts, current.ID) {
		t.Fatal("cross-scope expiry")
	}
	other, err := r.recover(ctx, pts[0].ID)
	must(t, err)
	assertContent(t, filepath.Join(other, "mysql/shop.sql"), "mysql/shop.sql")
	if _, err := os.Stat(filepath.Join(other, "homedir")); !os.IsNotExist(err) {
		t.Fatal("home in database backup")
	}
	if err = r.storePlan(ctx, src, "account", BackupPlan{ID: token(), Scope: CaptureScope{Parts: []string{"ssl"}}}); err == nil {
		t.Fatal("missing component silently accepted")
	}
	pts, err = r.retain(ctx, State{Retention: Retention{Last: 2}})
	must(t, err)
	if len(pts) != 4 {
		t.Fatal("default expiry removed named recovery points")
	}
}

func TestSlowJobDoesNotStarveOtherSchedules(t *testing.T) {
	hourly := Calendar{EveryHours: 1}
	now := time.Date(2026, 1, 1, 5, 0, 0, 0, time.UTC)
	s := State{Calendar: hourly, Schedule: "00:00", Plans: []BackupPlan{
		{ID: token(), Times: []Trigger{{At: "00:00", Calendar: hourly}}},
		{ID: token(), Times: []Trigger{{At: "00:00", Calendar: hourly}}},
	}}
	for _, want := range []string{"", s.Plans[0].ID, s.Plans[1].ID, ""} {
		id, ok := s.due(now)
		if !ok || id != want {
			t.Fatal("long-running job displaced another due schedule")
		}
		now = now.Add(90 * time.Minute)
	}
}
func TestPartialDoesNotMaskMissingFullBackup(t *testing.T) {
	r := Repository{Account: Account{Identity: Identity{Name: "sample"}}}
	partial := Point{ID: token(), Partial: true, Parts: []string{"mysql"}}
	full := Point{ID: token(), Account: true}
	tenant := &Tenant{repo: r, state: State{Points: []Point{partial}}}
	svc := Service{tenants: map[string]*Tenant{"sample": tenant}}
	overview := func() Overview {
		result, err := svc.dispatch(t.Context(), Request{Action: "list"}, 0)
		must(t, err)
		return result.Accounts[0]
	}
	if o := overview(); o.Full != nil || o.Latest.ID != partial.ID {
		t.Fatal("partial presented as full")
	}
	tenant.state.Points = append(tenant.state.Points, full)
	if o := overview(); o.Full.ID != full.ID || o.Latest.ID != partial.ID {
		t.Fatal("wrong full backup selection")
	}
	if partial.comparable(full) {
		t.Fatal("incompatible points allowed")
	}
}
