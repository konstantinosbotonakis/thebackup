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

func sampleForwarders() forwardLive {
	return forwardLive{Domains: map[string]bool{"shop.test": true, "other.test": true}, Protected: map[string]bool{}}
}

func TestForwardersInventory(t *testing.T) {
	v := sampleForwarders()
	rows := []forwardRow{
		{"sales@shop.test", "list@shop.test, Person+orders@external.test"},
		{"*@shop.test", ":fail:"}, {"pipe@shop.test", "|some-app"}, {"drop@shop.test", ":blackhole:"},
		{"bad@shop.test", "legit@shop.test, |untrusted"}, {"system@shop.test", "root"},
	}
	must(t, v.collect(rows, "shop.test"))
	if len(v.Rules) != 2 || v.Rules[1].To != "Person+orders@external.test" || v.Skipped != 5 || !v.Protected["pipe@shop.test"] {
		t.Fatal(v)
	}
	if v.collect([]forwardRow{{"sibling@other.test", "sink@shop.test"}}, "shop.test") != forwardUnavailable {
		t.Fatal("cross-domain list")
	}
	if v.collect([]forwardRow{{"someone@unknown.test", "sink@shop.test"}}, "shop.test") != forwardUnavailable {
		t.Fatal("foreign source")
	}
	if v.collect(nil, "shop.test") != forwardUnavailable {
		t.Fatal("missing response")
	}
	must(t, v.collect([]forwardRow{{"shop.test", "other.test"}}, ""))
	for _, r := range []forwardRule{
		{"*@shop.test", "a@shop.test"}, {"a@shop.test", "A@shop.test"}, {"a@shop.test", "|pipe"}, {"a@shop.test", "a@other.test\r\nInjected: text"}, {"shop.test", "shop.test"}, {"shop.test", "bob@other.test"}, {"a@shop.test", "/etc/passwd"}, {"a@shop.test", "a@other.test,root"}, {"a@shop.test", "a..b@shop.test"}, {"a@shop.test", "K@shop.test"},
	} {
		if r.valid() {
			t.Fatal(r)
		}
	}
}

func TestForwardersReviewAndGrants(t *testing.T) {
	v := sampleForwarders()
	v.Protected["blocked@shop.test"] = true
	v.Rules = []forwardRule{{"active@shop.test", "team@other.test"}, {"shop.test", "other.test"}}
	saved := forwardIndex{Domains: []string{"shop.test", "old.test"}, Rules: []forwardRule{
		{"active@shop.test", "team@other.test"}, {"active@shop.test", "sales@external.test"},
		{"b@shop.test", "sales@old.test"}, {"blocked@shop.test", "list@shop.test"},
		{"shop.test", "lost.test"}, {"other.test", "external.test"}, {"a@old.test", "one@shop.test"},
	}}
	grants := forwardGrants{true, true}
	p := forwardPlan{review: v.compare(saved, grants, false), live: v}
	p.review.Revision = token()
	a := p.review.Rows
	if len(a) != 6 || a[0].Issue == "" || a[1].Issue != "" || !a[1].External || a[2].Issue == "" || a[3].Issue == "" || a[4].Issue == "" || !a[5].Domain {
		t.Fatal(a)
	}
	if len(v.compare(saved, forwardGrants{Address: true}, false).Rows) != 4 || len(v.compare(saved, forwardGrants{Domain: true}, false).Rows) != 2 {
		t.Fatal("grant crossover")
	}
	pick := &forwardSelection{Revision: p.review.Revision, Confirm: true, Selected: []int{5, 1}}
	if _, err := p.selectRules(pick); err != denied {
		t.Fatal("missing acknowledgements")
	}
	pick.External = true
	if _, err := p.selectRules(pick); err != denied {
		t.Fatal("domain-wide warning bypassed")
	}
	pick.Domain = true
	changes, err := p.selectRules(pick)
	must(t, err)
	if !slices.Equal(changes, []forwardRule{a[1].forwardRule, a[5].forwardRule}) {
		t.Fatal(changes)
	}
	before := v.fingerprint()
	updated := v.changed(changes[0], false)
	if before == updated.fingerprint() || v.fingerprint() != before || updated.changed(changes[0], true).fingerprint() != before {
		t.Fatal("state mutation")
	}
	for _, bad := range [][]int{nil, {1, 1}, {-1}, {6}, {0}, {2}, {3}, {4}, make([]int, 33)} {
		pick.Selected = bad
		if _, err := p.selectRules(pick); err == nil {
			t.Fatal("invalid selection accepted", bad)
		}
	}
	pick.Selected = []int{1}
	pick.Revision = token()
	if _, err := p.selectRules(pick); err != forwardChanged {
		t.Fatal("stale revision accepted")
	}
	p.undo = true
	pick.Revision = p.review.Revision
	if _, err := p.selectRules(pick); err != invalid {
		t.Fatal("incomplete undo accepted")
	}
}

func TestForwardersCycle(t *testing.T) {
	for _, rules := range [][]forwardRule{
		{{"a@shop.test", "b@shop.test"}, {"b@shop.test", "A@shop.test"}},
		{{"shop.test", "other.test"}, {"other.test", "shop.test"}},
		{{"a@shop.test", "a@other.test"}, {"other.test", "shop.test"}},
		{{"a@shop.test", "b@shop.test"}, {"b@shop.test", "c@other.test"}, {"other.test", "shop.test"}, {"c@shop.test", "a@shop.test"}},
	} {
		if !forwardingCycle(rules) {
			t.Fatal(rules)
		}
	}
	if forwardingCycle([]forwardRule{{"a@shop.test", "b@shop.test"}, {"a@shop.test", "c@shop.test"}, {"b@shop.test", "c@shop.test"}, {"c@shop.test", "one@external.test"}}) {
		t.Fatal("valid fanout blocked")
	}
}

func TestForwardersEncryptedUndoAndPermissions(t *testing.T) {
	dir := t.TempDir()
	r := Repository{Account: Account{Identity: Identity{Name: "alice", UID: 1001, GID: 1001}, ID: token()}, Key: filepath.Join(dir, "key"), Work: dir}
	must(t, os.WriteFile(r.Key, []byte(token()), 0600))
	id := token()
	h := forwardHistory{After: token(), Rules: []forwardRule{{"owner@shop.test", "private@other.test"}}}
	must(t, r.saveForwardUndo(id, h))
	recovered, err := r.loadForwardUndo(id)
	must(t, err)
	if recovered.After != h.After || !slices.Equal(recovered.Rules, h.Rules) {
		t.Fatal(recovered)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "forwardundo-"+id))
	must(t, err)
	var data []byte
	must(t, json.Unmarshal(raw, &data))
	if bytes.Contains(data, []byte("private@other.test")) {
		t.Fatal("plaintext undo")
	}
	r2 := r
	r2.ID = token()
	if _, err = r2.loadForwardUndo(id); err != invalid {
		t.Fatal("other account")
	}
	other := token()
	must(t, writeJSON(filepath.Join(dir, "forwardundo-"+other), data))
	if _, err = r.loadForwardUndo(other); err != invalid {
		t.Fatal("job substitution")
	}
	data[0] ^= 1
	must(t, writeJSON(filepath.Join(dir, "forwardundo-"+other), data))
	if _, err = r.loadForwardUndo(other); err != invalid {
		t.Fatal("tampered undo")
	}
	tenant, err := openTenant(r)
	must(t, err)
	now := time.Now()
	j := Job{ID: id, Action: "restoreForwarders", State: "Completed", UID: 1001, ForwardKinds: forwardGrants{Address: true}, Finished: now}
	s := State{Jobs: []Job{j}, MailRecovery: true, Points: []Point{{Partial: true, Parts: []string{"forwarders"}, ForwardIndex: true}}}
	if _, err = tenant.forwardUndo(s, id, 1001, now); err != denied || len(tenant.visiblePoints(1001, s)) != 0 {
		t.Fatal("mailbox grant leaked forwarders")
	}
	s.ForwardRecovery = true
	if _, err = tenant.forwardUndo(s, id, 1001, now); err != nil || len(tenant.visiblePoints(1001, s)) != 1 || len(tenant.visiblePoints(1002, s)) != 0 {
		t.Fatal("visibility")
	}
	if _, err = tenant.forwardUndo(s, id, 0, now); err != denied {
		t.Fatal("other operator")
	}
	if _, err = tenant.forwardUndo(s, id, 1001, now.Add(24*time.Hour)); err != missing {
		t.Fatal("expiry")
	}
	if !(Job{Stage: "applyForwarders"}).committing() {
		t.Fatal("cancellable after write started")
	}
	j.outcome(now, nil, forwardUnverified)
	if !j.Unconfirmed || j.State != "Partial" || j.retryable(forwardUnverified) {
		t.Fatal("uncertain mutation")
	}
	j.outcome(now, nil, forwardChanged)
	if j.State != "Conflict" {
		t.Fatal("stale plan")
	}
	s.DomainForwardRecovery = true
	policy := portable(s)
	must(t, policy.validate(r.Account))
	if !errors.Is(policy.validate(Account{Directory: "/srv/lab"}), invalid) {
		t.Fatal("directory grant")
	}
	resume := policy.resume(now, nil, token())
	if !resume.ForwardRecovery || !resume.DomainForwardRecovery || len(resume.Jobs) != 0 {
		t.Fatal("invalid import")
	}
}

func TestForwardersBatchIsCompleteAndScoped(t *testing.T) {
	v := sampleForwarders()
	domains := []string{"", "shop.test", "other.test"}
	none := forwardResponse{Status: 1, Data: []forwardRow{}}
	address := forwardResponse{Status: 1, Data: []forwardRow{{"a@shop.test", "b@other.test"}}}
	for _, results := range [][]forwardResponse{
		{none, address},
		{none, none, address},
		{none, address, {Status: 0, Data: []forwardRow{}}},
		{none, address, {Status: 1}},
		{none, address, {Status: 1, Errors: []json.RawMessage{json.RawMessage(`"failure"`)}, Data: []forwardRow{}}},
	} {
		v = sampleForwarders()
		if err := v.collectBatch(domains, results); err != forwardUnavailable {
			t.Fatal("untrusted response accepted", err)
		}
	}
	v = sampleForwarders()
	must(t, v.collectBatch(domains, []forwardResponse{none, address, none}))
	if len(v.Rules) != 1 || v.Rules[0].To != "b@other.test" {
		t.Fatal("lost address")
	}
}

func TestForwardersInterruptedChangesNeverReplay(t *testing.T) {
	for _, action := range []string{"restoreForwarders", "undoForwarders"} {
		t.Run(action, func(t *testing.T) {
			r := Repository{Account: Account{Identity: Identity{Name: "alice", UID: 1001, GID: 1001}, ID: token()}, Work: t.TempDir()}
			j := Job{ID: token(), UID: 1001, Action: action, Stage: "applyForwarders", State: "Running", Attempt: 1, RetryLimit: 3, DelaySeconds: 60,
				Forward: &forwardSelection{Revision: token(), Selected: []int{1}, Confirm: true}}
			tnt, err := openTenant(r)
			must(t, err)
			must(t, tnt.save(State{Jobs: []Job{j}, ForwardRecovery: true}))
			tnt.cancel = func() { t.Fatal("write interrupted by cancel") }
			if err = tnt.request(Request{ID: j.ID, Action: "cancel"}, 1001, "Account", time.Now()); err != busy {
				t.Fatal("cancel reached committed change", err)
			}
			for range 2 {
				tnt, err = openTenant(r)
				must(t, err)
				state := tnt.view()
				got := state.Jobs[0]
				if !got.Unconfirmed || got.State != "Interrupted" || got.Problem == "" || got.ready(time.Now()) || state.active() {
					t.Fatal("unsafe interrupted state")
				}
				if err = tnt.request(Request{ID: j.ID, Action: "retryNow"}, 0, "Administrator", time.Now()); err != missing {
					t.Fatal("replayed interrupted change")
				}
				if _, err = tnt.forwardUndo(state, j.ID, j.UID, time.Now()); err == nil {
					t.Fatal("allowed blind undo")
				}
			}
		})
	}
}
