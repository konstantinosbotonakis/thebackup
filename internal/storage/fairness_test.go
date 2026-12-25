package storage

import (
	"testing"

	"thebackup/internal/system"
)

func TestNames(t *testing.T) {
	for _, ok := range []string{"homedir/\xe1\xf1\xf7\xe5\xdf\xef.html", "a\\b", "two\nlines", "..x", "a/..b"} {
		if !system.SafeName(ok) {
			t.Errorf("refused %q", ok)
		}
		if shown := ShownName(ok); !system.ValidPath(shown) {
			t.Errorf("%q is shown as %q", ok, shown)
		}
	}
	for _, bad := range []string{"", ".", "..", "../x", "/x", "a//b", "a/./b", "a/../b", "a/", "a\x00b"} {
		if system.SafeName(bad) {
			t.Errorf("accepted %q", bad)
		}
	}
}
