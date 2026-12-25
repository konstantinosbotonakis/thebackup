package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/plan"
	"thebackup/internal/recovery"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func sampleRoute(scope string) mail.Route {
	return mail.Route{Scope: scope, Name: "Orders", Rules: []mail.Predicate{{Part: "$header_subject:", Match: "contains", Opt: "and", Val: "Order #"}, {Part: "$header_from:", Match: "ends", Opt: "", Val: "@shop.test"}}, Actions: []mail.Action{{Action: "deliver", Dest: "Desk@remote.test"}, {Action: "finish", Dest: ""}}}
}
func TestRoutingFilterGrammar(t *testing.T) {
	r := sampleRoute("sales@example.test")
	fn, args, err := r.Params(plan.MailboxFilters, "alice", false)
	testkit.Must(t, err)
	if fn != "store_filter" || args["account"] != r.Scope || args["part2"] != "$header_from:" || args["opt1"] != "and" || args["action2"] != "finish" || args["dest1"] != "Desk@remote.test" || len(args) != 12 {
		t.Fatal(args)
	}
	r.Scope = "alice"
	_, args, err = r.Params(plan.GlobalFilters, "alice", false)
	testkit.Must(t, err)
	if _, ok := args["account"]; ok {
		t.Fatal("global store sent a mailbox selector")
	}
	fn, args, err = r.Params(plan.GlobalFilters, "alice", true)
	testkit.Must(t, err)
	if fn != "delete_filter" || len(args) != 2 || args["account"] != "alice" || args["filtername"] != "Orders" {
		t.Fatal(args)
	}
	for _, change := range []func(*mail.Route){
		func(r *mail.Route) { r.Scope = "bob" }, func(r *mail.Route) { r.Name = "a\nb" }, func(r *mail.Route) { r.Rules = nil }, func(r *mail.Route) { r.Name = "file/other" },
		func(r *mail.Route) { r.Rules[0].Opt = "xor" }, func(r *mail.Route) { r.Rules[0].Match = "matches" }, func(r *mail.Route) { r.Rules[0].Val = "$sender_address" },
		func(r *mail.Route) { r.Rules[0].Part = "$unknown" }, func(r *mail.Route) { r.Rules[0].Val = "line\nbreak" }, func(r *mail.Route) { r.Actions = nil },
		func(r *mail.Route) { r.Actions[0] = mail.Action{Action: "pipe", Dest: "/bin/example"} }, func(r *mail.Route) { r.Actions[0] = mail.Action{Action: "save", Dest: "/home/bob/box"} },
		func(r *mail.Route) {
			r.Actions[0] = mail.Action{Action: "deliver", Dest: "bad@x.test,ok@external.test"}
		}, func(r *mail.Route) { r.Actions[0].Dest = ":blackhole:" },
	} {
		r = sampleRoute("alice")
		change(&r)
		if _, _, err = r.Params(plan.GlobalFilters, "alice", false); err == nil {
			t.Fatalf("invalid action or rule accepted %#v", r)
		}
	}
	for _, v := range []mail.Action{{Action: "save", Dest: "/dev/null"}, {Action: "fail", Dest: "Rejected"}, {Action: "finish", Dest: ""}} {
		if !v.Valid() {
			t.Fatal(v)
		}
	}
}
func TestRoutingInventoryAndSelection(t *testing.T) {
	r := ftpTestRepo(t)
	x := sampleRoute("alice")
	rows := []mail.FilterRow{{FilterName: "Orders", Enabled: "1", Actions: x.Actions, Rules: x.Rules}, {FilterName: "Hidden", Enabled: "0", Actions: x.Actions, Rules: x.Rules}, {FilterName: "Program", Enabled: "1", Rules: x.Rules, Actions: []mail.Action{{Action: "pipe", Dest: "|/home/alice/program"}}}}
	slots, err := mail.FilterSlots(plan.GlobalFilters, "alice", "alice", rows)
	testkit.Must(t, err)
	if _, err = mail.FilterSlots(plan.GlobalFilters, "alice", "alice", append(rows, rows[0])); err == nil {
		t.Fatal("duplicate name")
	}
	v := mail.RouteLive{Domains: map[string]bool{"example.test": true}, Lists: map[string][]mail.RouteSlot{"alice": slots}}
	idx := v.Index(r, plan.GlobalFilters)
	if idx.Skipped != 2 || !idx.Valid(r, plan.GlobalFilters) || len(idx.Entries) != 1 || idx.Valid(r, plan.MailboxFilters) {
		t.Fatal(idx)
	}
	data, err := json.Marshal(idx)
	testkit.Must(t, err)
	for _, secret := range []string{"Program", "Hidden", "/home/", "pipe"} {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatal("opaque rule disclosed")
		}
	}
	if v.CompareRouting(idx, false).Rows[0].Issue != "Already active" {
		t.Fatal("collision missed")
	}
	v.Lists["alice"] = []mail.RouteSlot{}
	p := mail.RoutePlan{Review: v.CompareRouting(idx, false)}
	p.Review.Revision = system.Token()
	pick := job.RouteSelection{Kind: plan.GlobalFilters, Revision: p.Review.Revision, Confirm: true, Selected: []int{0}}
	if _, err = p.SelectRoutes(&pick); err != refuse.Denied {
		t.Fatal("no external approval")
	}
	pick.External = true
	if _, err = p.SelectRoutes(&pick); err != refuse.Denied {
		t.Fatal("no loss approval")
	}
	pick.Loss = true
	_, err = p.SelectRoutes(&pick)
	testkit.Must(t, err)
	for _, bad := range [][]int{{0, 0}, {1}, {-1}, nil, make([]int, mail.MaxRouteChanges+1)} {
		pick.Selected = bad
		if _, err = p.SelectRoutes(&pick); err == nil {
			t.Fatal(bad)
		}
	}
	pick.Selected = []int{0}
	pick.Revision = system.Token()
	if _, err = p.SelectRoutes(&pick); err != mail.RouteChanged {
		t.Fatal("stale review")
	}
	idx.Entries[0].Scope = "bob"
	if idx.Valid(r, plan.GlobalFilters) {
		t.Fatal("foreign scope")
	}
}

func TestRoutingOrderAndRecipients(t *testing.T) {
	v := mail.RouteLive{Domains: map[string]bool{"example.test": true}, Boxes: map[string]bool{"sales@example.test": true, "info@example.test": true}, Lists: map[string][]mail.RouteSlot{}, Forwarded: map[string]bool{}}
	r := sampleRoute("sales@example.test")
	r.Actions = []mail.Action{{Action: "deliver", Dest: "info@example.test"}}
	idx := mail.RouteIndex{Kind: plan.MailboxFilters, Entries: []mail.Route{r}, Domains: []string{"example.test", "gone.test"}}
	if v.CompareRouting(idx, false).Rows[0].Issue != "" {
		t.Fatal("live recipient refused")
	}
	v.Forwarded["info@example.test"] = true
	if v.CompareRouting(idx, false).Rows[0].Issue == "" {
		t.Fatal("forwarded target")
	}
	delete(v.Forwarded, "info@example.test")
	idx.Entries[0].Actions[0].Dest = "team@gone.test"
	if v.CompareRouting(idx, false).Rows[0].Issue == "" {
		t.Fatal("moved domain")
	}
	idx.Entries[0].Actions[0].Dest = "info@example.test"
	other := sampleRoute("info@example.test")
	other.Actions = []mail.Action{{Action: "deliver", Dest: "sales@example.test"}}
	idx.Entries = append(idx.Entries, other)
	p := mail.RoutePlan{Review: v.CompareRouting(idx, false)}
	p.Review.Revision = system.Token()
	pick := &job.RouteSelection{Kind: plan.MailboxFilters, Selected: []int{1, 0}, Revision: p.Review.Revision, Confirm: true}
	if _, err := p.SelectRoutes(pick); err != mail.ForwardLoop {
		t.Fatal("mail loop")
	}
	p.Review.Rows[1].Saved = sampleRoute("sales@example.test")
	p.Review.Rows[1].Saved.Name = "Later"
	selected, err := p.SelectRoutes(pick)
	testkit.Must(t, err)
	if selected[0].Name != "Orders" || selected[1].Name != "Later" {
		t.Fatal("order")
	}
	v.Lists[r.Scope] = []mail.RouteSlot{}
	before := v.Stamp(mail.RouteScopes(selected))
	added, _, err := v.Changed(plan.MailboxFilters, r, false)
	testkit.Must(t, err)
	if len(v.Lists[r.Scope]) != 0 || added.Stamp(mail.RouteScopes(selected)) == before {
		t.Fatal("mutation")
	}
	removed, _, err := added.Changed(plan.MailboxFilters, r, true)
	testkit.Must(t, err)
	if removed.Stamp(mail.RouteScopes(selected)) != before {
		t.Fatal("undo")
	}
}

func TestRoutingPermissionsAndRestart(t *testing.T) {
	repo := ftpTestRepo(t)
	repo.UID = 1001
	repo.Key = filepath.Join(repo.Work, "key")
	testkit.Must(t, os.WriteFile(repo.Key, []byte(system.Token()), 0600))
	tenant, err := openTenant(repo)
	testkit.Must(t, err)
	now := time.Now()
	j := job.Job{Action: "restoreMailRules", ID: system.Token(), UID: 1001, RouteKind: plan.GlobalFilters, State: "Completed", Routes: 1, Finished: now}
	s := job.State{Jobs: []job.Job{j}, MailRecovery: true, ForwardRecovery: true, DomainForwardRecovery: true, MailboxRecovery: true}
	for _, k := range plan.RouteKinds {
		if tenant.routeAccess(1001, s, k) || tenant.routeAccess(1002, s, k) || !tenant.routeAccess(0, s, k) {
			t.Fatal("permissions", k)
		}
	}
	s.MailRules.Global = true
	if !tenant.routeAccess(1001, s, plan.GlobalFilters) || tenant.routeAccess(1001, s, plan.MailboxFilters) {
		t.Fatal("independent access")
	}
	history := mail.RouteHistory{Kind: plan.GlobalFilters, After: system.Token(), Reverse: []mail.Route{sampleRoute("alice")}}
	testkit.Must(t, repo.SaveUndo("routing", j.ID, history))
	data, err := os.ReadFile(filepath.Join(repo.Work, "routingundo-"+j.ID))
	testkit.Must(t, err)
	if bytes.Contains(data, []byte("Desk@remote.test")) {
		t.Fatal("undo plaintext")
	}
	_, err = tenant.routeUndo(s, j.ID, j.UID, now)
	testkit.Must(t, err)
	for _, uid := range []uint32{0, 1002, 1003} {
		if _, err = tenant.routeUndo(s, j.ID, uid, now); err == nil {
			t.Fatal(uid)
		}
	}
	if _, err = tenant.routeUndo(s, j.ID, j.UID, now.Add(mail.RouteLifetime)); err == nil {
		t.Fatal("expired undo")
	}
	active := job.Job{ID: system.Token(), Action: "undoMailRules", Parent: j.ID, RouteKind: plan.GlobalFilters, UID: j.UID, Stage: "applyRouting", State: "Running"}
	s.Jobs = slices.Insert(s.Jobs, 0, active)
	testkit.Must(t, tenant.save(s))
	tenant.cancel = func() { t.Fatal("cancelled handoff") }
	if err = tenant.request(Request{ID: active.ID, Action: "cancel"}, j.UID, "Account", now); err != refuse.Busy {
		t.Fatal(err)
	}
	tenant, err = openTenant(repo)
	testkit.Must(t, err)
	got := tenant.view().Jobs[0]
	if !got.Unconfirmed || got.State != "Interrupted" || got.Problem != mail.RouteUnverified.Error() {
		t.Fatal(got)
	}
	if _, err = tenant.routeUndo(tenant.view(), j.ID, j.UID, now); !errors.Is(err, refuse.Missing) {
		t.Fatal("blind retry", err)
	}
	s.MailRules = plan.RouteFlags{Defaults: true, Global: true, Mailbox: true}
	if recovery.Resume(job.Portable(s), now, nil, system.Token()).MailRules != s.MailRules {
		t.Fatal("lost access during recovery")
	}
}
