package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/groups"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/recovery"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func sampleGroup() groups.GroupJob {
	return groups.GroupJob{Plan: plan.BackupPlan{Name: "Shop sites", Scope: plan.CaptureScope{Parts: []string{"home"}}, Times: []plan.Trigger{{At: "00:00"}}}, Filter: groups.GroupFilter{Status: "active", Rows: [][]groups.AccountRule{
		{{Field: "owner", Values: []string{"partner"}}, {Field: "tag", Values: []string{"gold"}}},
		{{Field: "package", Values: []string{"starter"}, Exclude: true}},
	}}}
}

func TestGroupFilters(t *testing.T) {
	m := groups.Member{Name: "alice", Details: account.Details{Owner: "partner", Package: "shop", Domain: "Shop.Example.test"}, Tags: []string{"vip"}}
	g := sampleGroup()
	testkit.Must(t, g.Filter.Prepare())
	noUsage := func() groups.AccountUsage { t.Fatal("unneeded quota request"); return groups.AccountUsage{} }
	check := func(want bool, issue error) {
		t.Helper()
		got, err := g.Filter.Matches(m, noUsage)
		if got != want || err != issue {
			t.Fatalf("match %v %v", got, err)
		}
	}
	check(true, nil)
	m.Owner = "other"
	check(false, nil)
	m.Tags = []string{"gold"}
	check(true, nil)
	m.Package = "starter"
	check(false, nil)
	m.Package = ""
	check(false, groups.MissingAttribute)
	m.Package = "shop"
	m.Suspended = true
	check(false, nil)
	g.Filter.Status = "suspended"
	check(true, nil)
	m.Suspended = false
	check(false, nil)
	g.Filter.Status = "any"
	for _, tc := range []struct {
		field, value string
		want         bool
	}{
		{"account", "alice", true}, {"owner", "other", true}, {"package", "sho", false}, {"domain", "shop.example.test", true}, {"regex", "^a[l-p]ice$", true}, {"range", "a-c", true}, {"tag", "gold", true}, {"range", "b-z", false},
	} {
		for _, exclude := range []bool{false, true} {
			g.Filter.Rows = [][]groups.AccountRule{{{Field: tc.field, Values: []string{tc.value}, Exclude: exclude}}}
			testkit.Must(t, g.Filter.Prepare())
			check(tc.want != exclude, nil)
		}
	}
	for _, field := range []string{"disk", "inodes"} {
		for _, exclude := range []bool{false, true} {
			f := groups.GroupFilter{Status: "active", Rows: [][]groups.AccountRule{{{Field: field, Values: []string{"10"}, Exclude: exclude}}}}
			testkit.Must(t, f.Prepare())
			for _, n := range []int64{-1, 0, 9, 10, 11} {
				ok, err := f.Matches(m, func() groups.AccountUsage { return groups.AccountUsage{Bytes: &n, Inodes: &n} })
				if n <= 0 && (err != groups.MissingAttribute || ok) || n > 0 && (err != nil || ok != ((n <= 10) != exclude)) {
					t.Fatalf("usage %s %d matched %v %v", field, n, ok, err)
				}
			}
		}
	}
}

func TestGroupRulesRequireExplicitSelection(t *testing.T) {
	for _, f := range []groups.GroupFilter{
		{}, {Status: "active"}, {Status: "active", All: true, Rows: sampleGroup().Filter.Rows}, {Status: "other", All: true}, {Status: "any", Rows: [][]groups.AccountRule{{}}},
	} {
		if f.Prepare() == nil {
			t.Fatalf("invalid group %+v", f)
		}
	}
	for _, r := range []groups.AccountRule{
		{Field: "unknown", Values: []string{"value"}}, {Field: "range", Values: []string{"z-a"}}, {Field: "account", Values: []string{"../shop"}}, {Field: "disk", Values: []string{"-2"}}, {Field: "inodes", Values: []string{"0"}}, {Field: "package", Values: []string{"bad\nname"}}, {Field: "regex", Values: []string{"("}}, {Field: "tag", Exclude: true},
	} {
		f := groups.GroupFilter{Status: "active", Rows: [][]groups.AccountRule{{r}}}
		if f.Prepare() == nil {
			t.Fatalf("accepted bad rule %+v", r)
		}
	}
}

func TestGroupVersionsAndSchedule(t *testing.T) {
	now := time.Now()
	jobs, err := groups.ChangeGroup(nil, sampleGroup(), false)
	testkit.Must(t, err)
	g := jobs[0]
	if !system.Digest.MatchString(g.Version) || !system.Digest.MatchString(g.Plan.ID) {
		t.Fatal("missing identifiers")
	}
	state := job.State{Plans: []plan.BackupPlan{g.Plan}}
	if id, due := state.Due(now); !due || id != g.Plan.ID {
		t.Fatal("not due")
	}
	jobs[0].Plan = state.Plans[0]
	g.Plan.Name = "Updated"
	updated, err := groups.ChangeGroup(jobs, g, false)
	testkit.Must(t, err)
	if updated[0].Version == g.Version || jobs[0].Plan.Name != "Shop sites" {
		t.Fatal("mutated published group")
	}
	ready := job.State{Plans: []plan.BackupPlan{updated[0].Plan}}
	if _, due := ready.Due(now); due {
		t.Fatal("editing replayed today's slot")
	}
	if _, err = groups.ChangeGroup(updated, g, false); err != refuse.GroupChanged {
		t.Fatal("stale edit")
	}
	if _, err = groups.ChangeGroup(updated, g, true); err != refuse.GroupChanged {
		t.Fatal("stale removal")
	}
	empty, err := groups.ChangeGroup(updated, updated[0], true)
	testkit.Must(t, err)
	b, err := json.Marshal(empty)
	testkit.Must(t, err)
	if string(b) != "[]" {
		t.Fatal("cannot reload empty group list")
	}
}

func TestGroupSlotRecovery(t *testing.T) {
	now := time.Now()
	jobs, err := groups.ChangeGroup(nil, sampleGroup(), false)
	testkit.Must(t, err)
	g := jobs[0]
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice", UID: 200}}, Work: t.TempDir()}
	tenant, err := openTenant(r)
	testkit.Must(t, err)
	testkit.Must(t, tenant.queueGroup(g, groups.Member{}, "slot-1", now, groupRun{}))
	tenant, err = openTenant(r)
	testkit.Must(t, err)
	testkit.Must(t, tenant.queueGroup(g, groups.Member{}, "slot-1", now, groupRun{}))
	if len(tenant.state.Jobs) != 1 || tenant.state.Jobs[0].GroupVersion != g.Version {
		t.Fatal("duplicate schedule after restart")
	}
	if tenant.queueGroup(g, groups.Member{}, "slot-2", now, groupRun{}) != refuse.Busy || tenant.state.GroupSlots[g.Plan.ID] != "slot-1" {
		t.Fatal("busy queue consumed schedule")
	}
	if _, err = tenant.liveGroup(t.Context(), tenant.state.Jobs[0]); err != refuse.GroupChanged {
		t.Fatal("queued job without definition")
	}
	tenant.groups = &groupStore{jobs: jobs}
	jobs[0].Plan.Disabled = true
	if _, err = tenant.liveGroup(t.Context(), tenant.state.Jobs[0]); err != refuse.GroupChanged {
		t.Fatal("ran paused group")
	}
	tenant.state.Tags = []string{"one"}
	v := job.Portable(tenant.state)
	restored := recovery.Resume(v, now, nil, system.Token())
	if !slices.Equal(restored.Tags, []string{"one"}) || len(restored.GroupSlots) != 0 || len(restored.Jobs) != 0 {
		t.Fatal("unsafe recovered group state")
	}
	svc := Service{tenants: map[string]*Tenant{"alice": tenant}}
	for _, action := range []string{"previewGroup", "saveGroup", "removeGroup", "runGroup", "groupJobs", "groupRuns", "groupProfiles"} {
		if _, err := svc.dispatch(t.Context(), Request{Action: action, Group: &g}, 200); err != refuse.Denied {
			t.Fatal("non-admin group operation", action)
		}
	}
	if tenant.request(Request{Action: "accountTags", Tags: []string{"vip"}}, 200, "Account", now) != refuse.Denied {
		t.Fatal("customer changed tags")
	}
	testkit.Must(t, tenant.request(Request{Action: "accountTags", Tags: []string{"vip", "vip"}}, 0, "Administrator", now))
	if !slices.Equal(tenant.view().Tags, []string{"vip"}) {
		t.Fatal("tags")
	}
}

func TestGroupPublicationGuard(t *testing.T) {
	bin := os.Getenv("TEST_RESTIC")
	if bin == "" {
		t.Skip("requires restic")
	}
	root := t.TempDir()
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice"}, ID: system.Token(), Repo: filepath.Join(root, "store")}, Work: root, Restic: bin, Key: filepath.Join(root, "key")}
	testkit.Must(t, os.WriteFile(r.Key, []byte(system.Token()), 0600))
	ctx := t.Context()
	testkit.Must(t, r.Run(ctx, root, nil, "init"))
	stage := filepath.Join(root, "stage")
	testkit.Must(t, os.MkdirAll(filepath.Join(stage, "homedir"), 0700))
	testkit.Must(t, os.WriteFile(filepath.Join(stage, "homedir", "data"), []byte("synthetic"), 0600))
	p := sampleGroup().Plan
	p.ID = system.Token()
	err := r.StoreChecked(ctx, stage, "account", p, system.Token(), func() error { return refuse.GroupChanged })
	if !errors.Is(err, refuse.GroupChanged) {
		t.Fatal(err)
	}
	pts, err := r.Snapshots(ctx)
	testkit.Must(t, err)
	if len(pts) != 0 {
		t.Fatal("stale snapshot published")
	}
	var j job.Job
	outcome(&j, time.Now(), context.Canceled, refuse.GroupChanged)
	if j.State != "Cancelled" {
		t.Fatal(j.State)
	}
}

func TestGroupHistoryRedaction(t *testing.T) {
	tnt := Tenant{repo: storage.Repository{Account: account.Account{ID: system.Token(), Identity: account.Identity{Name: "alice", UID: 100}}}}
	id := system.Token()
	point := storage.Point{ID: system.Token(), RunID: system.Token(), PlanID: id, Group: id + ":" + system.Token(), Partial: true, Parts: []string{"home", "mysql", "settings"}}
	s := job.State{Points: []storage.Point{point, point}, DatabaseRecovery: true}
	reseller := tnt.visiblePoints(101, s)
	if len(reseller) != 2 || !slices.Equal(reseller[0].Parts, []string{"home"}) || reseller[0].Group == point.Group || reseller[0].RunID != "" || !reseller[0].Comparable(reseller[1]) {
		t.Fatal("restricted group fields in reseller view")
	}
	owner := tnt.visiblePoints(100, s)
	if !slices.Equal(owner[0].Parts, []string{"home", "mysql"}) || len(s.Points[0].Parts) != 3 || s.Points[0].Parts[1] != "mysql" {
		t.Fatal("account grant or source catalogue changed")
	}
}

func TestGroupChangeDuringReplication(t *testing.T) {
	j := job.Job{Action: "scheduled", Stage: "replicate", Attempt: 2}
	outcome(&j, time.Now(), nil, refuse.GroupChanged)
	if j.State != "Partial" || j.Problem == "" {
		t.Fatal("already published capture marked cancelled")
	}
}
