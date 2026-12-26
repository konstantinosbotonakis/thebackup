package system

import (
	"archive/tar"
	"bytes"
	"errors"
	"os"
	"os/exec"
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

// Some programs run as the account and could send without end.
func TestOutputLimit(t *testing.T) {
	for _, limit := range []int{0, 1 << 20} {
		out := Bounded{Limit: limit}
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", "head -c 40000000 /dev/zero")
		cmd.Stdout = &out
		err := cmd.Run()
		if err == nil || !out.Full || out.Len() > 32<<20 || limit > 0 && out.Len() > limit {
			t.Fatal("the output of a program has no limit", limit, out.Len(), err)
		}
	}
}
