package mail

import (
	"encoding/json"
	"slices"
	"testing"

	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func sampleForwarders() ForwardLive {
	return ForwardLive{Domains: map[string]bool{"shop.test": true, "other.test": true}, Protected: map[string]bool{}}
}

func TestForwardersInventory(t *testing.T) {
	v := sampleForwarders()
	rows := []forwardRow{
		{"sales@shop.test", "list@shop.test, Person+orders@external.test"},
		{"*@shop.test", ":fail:"}, {"pipe@shop.test", "|some-app"}, {"drop@shop.test", ":blackhole:"},
		{"bad@shop.test", "legit@shop.test, |untrusted"}, {"system@shop.test", "root"},
	}
	testkit.Must(t, v.collect(rows, "shop.test"))
	if len(v.Rules) != 2 || v.Rules[1].To != "Person+orders@external.test" || v.Skipped != 5 || !v.Protected["pipe@shop.test"] {
		t.Fatal(v)
	}
	if v.collect([]forwardRow{{"sibling@other.test", "sink@shop.test"}}, "shop.test") != ForwardUnavailable {
		t.Fatal("cross-domain list")
	}
	if v.collect([]forwardRow{{"someone@unknown.test", "sink@shop.test"}}, "shop.test") != ForwardUnavailable {
		t.Fatal("foreign source")
	}
	if v.collect(nil, "shop.test") != ForwardUnavailable {
		t.Fatal("missing response")
	}
	testkit.Must(t, v.collect([]forwardRow{{"shop.test", "other.test"}}, ""))
	for _, r := range []ForwardRule{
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
	v.Rules = []ForwardRule{{"active@shop.test", "team@other.test"}, {"shop.test", "other.test"}}
	saved := ForwardIndex{Domains: []string{"shop.test", "old.test"}, Rules: []ForwardRule{
		{"active@shop.test", "team@other.test"}, {"active@shop.test", "sales@external.test"},
		{"b@shop.test", "sales@old.test"}, {"blocked@shop.test", "list@shop.test"},
		{"shop.test", "lost.test"}, {"other.test", "external.test"}, {"a@old.test", "one@shop.test"},
	}}
	grants := job.ForwardGrants{Address: true, Domain: true}
	p := ForwardPlan{Review: v.Compare(saved, grants, false), Live: v}
	p.Review.Revision = system.Token()
	a := p.Review.Rows
	if len(a) != 6 || a[0].Issue == "" || a[1].Issue != "" || !a[1].External || a[2].Issue == "" || a[3].Issue == "" || a[4].Issue == "" || !a[5].Domain {
		t.Fatal(a)
	}
	if len(v.Compare(saved, job.ForwardGrants{Address: true}, false).Rows) != 4 || len(v.Compare(saved, job.ForwardGrants{Domain: true}, false).Rows) != 2 {
		t.Fatal("grant crossover")
	}
	pick := &job.ForwardSelection{Revision: p.Review.Revision, Confirm: true, Selected: []int{5, 1}}
	if _, err := p.SelectRules(pick); err != refuse.Denied {
		t.Fatal("missing acknowledgements")
	}
	pick.External = true
	if _, err := p.SelectRules(pick); err != refuse.Denied {
		t.Fatal("domain-wide warning bypassed")
	}
	pick.Domain = true
	changes, err := p.SelectRules(pick)
	testkit.Must(t, err)
	if !slices.Equal(changes, []ForwardRule{a[1].ForwardRule, a[5].ForwardRule}) {
		t.Fatal(changes)
	}
	before := v.Fingerprint()
	updated := v.Changed(changes[0], false)
	if before == updated.Fingerprint() || v.Fingerprint() != before || updated.Changed(changes[0], true).Fingerprint() != before {
		t.Fatal("state mutation")
	}
	for _, bad := range [][]int{nil, {1, 1}, {-1}, {6}, {0}, {2}, {3}, {4}, make([]int, 33)} {
		pick.Selected = bad
		if _, err := p.SelectRules(pick); err == nil {
			t.Fatal("invalid selection accepted", bad)
		}
	}
	pick.Selected = []int{1}
	pick.Revision = system.Token()
	if _, err := p.SelectRules(pick); err != ForwardChanged {
		t.Fatal("stale revision accepted")
	}
	p.Undo = true
	pick.Revision = p.Review.Revision
	if _, err := p.SelectRules(pick); err != refuse.Invalid {
		t.Fatal("incomplete undo accepted")
	}
}

func TestForwardersCycle(t *testing.T) {
	for _, rules := range [][]ForwardRule{
		{{"a@shop.test", "b@shop.test"}, {"b@shop.test", "A@shop.test"}},
		{{"shop.test", "other.test"}, {"other.test", "shop.test"}},
		{{"a@shop.test", "a@other.test"}, {"other.test", "shop.test"}},
		{{"a@shop.test", "b@shop.test"}, {"b@shop.test", "c@other.test"}, {"other.test", "shop.test"}, {"c@shop.test", "a@shop.test"}},
	} {
		// It does not matter which of the rules comes last.
		for i := range rules {
			if !closesLoop(rules, rules[i:i+1]) {
				t.Fatal(rules, i)
			}
		}
	}
	fanout := []ForwardRule{{"a@shop.test", "b@shop.test"}, {"a@shop.test", "c@shop.test"}, {"b@shop.test", "c@shop.test"}, {"c@shop.test", "one@external.test"}}
	if closesLoop(fanout, fanout) {
		t.Fatal("valid fanout blocked")
	}
	// An address with its own forwarder does not use the one of its domain.
	own := []ForwardRule{{"a@shop.test", "x@external.test"}, {"shop.test", "other.test"}, {"a@other.test", "a@shop.test"}}
	if closesLoop(own, own) {
		t.Fatal("domain forwarder used for an address with its own")
	}
}

// Two people can send each other a copy. The mail server delivers both once.
// That must not keep other forwarders from coming back.
func TestForwardersBesideAnOldLoop(t *testing.T) {
	live := sampleForwarders()
	live.Rules = []ForwardRule{{"a@shop.test", "b@shop.test"}, {"b@shop.test", "a@shop.test"}}
	saved := ForwardIndex{Domains: []string{"other.test", "shop.test"}, Rules: []ForwardRule{
		{"c@shop.test", "a@shop.test"}, {"c@shop.test", "one@external.test"}, {"d@shop.test", "c@shop.test"}, {"other.test", "shop.test"},
	}}
	p := ForwardPlan{Review: live.Compare(saved, job.ForwardGrants{Address: true, Domain: true}, false), Live: live}
	p.Review.Revision = system.Token()
	choose := func(rows ...int) error {
		_, err := p.SelectRules(&job.ForwardSelection{Revision: p.Review.Revision, Confirm: true, External: true, Domain: true, Selected: rows})
		return err
	}
	testkit.Must(t, choose(0, 1, 2, 3))
	p.Live.Rules = append(p.Live.Rules, ForwardRule{"a@shop.test", "d@shop.test"})
	if err := choose(0, 2); err != ForwardLoop {
		t.Fatal("new loop accepted", err)
	}
	testkit.Must(t, choose(1, 2))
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
		if err := v.collectBatch(domains, results); err != ForwardUnavailable {
			t.Fatal("untrusted response accepted", err)
		}
	}
	v = sampleForwarders()
	testkit.Must(t, v.collectBatch(domains, []forwardResponse{none, address, none}))
	if len(v.Rules) != 1 || v.Rules[0].To != "b@other.test" {
		t.Fatal("lost address")
	}
}

func TestForwardersListedTwice(t *testing.T) {
	v := sampleForwarders()
	testkit.Must(t, v.collect([]forwardRow{{"b@shop.test", "x@far.test"}, {"a@shop.test", "x@far.test, x@far.test"}, {"A@shop.test", "x@far.test"}}, "shop.test"))
	testkit.Must(t, v.settle())
	if !slices.Equal(v.Rules, []ForwardRule{{"a@shop.test", "x@far.test"}, {"b@shop.test", "x@far.test"}}) {
		t.Fatal(v.Rules)
	}
	v = sampleForwarders()
	testkit.Must(t, v.collect([]forwardRow{{"shop.test", "far.test"}, {"shop.test", "other.test"}}, ""))
	if v.settle() != ForwardUnavailable {
		t.Fatal("two destinations for one domain")
	}
}
