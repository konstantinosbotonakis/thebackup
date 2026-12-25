package mail

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thebackup/internal/plan"
	"thebackup/internal/testkit"
)

// No line of an alias file may become a rule for somebody else's address, and
// an undo must lead back to exactly the same rules.
func FuzzForwarders(f *testing.F) {
	f.Add("sales@shop.test", "a@far.test, B@far.test", "x@shop.test", "|run")
	f.Add("*", ":fail: a@far.test", "Sales@Shop.test", "sales@shop.test,c@far.test")
	f.Add("a@other.test", "\"|/bin/x a@b.test\"", "a@shop.test", "b@far.test,b@far.test")
	f.Fuzz(func(t *testing.T, from1, to1, from2, to2 string) {
		v := sampleForwarders()
		if v.collect([]forwardRow{{from1, to1}, {from2, to2}}, "shop.test") != nil || v.settle() != nil {
			return
		}
		for i, r := range v.Rules {
			if !strings.HasSuffix(r.From, "@shop.test") || !r.valid() || strings.ContainsAny(r.From+r.To, " \n,|:\"\\") || i > 0 && orderForward(v.Rules[i-1], r) >= 0 {
				t.Fatal(v.Rules)
			}
		}
		added := ForwardRule{"new@shop.test", "new@far.test"}
		for _, r := range v.Rules {
			if r == added {
				return
			}
		}
		if v.Changed(added, false).Changed(added, true).Fingerprint() != v.Fingerprint() {
			t.Fatal("undo differs")
		}
	})
}

// A rule from a customer reaches cPanel as plain values, never as an Exim
// expression, a program or a second line.
func FuzzMailRules(f *testing.F) {
	f.Add(`":fail: No such user"`, "Name", "$header_subject:", "contains", "Offer", "deliver", "a@far.test")
	f.Add("alice", "a/b", "$message_body", "matches", "${run{x}}", "pipe", "|/bin/x")
	f.Add(":fail:x", "Τιμή", "$h_x-Spam-Score:", "is above", "-5", "fail", "no, thanks")
	f.Fuzz(func(t *testing.T, target, name, part, match, value, action, dest string) {
		check := func(r Route, k plan.RouteKind) {
			for _, undo := range []bool{false, true} {
				_, params, err := r.Params(k, "alice", undo)
				testkit.Must(t, err)
				for key, value := range params {
					if strings.ContainsAny(value, "\"\\{}|`\r\n\x00") || !strings.HasPrefix(key, "part") && strings.Contains(value, "$") {
						t.Fatalf("%s=%q", key, value)
					}
				}
			}
		}
		if r, ok := (defaultRow{"shop.test", target}).route("alice"); ok {
			check(r, plan.DefaultAddresses)
		}
		row := FilterRow{FilterName: name, Enabled: "1", Rules: []Predicate{{part, match, "", value}}, Actions: []Action{{action, dest}}}
		if r, ok := row.route(plan.GlobalFilters, "alice", "alice"); ok {
			check(r, plan.GlobalFilters)
		}
	})
}

func FuzzSubscriptions(f *testing.F) {
	f.Add("V\t2\n\nTrash\nTrash\tOld\nProjects\tTrash\n")
	f.Add("INBOX\nSpam.2025\nSpamhaus")
	f.Fuzz(func(t *testing.T, content string) {
		path := filepath.Join(t.TempDir(), "subscriptions")
		testkit.Must(t, os.WriteFile(path, []byte(content), 0600))
		if FilterSubscriptions(path, ".") != nil {
			return
		}
		after, err := os.ReadFile(path)
		testkit.Must(t, err)
		sep := "."
		if strings.HasPrefix(content, "V\t2\n") {
			sep = "\t"
		}
		var want strings.Builder
		for _, line := range strings.SplitAfter(content, "\n") {
			if !JunkFolder(strings.TrimRight(line, "\r\n"), sep) {
				want.WriteString(line)
			}
		}
		if string(after) != want.String() {
			t.Fatalf("%q became %q", content, after)
		}
	})
}
