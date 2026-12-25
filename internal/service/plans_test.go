package service

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestPlanScheduleIsolation(t *testing.T) {
	r := storage.Repository{Work: t.TempDir()}
	tenant, err := openTenant(r)
	testkit.Must(t, err)
	now := time.Date(2026, 12, 24, 1, 30, 0, 0, time.UTC)
	req := func(q Request) error { return tenant.request(q, 0, "Administrator", now) }
	makePlan := func(name string) plan.BackupPlan {
		return plan.BackupPlan{Name: name, Scope: plan.CaptureScope{Parts: []string{"mysql"}}, Times: []plan.Trigger{{At: "01:30", Last: "2099"}, {At: "00:30", Calendar: plan.Calendar{EveryHours: 1}}, {At: "15:00"}}}
	}
	p := makePlan("SQL")
	if tenant.request(Request{Action: "savePlan", Plan: &p}, 1050, "Account", now) != refuse.Denied {
		t.Fatal("user could change jobs")
	}
	testkit.Must(t, req(Request{Action: "savePlan", Plan: &p}))
	if req(Request{Action: "savePlan", Plan: &p}) != refuse.Invalid {
		t.Fatal("duplicate name allowed")
	}
	a := tenant.view().Plans[0]
	if !system.Digest.MatchString(a.ID) || a.Times[0].Last != "" {
		t.Fatal("accepted forged schedule history")
	}
	p = makePlan("Weekly")
	testkit.Must(t, req(Request{Action: "savePlan", Plan: &p}))
	b := tenant.view().Plans[1]
	if tenant.request(Request{Action: "backup", PlanID: a.ID}, 1050, "Account", now) != refuse.Denied {
		t.Fatal("non-admin selected an internal job")
	}
	tick := Request{Action: "scheduled"}
	testkit.Must(t, req(tick))
	if tenant.view().Jobs[0].PlanID != a.ID || tenant.view().Plans[0].Times[1].Last == "" {
		t.Fatal("matching schedules did not coalesce")
	}
	if req(Request{Action: "removePlan", PlanID: a.ID}) != refuse.Busy {
		t.Fatal("removed a queued plan")
	}
	if req(tick) != refuse.Busy || tenant.view().Plans[1].Times[0].Last != "" {
		t.Fatal("busy queue consumed another schedule")
	}
	cancel := func() { testkit.Must(t, req(Request{Action: "cancel", ID: tenant.view().Jobs[0].ID})) }
	cancel()
	tenant, err = openTenant(r)
	testkit.Must(t, err)
	testkit.Must(t, req(tick))
	if tenant.view().Jobs[0].PlanID != b.ID {
		t.Fatal("overlapping job lost after restart")
	}
	cancel()
	a.Name = "Nightly"
	slices.Reverse(a.Times)
	testkit.Must(t, req(Request{Action: "savePlan", PlanID: a.ID, Plan: &a}))
	testkit.Must(t, req(tick))
	if active(tenant.view()) {
		t.Fatal("editing replayed a completed time slot")
	}
	b.Disabled = true
	testkit.Must(t, req(Request{Action: "savePlan", PlanID: b.ID, Plan: &b}))
	if req(Request{Action: "backup", PlanID: b.ID}) != refuse.Invalid {
		t.Fatal("ran paused job")
	}
	now = now.Add(14 * time.Hour)
	testkit.Must(t, req(tick))
	if tenant.view().Jobs[0].PlanID != a.ID {
		t.Fatal("second schedule did not run")
	}
	cancel()
	testkit.Must(t, req(tick))
	if active(tenant.view()) {
		t.Fatal("disabled job scheduled")
	}
	testkit.Must(t, req(Request{Action: "removePlan", PlanID: a.ID}))
	if req(Request{Action: "backup", PlanID: a.ID}) != refuse.Missing {
		t.Fatal("unknown job fell back to a full capture")
	}
}

func TestPartialCaptureRoundTrip(t *testing.T) {
	bin := os.Getenv("TEST_RESTIC")
	if bin == "" {
		t.Skip("requires restic")
	}
	root := t.TempDir()
	src := filepath.Join(root, "staging")
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "sample"}, ID: system.Token(), Repo: filepath.Join(root, "repo")}, Work: root, Restic: bin, Key: filepath.Join(root, "key")}
	testkit.Must(t, os.WriteFile(r.Key, []byte(system.Token()), 0600))
	ctx := t.Context()
	testkit.Must(t, r.Run(ctx, root, nil, "init"))
	for _, file := range []string{"homedir/public_html/index.php", "homedir/public_html/cache/temp", "homedir/public_html/dir/private.log", "homedir/hidden", "homedir/mail/user/inbox", "mysql/shop.sql", "cron/example", "cp/user"} {
		name := filepath.Join(src, file)
		testkit.Must(t, os.MkdirAll(filepath.Dir(name), 0700))
		testkit.Must(t, os.WriteFile(name, []byte(file), 0600))
	}
	testkit.Must(t, r.Backup(ctx, src))
	full, err := r.Snapshots(ctx)
	testkit.Must(t, err)
	if len(full) != 1 || !full[0].Account || full[0].Partial {
		t.Fatal("legacy full backup not recognised")
	}
	scoped := plan.BackupPlan{ID: system.Token(), Scope: plan.CaptureScope{Parts: []string{"home"}, Include: []string{"public_html"}, Exclude: []string{"public_html/cache", "**/*.log"}}}
	testkit.Must(t, r.StorePlan(ctx, src, "account", scoped))
	pts, err := r.Snapshots(ctx)
	testkit.Must(t, err)
	current := pts[0]
	if !current.Partial || current.Account || current.PlanID != scoped.ID || current.Files != 1 {
		t.Fatalf("bad scope %+v", current)
	}
	if _, err = r.RestoreTree(ctx, current.ID, "cpmove-sample", true); err == nil {
		t.Fatal("partial accepted by full account restore")
	}
	recovered, err := r.Recover(ctx, current.ID)
	testkit.Must(t, err)
	assertContent(t, filepath.Join(recovered, "homedir/public_html/index.php"), "homedir/public_html/index.php")
	for _, file := range []string{"homedir/public_html/cache", "homedir/public_html/dir/private.log", "homedir/hidden", "homedir/mail", "mysql", "cp", "cron"} {
		if _, err = os.Stat(filepath.Join(recovered, file)); !os.IsNotExist(err) {
			t.Fatalf("unexpected file %s", file)
		}
	}
	// Changing the components of an existing job must not make its old
	// snapshots eligible for expiry in the newly selected data set.
	sql := plan.BackupPlan{ID: scoped.ID, Scope: plan.CaptureScope{Parts: []string{"mysql"}}, Retention: plan.Retention{Last: 2}}
	if _, err := storage.Sources(sql.Scope, src); err != plan.DatabaseUnavailable {
		t.Fatal("unresolved database selection accepted")
	}
	sql.Scope.OwnedDumps = map[plan.DatabaseEngine]*plan.DatabaseFilter{plan.MySQLEngine: {Mode: "all", Selected: []string{"shop"}}}
	for i := 0; i < 3; i++ {
		testkit.Must(t, r.StorePlan(ctx, src, "account", sql))
	}
	pts, err = job.RetainPlan(ctx, r, job.State{}, sql)
	testkit.Must(t, err)
	if len(pts) != 4 || !storage.HasPoint(pts, full[0].ID) || !storage.HasPoint(pts, current.ID) {
		t.Fatal("cross-scope expiry")
	}
	other, err := r.Recover(ctx, pts[0].ID)
	testkit.Must(t, err)
	assertContent(t, filepath.Join(other, "mysql/shop.sql"), "mysql/shop.sql")
	if _, err := os.Stat(filepath.Join(other, "homedir")); !os.IsNotExist(err) {
		t.Fatal("home in database backup")
	}
	if err = r.StorePlan(ctx, src, "account", plan.BackupPlan{ID: system.Token(), Scope: plan.CaptureScope{Parts: []string{"ssl"}}}); err == nil {
		t.Fatal("missing component silently accepted")
	}
	pts, err = job.Retain(ctx, r, job.State{Retention: plan.Retention{Last: 2}})
	testkit.Must(t, err)
	if len(pts) != 4 {
		t.Fatal("default expiry removed named recovery points")
	}
}
func TestPartialDoesNotMaskMissingFullBackup(t *testing.T) {
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "sample"}}}
	partial := storage.Point{ID: system.Token(), Partial: true, Parts: []string{"mysql"}}
	full := storage.Point{ID: system.Token(), Account: true}
	tenant := &Tenant{repo: r, state: job.State{Points: []storage.Point{partial}}}
	svc := Service{tenants: map[string]*Tenant{"sample": tenant}}
	overview := func() Overview {
		result, err := svc.dispatch(t.Context(), Request{Action: "list"}, 0)
		testkit.Must(t, err)
		return result.Accounts[0]
	}
	if o := overview(); o.Full != nil || o.Latest.ID != partial.ID {
		t.Fatal("partial presented as full")
	}
	tenant.state.Points = append(tenant.state.Points, full)
	if o := overview(); o.Full.ID != full.ID || o.Latest.ID != partial.ID {
		t.Fatal("wrong full backup selection")
	}
	if partial.Comparable(full) {
		t.Fatal("incompatible points allowed")
	}
}
