package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func sampleRoute(scope string) mailRoute {
	return mailRoute{Scope: scope, Name: "Orders", Rules: []mailPredicate{{"$header_subject:", "contains", "and", "Order #"}, {"$header_from:", "ends", "", "@shop.test"}}, Actions: []mailAction{{"deliver", "Desk@remote.test"}, {"finish", ""}}}
}
func TestRoutingFilterGrammar(t *testing.T) {
	r := sampleRoute("sales@example.test")
	fn, args, err := r.params(mailboxFilters, "alice", false)
	must(t, err)
	if fn != "store_filter" || args["account"] != r.Scope || args["part2"] != "$header_from:" || args["opt1"] != "and" || args["action2"] != "finish" || args["dest1"] != "Desk@remote.test" || len(args) != 12 {
		t.Fatal(args)
	}
	r.Scope = "alice"
	_, args, err = r.params(globalFilters, "alice", false)
	must(t, err)
	if _, ok := args["account"]; ok {
		t.Fatal("global store sent a mailbox selector")
	}
	fn, args, err = r.params(globalFilters, "alice", true)
	must(t, err)
	if fn != "delete_filter" || len(args) != 2 || args["account"] != "alice" || args["filtername"] != "Orders" {
		t.Fatal(args)
	}
	for _, change := range []func(*mailRoute){
		func(r *mailRoute) { r.Scope = "bob" }, func(r *mailRoute) { r.Name = "a\nb" }, func(r *mailRoute) { r.Rules = nil }, func(r *mailRoute) { r.Name = "file/other" },
		func(r *mailRoute) { r.Rules[0].Opt = "xor" }, func(r *mailRoute) { r.Rules[0].Match = "matches" }, func(r *mailRoute) { r.Rules[0].Val = "$sender_address" },
		func(r *mailRoute) { r.Rules[0].Part = "$unknown" }, func(r *mailRoute) { r.Rules[0].Val = "line\nbreak" }, func(r *mailRoute) { r.Actions = nil },
		func(r *mailRoute) { r.Actions[0] = mailAction{"pipe", "/bin/example"} }, func(r *mailRoute) { r.Actions[0] = mailAction{"save", "/home/bob/box"} },
		func(r *mailRoute) { r.Actions[0] = mailAction{"deliver", "bad@x.test,ok@external.test"} }, func(r *mailRoute) { r.Actions[0].Dest = ":blackhole:" },
	} {
		r = sampleRoute("alice")
		change(&r)
		if _, _, err = r.params(globalFilters, "alice", false); err == nil {
			t.Fatalf("invalid action or rule accepted %#v", r)
		}
	}
	for _, v := range []mailAction{{"save", "/dev/null"}, {"fail", "Rejected"}, {"finish", ""}} {
		if !v.valid() {
			t.Fatal(v)
		}
	}
}

func TestRoutingDefaults(t *testing.T) {
	for raw, method := range map[string]string{"alice": "system", "bob": "", ":blackhole:": "blackhole", ":fail:": "fail", ":fail: Unknown address": "fail", "Desk@remote.test": "fwd", "|/home/alice/command": "", ":fail: $address": "", ":fail: rejected, other@remote.test": "", ":fail: Rejected:forward": "", "other\n@test.test": "", "/dev/null": "", "a@x.test,b@y.test": ""} {
		r, ok := (defaultRow{"example.test", raw}).route("alice")
		if ok != (method != "") {
			t.Fatal(raw)
		}
		if !ok {
			continue
		}
		fn, args, err := r.params(defaultAddresses, "alice", true)
		must(t, err)
		if fn != "set_default_address" || args["domain"] != "example.test" || args["fwdopt"] != method || args["pipefwd"] != "" {
			t.Fatal(args)
		}
		if raw == ":fail: Unknown address" && args["failmsgs"] != "Unknown address" {
			t.Fatal(args)
		}
	}
	for _, rows := range [][]defaultRow{nil, {{"foreign.test", "alice"}}, {{"example.test", "alice"}, {"example.test", ":fail:"}}} {
		v := routeLive{Domains: map[string]bool{"example.test": true}, Lists: map[string][]routeSlot{}}
		if v.defaults(rows, "alice") == nil {
			t.Fatal("invalid default address inventory")
		}
	}
}
func TestRoutingInventoryAndSelection(t *testing.T) {
	r := ftpTestRepo(t)
	x := sampleRoute("alice")
	rows := []filterRow{{FilterName: "Orders", Enabled: "1", Actions: x.Actions, Rules: x.Rules}, {FilterName: "Hidden", Enabled: "0", Actions: x.Actions, Rules: x.Rules}, {FilterName: "Program", Enabled: "1", Rules: x.Rules, Actions: []mailAction{{"pipe", "|/home/alice/program"}}}}
	slots, err := filterSlots(globalFilters, "alice", "alice", rows)
	must(t, err)
	if _, err = filterSlots(globalFilters, "alice", "alice", append(rows, rows[0])); err == nil {
		t.Fatal("duplicate name")
	}
	v := routeLive{Domains: map[string]bool{"example.test": true}, Lists: map[string][]routeSlot{"alice": slots}}
	idx := v.index(r, globalFilters)
	if idx.Skipped != 2 || !idx.valid(r, globalFilters) || len(idx.Entries) != 1 || idx.valid(r, mailboxFilters) {
		t.Fatal(idx)
	}
	data, err := json.Marshal(idx)
	must(t, err)
	for _, secret := range []string{"Program", "Hidden", "/home/", "pipe"} {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatal("opaque rule disclosed")
		}
	}
	if v.compareRouting(idx, false).Rows[0].Issue != "Already active" {
		t.Fatal("collision missed")
	}
	v.Lists["alice"] = []routeSlot{}
	p := routePlan{review: v.compareRouting(idx, false)}
	p.review.Revision = token()
	pick := routeSelection{Kind: globalFilters, Revision: p.review.Revision, Confirm: true, Selected: []int{0}}
	if _, err = p.selectRoutes(&pick); err != denied {
		t.Fatal("no external approval")
	}
	pick.External = true
	if _, err = p.selectRoutes(&pick); err != denied {
		t.Fatal("no loss approval")
	}
	pick.Loss = true
	_, err = p.selectRoutes(&pick)
	must(t, err)
	for _, bad := range [][]int{{0, 0}, {1}, {-1}, nil, make([]int, maxRouteChanges+1)} {
		pick.Selected = bad
		if _, err = p.selectRoutes(&pick); err == nil {
			t.Fatal(bad)
		}
	}
	pick.Selected = []int{0}
	pick.Revision = token()
	if _, err = p.selectRoutes(&pick); err != routeChanged {
		t.Fatal("stale review")
	}
	idx.Entries[0].Scope = "bob"
	if idx.valid(r, globalFilters) {
		t.Fatal("foreign scope")
	}
}

func TestRoutingOrderAndRecipients(t *testing.T) {
	v := routeLive{Domains: map[string]bool{"example.test": true}, Boxes: map[string]bool{"sales@example.test": true, "info@example.test": true}, Lists: map[string][]routeSlot{}, Forwarded: map[string]bool{}}
	r := sampleRoute("sales@example.test")
	r.Actions = []mailAction{{"deliver", "info@example.test"}}
	idx := routeIndex{Kind: mailboxFilters, Entries: []mailRoute{r}, Domains: []string{"example.test", "gone.test"}}
	if v.compareRouting(idx, false).Rows[0].Issue != "" {
		t.Fatal("live recipient refused")
	}
	v.Forwarded["info@example.test"] = true
	if v.compareRouting(idx, false).Rows[0].Issue == "" {
		t.Fatal("forwarded target")
	}
	delete(v.Forwarded, "info@example.test")
	idx.Entries[0].Actions[0].Dest = "team@gone.test"
	if v.compareRouting(idx, false).Rows[0].Issue == "" {
		t.Fatal("moved domain")
	}
	idx.Entries[0].Actions[0].Dest = "info@example.test"
	other := sampleRoute("info@example.test")
	other.Actions = []mailAction{{"deliver", "sales@example.test"}}
	idx.Entries = append(idx.Entries, other)
	p := routePlan{review: v.compareRouting(idx, false)}
	p.review.Revision = token()
	pick := &routeSelection{Kind: mailboxFilters, Selected: []int{1, 0}, Revision: p.review.Revision, Confirm: true}
	if _, err := p.selectRoutes(pick); err != forwardLoop {
		t.Fatal("mail loop")
	}
	p.review.Rows[1].Saved = sampleRoute("sales@example.test")
	p.review.Rows[1].Saved.Name = "Later"
	selected, err := p.selectRoutes(pick)
	must(t, err)
	if selected[0].Name != "Orders" || selected[1].Name != "Later" {
		t.Fatal("order")
	}
	v.Lists[r.Scope] = []routeSlot{}
	before := v.stamp(routeScopes(selected))
	added, _, err := v.changed(mailboxFilters, r, false)
	must(t, err)
	if len(v.Lists[r.Scope]) != 0 || added.stamp(routeScopes(selected)) == before {
		t.Fatal("mutation")
	}
	removed, _, err := added.changed(mailboxFilters, r, true)
	must(t, err)
	if removed.stamp(routeScopes(selected)) != before {
		t.Fatal("undo")
	}
}

func TestRoutingPermissionsAndRestart(t *testing.T) {
	repo := ftpTestRepo(t)
	repo.UID = 1001
	repo.Key = filepath.Join(repo.Work, "key")
	must(t, os.WriteFile(repo.Key, []byte(token()), 0600))
	tenant, err := openTenant(repo)
	must(t, err)
	now := time.Now()
	j := Job{Action: "restoreMailRules", ID: token(), UID: 1001, RouteKind: globalFilters, State: "Completed", Routes: 1, Finished: now}
	s := State{Jobs: []Job{j}, MailRecovery: true, ForwardRecovery: true, DomainForwardRecovery: true, MailboxRecovery: true}
	for _, k := range routeKinds {
		if tenant.routeAccess(1001, s, k) || tenant.routeAccess(1002, s, k) || !tenant.routeAccess(0, s, k) {
			t.Fatal("permissions", k)
		}
	}
	s.MailRules.Global = true
	if !tenant.routeAccess(1001, s, globalFilters) || tenant.routeAccess(1001, s, mailboxFilters) {
		t.Fatal("independent access")
	}
	history := routeHistory{globalFilters, token(), []mailRoute{sampleRoute("alice")}}
	must(t, repo.saveUndo("routing", j.ID, history))
	data, err := os.ReadFile(filepath.Join(repo.Work, "routingundo-"+j.ID))
	must(t, err)
	if bytes.Contains(data, []byte("Desk@remote.test")) {
		t.Fatal("undo plaintext")
	}
	_, err = tenant.routeUndo(s, j.ID, j.UID, now)
	must(t, err)
	for _, uid := range []uint32{0, 1002, 1003} {
		if _, err = tenant.routeUndo(s, j.ID, uid, now); err == nil {
			t.Fatal(uid)
		}
	}
	if _, err = tenant.routeUndo(s, j.ID, j.UID, now.Add(routeLifetime)); err == nil {
		t.Fatal("expired undo")
	}
	active := Job{ID: token(), Action: "undoMailRules", Parent: j.ID, RouteKind: globalFilters, UID: j.UID, Stage: "applyRouting", State: "Running"}
	s.Jobs = slices.Insert(s.Jobs, 0, active)
	must(t, tenant.save(s))
	tenant.cancel = func() { t.Fatal("cancelled handoff") }
	if err = tenant.request(Request{ID: active.ID, Action: "cancel"}, j.UID, "Account", now); err != busy {
		t.Fatal(err)
	}
	tenant, err = openTenant(repo)
	must(t, err)
	got := tenant.view().Jobs[0]
	if !got.Unconfirmed || got.State != "Interrupted" || got.Problem != routeUnverified.Error() {
		t.Fatal(got)
	}
	if _, err = tenant.routeUndo(tenant.view(), j.ID, j.UID, now); !errors.Is(err, missing) {
		t.Fatal("blind retry", err)
	}
	s.MailRules = routeFlags{true, true, true}
	if portable(s).resume(now, nil, token()).MailRules != s.MailRules {
		t.Fatal("lost access during recovery")
	}
}
