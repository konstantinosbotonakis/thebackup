package main

import (
	"archive/tar"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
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
				must(t, tw.WriteHeader(&tar.Header{Name: "cpmove-alice/" + d, Typeflag: tar.TypeDir}))
			}
			if tc.cp != "" {
				must(t, tw.WriteHeader(&tar.Header{Name: "cpmove-alice/" + tc.cp, Typeflag: tar.TypeReg, Size: 1}))
				_, err := tw.Write([]byte("X"))
				must(t, err)
			}
			must(t, tw.Close())
			err := checkAccountPackage(&b, "alice")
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
			must(t, tw.WriteHeader(&tar.Header{Name: "cpmove-alice/" + d, Typeflag: tar.TypeDir}))
		}
		must(t, tw.WriteHeader(&tar.Header{Name: "cpmove-alice/cp/alice", Typeflag: tar.TypeReg, Size: 1}))
		_, err := tw.Write([]byte("X"))
		must(t, err)
		for _, h := range extra {
			must(t, tw.WriteHeader(&h))
		}
		must(t, tw.Close())
		return checkAccountPackage(&b, "alice")
	}
	must(t, build(entry("homedir/access-logs", tar.TypeSymlink, "/etc/apache2/logs/domlogs/alice", 0777), entry("homedir/\xe1.html", tar.TypeReg, "", 0644)))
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

func TestAccountRecoveryAdmission(t *testing.T) {
	a := Account{ID: token(), Identity: Identity{Name: "alice", UID: 1001}, Held: &recoveryHold{Snapshot: token()}}
	r := Repository{Account: a, Work: t.TempDir()}
	pt := Point{ID: token(), Account: true, Tree: token(), Bytes: 1}
	if !fullPackage(pt) {
		t.Fatal("missing full package")
	}
	partial := pt
	partial.Partial = true
	if fullPackage(partial) || fullPackage(Point{ID: pt.ID}) {
		t.Fatal("incomplete point")
	}
	pt.Archive = &archiveInfo{Format: plainTar}
	if fullPackage(pt) {
		t.Fatal("missing archive")
	}
	j := Job{ID: token(), Point: pt.ID, Action: "restoreMissing", State: "Running", Stage: "applyAccount", Attempt: 1}
	offline := Job{Action: "restoreMissing", State: "Running", Attempt: 1}
	offline.outcome(time.Now(), nil, nil)
	if offline.State != "Completed" {
		t.Fatalf("offline hook status: %s", offline.State)
	}
	if !j.committing() {
		t.Fatal("unsafe cancellation")
	}
	tenant := &Tenant{repo: r, state: State{Jobs: []Job{j}}}
	if tenant.changeJob(tenant.state, Request{ID: j.ID, Action: "cancel"}, 0, time.Now()) != busy {
		t.Fatal("cancelled handoff")
	}
	j.outcome(time.Now(), context.Canceled, context.Canceled)
	if !j.Unconfirmed || j.State != "Partial" || j.retryable(context.Canceled) {
		t.Fatal("unsafe retry", j)
	}
	j.outcome(time.Now(), nil, nil)
	if j.State != "Review" {
		t.Fatal("claimed complete recovery")
	}
	if _, err := os.Stat(filepath.Join(r.Work, "state.json")); !os.IsNotExist(err) {
		t.Fatal("live state written")
	}
}

func TestHoldRetainsPreviousState(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "state.json")
	must(t, os.WriteFile(path, []byte("original"), 0600))
	tag, err := fileDigest(path)
	must(t, err)
	id := token()
	if preserveAccountState(path, id, token()) == nil {
		t.Fatal("accepted changed history")
	}
	must(t, preserveAccountState(path, id, tag))
	must(t, preserveAccountState(path, id, tag))
	must(t, writeJSON(path, State{}))
	before, err := os.ReadFile(filepath.Join(d, "before-"+id))
	must(t, err)
	if string(before) != "original" {
		t.Fatal("prior state lost")
	}
}
