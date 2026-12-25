package storage

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/testkit"
)

func TestArchivePathAndStreamSafety(t *testing.T) {
	for _, item := range []struct {
		name, link string
		kind       byte
	}{
		{"../escape", "", tar.TypeReg}, {"/root", "", tar.TypeReg}, {"homedir/.//file", "", tar.TypeReg},
		{"homedir/link", "", tar.TypeSymlink}, {"homedir\n/x", "", tar.TypeReg}, {"homedir/fifo", "", tar.TypeFifo}, {"other", "", tar.TypeReg},
	} {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		testkit.Must(t, tw.WriteHeader(&tar.Header{Name: item.name, Linkname: item.link, Typeflag: item.kind}))
		testkit.Must(t, tw.Close())
		if err := packageTar(&b, io.Discard, "home-alice", Point{}, plan.PlainTar, true); !errors.Is(err, ArchiveUnsafe) {
			t.Fatalf("%v %v", item, err)
		}
	}
	// Names from old websites, and only below the home folder.
	for _, name := range []string{"homedir/\xe1\xf1\xf7\xe5\xdf\xef.html", "homedir/a\\b", "homedir/two\nlines"} {
		var in, out bytes.Buffer
		tw := tar.NewWriter(&in)
		testkit.Must(t, tw.WriteHeader(&tar.Header{Name: "homedir/", Typeflag: tar.TypeDir}))
		testkit.Must(t, tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg}))
		testkit.Must(t, tw.WriteHeader(&tar.Header{Name: name + "-link", Linkname: name, Typeflag: tar.TypeSymlink}))
		testkit.Must(t, tw.Close())
		testkit.Must(t, packageTar(&in, &out, "home-alice", Point{}, plan.PlainTar, true))
		if tr := tar.NewReader(&out); true {
			_, err := tr.Next()
			testkit.Must(t, err)
			h, err := tr.Next()
			testkit.Must(t, err)
			if h.Name != "home-alice/"+strings.TrimPrefix(name, "homedir/") {
				t.Fatalf("%q became %q", name, h.Name)
			}
		}
		in.Reset()
		tw = tar.NewWriter(&in)
		testkit.Must(t, tw.WriteHeader(&tar.Header{Name: strings.TrimPrefix(name, "homedir/"), Typeflag: tar.TypeReg}))
		testkit.Must(t, tw.Close())
		if err := packageTar(&in, io.Discard, "cpmove-alice", Point{Account: true}, plan.PlainTar, false); err != ArchiveUnsafe {
			t.Fatalf("%q beside the home folder: %v", name, err)
		}
	}
	if err := streamArchive(func(w io.Writer) error { _, err := w.Write(make([]byte, 1024)); return err }, func(r io.Reader) error { return refuse.Denied }); !errors.Is(err, refuse.Denied) {
		t.Fatal(err)
	}
	if err := streamArchive(func(w io.Writer) error { return refuse.Missing }, func(r io.Reader) error { _, err := io.ReadAll(r); return err }); !errors.Is(err, refuse.Missing) {
		t.Fatal(err)
	}
	if err := packageTar(bytes.NewReader(nil), io.Discard, "cpmove-alice", Point{Account: true}, plan.GzipTar, false); err != ArchiveIncomplete {
		t.Fatal("missing home accepted")
	}
}

func TestArchiveLinks(t *testing.T) {
	type entry struct{ name, link string }
	build := func(account bool, entries ...entry) error {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		files := int64(0)
		testkit.Must(t, tw.WriteHeader(&tar.Header{Name: "homedir/", Typeflag: tar.TypeDir}))
		for _, e := range entries {
			h := &tar.Header{Name: e.name, Linkname: e.link, Typeflag: tar.TypeSymlink}
			if e.link == "" {
				h.Typeflag = tar.TypeReg
				files++
			}
			testkit.Must(t, tw.WriteHeader(h))
		}
		testkit.Must(t, tw.Close())
		return packageTar(&b, io.Discard, "cpmove-alice", Point{Account: account, Files: files}, plan.PlainTar, false)
	}
	// Links like the ones in every real home folder.
	testkit.Must(t, build(true, entry{"homedir/access-logs", "/etc/apache2/logs/domlogs/alice"}, entry{"homedir/www", "public_html"}, entry{"homedir/up", "../../elsewhere"}, entry{"homedir/www2", ""}))
	testkit.Must(t, build(false, entry{"current", "/srv/releases/9"}))
	for _, bad := range [][]entry{
		{{"homedir/out", "/etc"}, {"homedir/out/passwd", ""}},
		{{"homedir/out", "/etc"}, {"homedir/out/a/b", ""}},
		{{"homedir/out", "/etc"}, {"homedir/out", ""}},
		{{"cp", "/etc"}},
		{{"cp/alice", "/etc/shadow"}},
	} {
		if err := build(true, bad...); err != ArchiveUnsafe {
			t.Fatal(bad, err)
		}
	}
}
