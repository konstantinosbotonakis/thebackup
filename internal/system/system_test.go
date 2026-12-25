package system

import (
	"archive/tar"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thebackup/internal/testkit"
)

func TestExtraction(t *testing.T) {
	t.Chdir(t.TempDir())
	const folder = "TheBackup-sample"
	testkit.Must(t, Extract(strings.NewReader("first"), folder, "file", "homedir/config.php"))
	if err := Extract(strings.NewReader("second"), folder, "file", "homedir/config.php"); err == nil {
		t.Fatal("overwritten")
	}
	for i, entry := range []tar.Header{
		{Name: "../escape"}, {Name: "/outside"}, {Name: "homedir/site/../../escape"}, {Name: "wrong/target"},
		{Name: "homedir/site/link", Typeflag: tar.TypeSymlink, Linkname: "/etc"},
		{Name: "homedir/site/hard", Typeflag: tar.TypeLink, Linkname: "elsewhere"},
		{Name: "homedir/site/dev", Typeflag: tar.TypeChar},
	} {
		var buf bytes.Buffer
		w := tar.NewWriter(&buf)
		testkit.Must(t, w.WriteHeader(&entry))
		testkit.Must(t, w.Close())
		dest := folder + string(rune('a'+i))
		err := Extract(&buf, dest, "dir", "homedir/site")
		if entry.Typeflag != 0 {
			if !errors.Is(err, Omitted) {
				t.Fatalf("expected partial warning, got %v", err)
			}
			if _, err = os.Lstat(filepath.Join(dest, strings.TrimPrefix(entry.Name, "homedir/"))); !os.IsNotExist(err) {
				t.Fatal("special file extracted")
			}
		} else if err == nil {
			t.Errorf("accepted %q", entry.Name)
		}
	}
	if _, err := os.Stat("escape"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("escaped")
	}
}
