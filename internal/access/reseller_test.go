package access

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thebackup/internal/account"
)

func TestResellerRules(t *testing.T) {
	var p ResellerPolicy
	script, err := os.ReadFile(filepath.Join("..", "..", "panel", "reseller.js"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, key := range account.ResellerKeys {
		if seen[key] || !strings.Contains(string(script), key+":") {
			t.Fatalf("missing label or duplicate permission %q", key)
		}
		seen[key] = true
		if got, want := p.Allows(nil, key, false), key == "browse" || key == "download" || key == "copy"; got != want {
			t.Fatalf("unexpected built-in default %q", key)
		}
		for _, tc := range []struct {
			global, local string
			want          bool
		}{
			{"allow", "", true}, {"allow", "deny", false}, {"deny", "", false}, {"deny", "allow", true}, {"never", "", false}, {"never", "allow", false},
		} {
			policy := ResellerPolicy{Defaults: account.ResellerRules{key: tc.global}}
			if key == "mysqlReplace" || key == "postgresReplace" {
				policy.Defaults[strings.TrimSuffix(key, "Replace")+"Restore"] = "allow"
			}
			if key == "mailRestrictions" {
				policy.Defaults["mailboxes"] = "allow"
			}
			overrides := account.ResellerRules{}
			if tc.local != "" {
				overrides[key] = tc.local
			}
			if got := policy.Allows(overrides, key, true); got != tc.want {
				t.Errorf("%s %+v got %v", key, tc, got)
			}
		}
	}
	if !p.Allows(nil, "backup", true) || p.Allows(nil, "admin", true) {
		t.Fatal("unrecognized permission or on-demand access")
	}
	for _, bad := range []account.ResellerRules{{"admin": "allow"}, {"mail": "yes"}, {"mail": ""}} {
		if bad.Valid(true) || bad.Valid(false) {
			t.Fatal(bad)
		}
	}
	p.Defaults = account.ResellerRules{"browse": "never"}
	if !p.Defaults.Valid(true) || p.Defaults.Valid(false) {
		t.Fatal("never is global only")
	}
	for _, key := range []string{"copy", "download", "original"} {
		if p.Allows(account.ResellerRules{key: "allow"}, key, true) {
			t.Fatal(key)
		}
	}
}
