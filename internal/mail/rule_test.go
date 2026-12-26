package mail

import (
	"strings"
	"testing"

	"thebackup/internal/plan"
	"thebackup/internal/testkit"
)

func TestRoutingDefaults(t *testing.T) {
	for raw, method := range map[string]string{"alice": "system", "bob": "", ":blackhole:": "blackhole", ":fail:": "fail", ":fail: Unknown address": "fail", `":fail: Unknown address"`: "fail", ":fail:Unknown address": "fail", `":blackhole:"`: "blackhole", `"|/home/alice/command"`: "", `":fail: a" "b"`: "", "Desk@remote.test": "fwd", "|/home/alice/command": "", ":fail: $address": "", ":fail: rejected, other@remote.test": "", ":fail: Rejected:forward": "", "other\n@test.test": "", "/dev/null": "", "a@x.test,b@y.test": ""} {
		r, ok := (defaultRow{"example.test", raw}).route("alice")
		if ok != (method != "") {
			t.Fatal(raw)
		}
		if !ok {
			continue
		}
		fn, args, err := r.Params(plan.DefaultAddresses, "alice", true)
		testkit.Must(t, err)
		if fn != "set_default_address" || args["domain"] != "example.test" || args["fwdopt"] != method || args["pipefwd"] != "" {
			t.Fatal(args)
		}
		if strings.Contains(raw, "Unknown") && args["failmsgs"] != "Unknown address" {
			t.Fatal(args)
		}
	}
	for _, rows := range [][]defaultRow{nil, {{"foreign.test", "alice"}}, {{"example.test", "alice"}, {"example.test", ":fail:"}}} {
		v := RouteLive{Domains: map[string]bool{"example.test": true}, Lists: map[string][]RouteSlot{}}
		if v.defaults(rows, "alice") == nil {
			t.Fatal("invalid default address inventory")
		}
	}
}

// A restore replaced a default address that led to a missing mailbox. The way
// back is what the account had a moment ago, and the other domains need it too.
func TestUndoOfADefaultToAMissingMailbox(t *testing.T) {
	v := RouteLive{
		Domains: map[string]bool{"a.test": true, "b.test": true}, Boxes: map[string]bool{"info@a.test": true}, Forwarded: map[string]bool{},
		Lists: map[string][]RouteSlot{"a.test": {{Route: Route{Scope: "a.test", Method: "blackhole"}}}, "b.test": {{Route: Route{Scope: "b.test", Method: "system"}}}},
	}
	index := RouteIndex{Kind: plan.DefaultAddresses, Domains: []string{"a.test", "b.test"}, Entries: []Route{
		{Scope: "a.test", Method: "fwd", Destination: "gone@a.test"}, {Scope: "b.test", Method: "fwd", Destination: "far@external.test"},
	}}
	if rows := v.CompareRouting(index, false).Rows; rows[0].Issue == "" || rows[1].Issue != "" {
		t.Fatal("a restore must not lead to a missing mailbox", rows)
	}
	index.Domains = nil
	if rows := v.CompareRouting(index, true).Rows; rows[0].Issue != "" || !rows[0].Replace || rows[1].Issue != "" || !rows[1].External {
		t.Fatal("undo refused", rows)
	}
	// Somebody restored it already.
	v.Lists["a.test"][0].Route = index.Entries[0]
	if v.CompareRouting(index, true).Rows[0].Issue == "" {
		t.Fatal("undo without a change")
	}
}
