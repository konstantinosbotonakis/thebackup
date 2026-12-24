package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func sampleGroup() GroupJob {
	return GroupJob{Plan: BackupPlan{Name: "Shop sites", Scope: CaptureScope{Parts: []string{"home"}}, Times: []Trigger{{At: "00:00"}}}, Filter: GroupFilter{Status: "active", Rows: [][]AccountRule{
		{{Field: "owner", Values: []string{"partner"}}, {Field: "tag", Values: []string{"gold"}}},
		{{Field: "package", Values: []string{"starter"}, Exclude: true}},
	}}}
}

func TestGroupFilters(t *testing.T) {
	m := groupMember{Name: "alice", accountDetails: accountDetails{Owner: "partner", Package: "shop", Domain: "Shop.Example.test"}, Tags: []string{"vip"}}
	g := sampleGroup()
	must(t, g.Filter.prepare())
	noUsage := func() accountUsage { t.Fatal("unneeded quota request"); return accountUsage{} }
	check := func(want bool, issue error) {
		t.Helper()
		got, err := g.Filter.matches(m, noUsage)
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
	check(false, missingAttribute)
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
			g.Filter.Rows = [][]AccountRule{{{Field: tc.field, Values: []string{tc.value}, Exclude: exclude}}}
			must(t, g.Filter.prepare())
			check(tc.want != exclude, nil)
		}
	}
	for _, field := range []string{"disk", "inodes"} {
		for _, exclude := range []bool{false, true} {
			f := GroupFilter{Status: "active", Rows: [][]AccountRule{{{Field: field, Values: []string{"10"}, Exclude: exclude}}}}
			must(t, f.prepare())
			for _, n := range []int64{-1, 0, 9, 10, 11} {
				ok, err := f.matches(m, func() accountUsage { return accountUsage{&n, &n} })
				if n <= 0 && (err != missingAttribute || ok) || n > 0 && (err != nil || ok != ((n <= 10) != exclude)) {
					t.Fatalf("usage %s %d matched %v %v", field, n, ok, err)
				}
			}
		}
	}
}

func TestGroupRulesRequireExplicitSelection(t *testing.T) {
	for _, f := range []GroupFilter{
		{}, {Status: "active"}, {Status: "active", All: true, Rows: sampleGroup().Filter.Rows}, {Status: "other", All: true}, {Status: "any", Rows: [][]AccountRule{{}}},
	} {
		if f.prepare() == nil {
			t.Fatalf("invalid group %+v", f)
		}
	}
	for _, r := range []AccountRule{
		{Field: "unknown", Values: []string{"value"}}, {Field: "range", Values: []string{"z-a"}}, {Field: "account", Values: []string{"../shop"}}, {Field: "disk", Values: []string{"-2"}}, {Field: "inodes", Values: []string{"0"}}, {Field: "package", Values: []string{"bad\nname"}}, {Field: "regex", Values: []string{"("}}, {Field: "tag", Exclude: true},
	} {
		f := GroupFilter{Status: "active", Rows: [][]AccountRule{{r}}}
		if f.prepare() == nil {
			t.Fatalf("accepted bad rule %+v", r)
		}
	}
}

func TestGroupVersionsAndSchedule(t *testing.T) {
	now := time.Now()
	jobs, err := changeGroup(nil, sampleGroup(), false)
	must(t, err)
	g := jobs[0]
	if !digest.MatchString(g.Version) || !digest.MatchString(g.Plan.ID) {
		t.Fatal("missing identifiers")
	}
	state := State{Plans: []BackupPlan{g.Plan}}
	if id, due := state.due(now); !due || id != g.Plan.ID {
		t.Fatal("not due")
	}
	jobs[0].Plan = state.Plans[0]
	g.Plan.Name = "Updated"
	updated, err := changeGroup(jobs, g, false)
	must(t, err)
	if updated[0].Version == g.Version || jobs[0].Plan.Name != "Shop sites" {
		t.Fatal("mutated published group")
	}
	ready := State{Plans: []BackupPlan{updated[0].Plan}}
	if _, due := ready.due(now); due {
		t.Fatal("editing replayed today's slot")
	}
	if _, err = changeGroup(updated, g, false); err != groupChanged {
		t.Fatal("stale edit")
	}
	if _, err = changeGroup(updated, g, true); err != groupChanged {
		t.Fatal("stale removal")
	}
	empty, err := changeGroup(updated, updated[0], true)
	must(t, err)
	b, err := json.Marshal(empty)
	must(t, err)
	if string(b) != "[]" {
		t.Fatal("cannot reload empty group list")
	}
}

func TestGroupSlotRecovery(t *testing.T) {
	now := time.Now()
	jobs, err := changeGroup(nil, sampleGroup(), false)
	must(t, err)
	g := jobs[0]
	r := Repository{Account: Account{Identity: Identity{Name: "alice", UID: 200}}, Work: t.TempDir()}
	tenant, err := openTenant(r)
	must(t, err)
	must(t, tenant.queueGroup(g, groupMember{}, "slot-1", now, groupRun{}))
	tenant, err = openTenant(r)
	must(t, err)
	must(t, tenant.queueGroup(g, groupMember{}, "slot-1", now, groupRun{}))
	if len(tenant.state.Jobs) != 1 || tenant.state.Jobs[0].GroupVersion != g.Version {
		t.Fatal("duplicate schedule after restart")
	}
	if tenant.queueGroup(g, groupMember{}, "slot-2", now, groupRun{}) != busy || tenant.state.GroupSlots[g.Plan.ID] != "slot-1" {
		t.Fatal("busy queue consumed schedule")
	}
	if _, err = tenant.liveGroup(t.Context(), tenant.state.Jobs[0]); err != groupChanged {
		t.Fatal("queued job without definition")
	}
	tenant.groups = &groupStore{jobs: jobs}
	jobs[0].Plan.Disabled = true
	if _, err = tenant.liveGroup(t.Context(), tenant.state.Jobs[0]); err != groupChanged {
		t.Fatal("ran paused group")
	}
	tenant.state.Tags = []string{"one"}
	v := portable(tenant.state)
	restored := v.resume(now, nil, token())
	if !slices.Equal(restored.Tags, []string{"one"}) || len(restored.GroupSlots) != 0 || len(restored.Jobs) != 0 {
		t.Fatal("unsafe recovered group state")
	}
	svc := Service{tenants: map[string]*Tenant{"alice": tenant}}
	for _, action := range []string{"previewGroup", "saveGroup", "removeGroup", "runGroup", "groupJobs", "groupRuns", "groupProfiles"} {
		if _, err := svc.dispatch(t.Context(), Request{Action: action, Group: &g}, 200); err != denied {
			t.Fatal("non-admin group operation", action)
		}
	}
	if tenant.request(Request{Action: "accountTags", Tags: []string{"vip"}}, 200, "Account", now) != denied {
		t.Fatal("customer changed tags")
	}
	must(t, tenant.request(Request{Action: "accountTags", Tags: []string{"vip", "vip"}}, 0, "Administrator", now))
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
	r := Repository{Account: Account{Identity: Identity{Name: "alice"}, ID: token(), Repo: filepath.Join(root, "store")}, Work: root, Restic: bin, Key: filepath.Join(root, "key")}
	must(t, os.WriteFile(r.Key, []byte(token()), 0600))
	ctx := t.Context()
	must(t, r.run(ctx, root, nil, "init"))
	stage := filepath.Join(root, "stage")
	must(t, os.MkdirAll(filepath.Join(stage, "homedir"), 0700))
	must(t, os.WriteFile(filepath.Join(stage, "homedir", "data"), []byte("synthetic"), 0600))
	p := sampleGroup().Plan
	p.ID = token()
	err := r.storeChecked(ctx, stage, "account", p, token(), func() error { return groupChanged })
	if !errors.Is(err, groupChanged) {
		t.Fatal(err)
	}
	pts, err := r.snapshots(ctx)
	must(t, err)
	if len(pts) != 0 {
		t.Fatal("stale snapshot published")
	}
	var j Job
	j.outcome(time.Now(), context.Canceled, groupChanged)
	if j.State != "Cancelled" {
		t.Fatal(j.State)
	}
}

func TestGroupHistoryRedaction(t *testing.T) {
	tnt := Tenant{repo: Repository{Account: Account{ID: token(), Identity: Identity{Name: "alice", UID: 100}}}}
	id := token()
	point := Point{ID: token(), RunID: token(), PlanID: id, Group: id + ":" + token(), Partial: true, Parts: []string{"home", "mysql", "settings"}}
	s := State{Points: []Point{point, point}, DatabaseRecovery: true}
	reseller := tnt.visiblePoints(101, s)
	if len(reseller) != 2 || !slices.Equal(reseller[0].Parts, []string{"home"}) || reseller[0].Group == point.Group || reseller[0].RunID != "" || !reseller[0].comparable(reseller[1]) {
		t.Fatal("restricted group fields in reseller view")
	}
	owner := tnt.visiblePoints(100, s)
	if !slices.Equal(owner[0].Parts, []string{"home", "mysql"}) || len(s.Points[0].Parts) != 3 || s.Points[0].Parts[1] != "mysql" {
		t.Fatal("account grant or source catalogue changed")
	}
}

func TestGroupChangeDuringReplication(t *testing.T) {
	j := Job{Action: "scheduled", Stage: "replicate", Attempt: 2}
	j.outcome(time.Now(), nil, groupChanged)
	if j.State != "Partial" || j.Problem == "" {
		t.Fatal("already published capture marked cancelled")
	}
}
