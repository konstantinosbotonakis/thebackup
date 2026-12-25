package storage

import (
	"testing"
)

func TestPathBoundary(t *testing.T) {
	for _, p := range []string{"", "/homedir", "homedir/../mysql", "homedir//a", "homedir/a/..", "homedir/a\nb", "homedir2", "homedir/./a", "homedir/x\\y", "homedir/."} {
		if AllowedPath(22, "browse", p) {
			t.Errorf("accepted %q", p)
		}
	}
	if !AllowedPath(22, "browse", "homedir/website/[v1] ένα.php") {
		t.Fatal("valid filename rejected")
	}
}

func TestArchiveVisibility(t *testing.T) {
	for _, p := range []string{"mysql", "mysql/a.sql", "ssl", "cp", "cron", "dnszones/zone"} {
		for _, action := range []string{"download", "browse", "copy"} {
			if AllowedPath(22, action, p) || AllowedPath(0, action, p) != (action != "copy") {
				t.Fatalf("incorrect %s permission on %s", action, p)
			}
		}
	}
	for _, p := range []string{"../cp", "homedir/../cp", "//mysql", "/", "/homedir", "./homedir", "homedir/."} {
		if AllowedPath(0, "download", p) {
			t.Fatalf("invalid admin path %q", p)
		}
	}
}
