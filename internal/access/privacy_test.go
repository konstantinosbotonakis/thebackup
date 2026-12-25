package access

import (
	"strings"
	"testing"

	"thebackup/internal/system"
)

func TestNoticeValidity(t *testing.T) {
	p := ProviderNotices{Revision: system.Token()}
	if !p.Valid() || p.Active() {
		t.Fatal("empty notices must disable the gate")
	}
	for _, v := range []string{"plain text\nΔεδομένα", strings.Repeat("α", 3000)} {
		p.Policy = v
		if !p.Active() || !p.Valid() {
			t.Fatal("valid notice rejected")
		}
	}
	for _, v := range []string{"\u200B", "a\x00b", "a\rb", " a", strings.Repeat("α", 3001), "\xff"} {
		p.Policy = v
		if p.Valid() {
			t.Fatal("unexpected notice accepted")
		}
	}
	if (ProviderNotices{Policy: "Unversioned"}).Valid() {
		t.Fatal("unversioned policy")
	}
}
