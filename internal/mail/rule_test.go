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
