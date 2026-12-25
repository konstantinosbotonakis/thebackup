package account

import (
	"archive/tar"
	"bytes"
	"testing"

	"thebackup/internal/testkit"
)

func TestAccountRecoveryArchive(t *testing.T) {
	for _, tc := range []struct {
		name, cp   string
		home, want bool
	}{
		{"complete", "cp/alice", true, true}, {"foreign", "cp/bob", true, false}, {"missing", "", true, false},
		{"no home", "cp/alice", false, false}, {"path", "cp/../alice", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			tw := tar.NewWriter(&b)
			for _, d := range []string{"", "cp/", "homedir/"} {
				if d == "homedir/" && !tc.home {
					continue
				}
				testkit.Must(t, tw.WriteHeader(&tar.Header{Name: "cpmove-alice/" + d, Typeflag: tar.TypeDir}))
			}
			if tc.cp != "" {
				testkit.Must(t, tw.WriteHeader(&tar.Header{Name: "cpmove-alice/" + tc.cp, Typeflag: tar.TypeReg, Size: 1}))
				_, err := tw.Write([]byte("X"))
				testkit.Must(t, err)
			}
			testkit.Must(t, tw.Close())
			err := CheckAccountPackage(&b, "alice")
			if (err == nil) != tc.want {
				t.Fatal(err)
			}
		})
	}
}

// Whoever controls the storage place can put any archive in it.
func TestForgedAccountPackage(t *testing.T) {
	entry := func(name string, kind byte, link string, mode int64) tar.Header {
		return tar.Header{Name: "cpmove-alice/" + name, Typeflag: kind, Linkname: link, Mode: mode}
	}
	build := func(extra ...tar.Header) error {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		for _, d := range []string{"", "cp/", "homedir/"} {
			testkit.Must(t, tw.WriteHeader(&tar.Header{Name: "cpmove-alice/" + d, Typeflag: tar.TypeDir}))
		}
		testkit.Must(t, tw.WriteHeader(&tar.Header{Name: "cpmove-alice/cp/alice", Typeflag: tar.TypeReg, Size: 1}))
		_, err := tw.Write([]byte("X"))
		testkit.Must(t, err)
		for _, h := range extra {
			testkit.Must(t, tw.WriteHeader(&h))
		}
		testkit.Must(t, tw.Close())
		return CheckAccountPackage(&b, "alice")
	}
	testkit.Must(t, build(entry("homedir/access-logs", tar.TypeSymlink, "/etc/apache2/logs/domlogs/alice", 0777), entry("homedir/\xe1.html", tar.TypeReg, "", 0644)))
	for name, bad := range map[string][]tar.Header{
		"link beside the home": {entry("mysql.sql", tar.TypeSymlink, "/etc/shadow", 0777)},
		"folder link":          {entry("mysql", tar.TypeSymlink, "/root", 0777), entry("mysql/x.sql", tar.TypeReg, "", 0600)},
		"written through link": {entry("homedir/x", tar.TypeSymlink, "/etc", 0777), entry("homedir/x/cron.d", tar.TypeReg, "", 0600)},
		"link replaced":        {entry("homedir/x", tar.TypeSymlink, "/etc/passwd", 0777), entry("homedir/x", tar.TypeReg, "", 0600)},
		"hard link":            {entry("homedir/passwd", tar.TypeLink, "/etc/passwd", 0644)},
		"program of its owner": {entry("homedir/su", tar.TypeReg, "", 04755)},
		"device":               {entry("homedir/disk", tar.TypeBlock, "", 0600)},
		"odd name beside home": {entry("mysql/a\nb.sql", tar.TypeReg, "", 0600)},
	} {
		if build(bad...) == nil {
			t.Errorf("accepted: %s", name)
		}
	}
}
