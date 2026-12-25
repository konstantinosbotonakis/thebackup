package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func archiveFixture(t *testing.T) (Repository, string) {
	t.Helper()
	bin := os.Getenv("TEST_RESTIC")
	if bin == "" {
		t.Skip("requires restic")
	}
	root := t.TempDir()
	r := Repository{Account: Account{Identity: Identity{Name: "alice"}, ID: token(), Repo: filepath.Join(root, "primary")}, Work: root, Restic: bin, Key: filepath.Join(root, "key")}
	must(t, os.WriteFile(r.Key, []byte(token()), 0600))
	must(t, r.run(t.Context(), root, nil, "init"))
	dir := filepath.Join(root, "stage")
	for _, file := range []string{"homedir/public_html/index.php", "homedir/public_html/cache/temp", "homedir/.hidden", "homedir/mail/a", "mysql/alice_shop.sql", "mysql/bob_other.sql", "mysql.sql", "thebackup-ftp.json", "thebackup-forwarders.json"} {
		name := filepath.Join(dir, file)
		must(t, os.MkdirAll(filepath.Dir(name), 0700))
		must(t, os.WriteFile(name, []byte(file), 0640))
	}
	must(t, os.Symlink("public_html/index.php", filepath.Join(dir, "homedir", "link")))
	must(t, os.Mkdir(filepath.Join(dir, "homedir", "empty"), 0700))
	return r, dir
}

func archiveMembers(t *testing.T, f string) map[string]string {
	t.Helper()
	in, err := os.Open(f)
	must(t, err)
	defer in.Close()
	var reader io.Reader = in
	if strings.HasSuffix(f, ".gz") {
		gz, err := gzip.NewReader(in)
		must(t, err)
		defer gz.Close()
		reader = gz
	}
	tr := tar.NewReader(reader)
	files := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		must(t, err)
		if _, ok := files[h.Name]; ok {
			t.Fatal("duplicate", h.Name)
		}
		data, err := io.ReadAll(tr)
		must(t, err)
		if h.Typeflag == tar.TypeSymlink {
			data = []byte(h.Linkname)
		}
		files[h.Name] = string(data)
	}
	_, err = io.Copy(io.Discard, reader)
	must(t, err)
	return files
}

func TestArchiveRoundTrip(t *testing.T) {
	r, dir := archiveFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	for _, format := range []archiveFormat{plainTar, gzipTar} {
		plan := BackupPlan{Scope: CaptureScope{Format: format}}
		run := token()
		must(t, r.storeRun(ctx, dir, "account", plan, run))
		pts, err := r.snapshots(ctx)
		must(t, err)
		if len(pts) != map[archiveFormat]int{plainTar: 1, gzipTar: 2}[format] {
			t.Fatal("payload exposed", len(pts))
		}
		pt := pts[0]
		if !pt.Account || pt.Partial || pt.RunID != run || pt.Archive == nil || pt.Archive.Format != format || !digest.MatchString(pt.Archive.Snapshot) || pt.Group != plan.group() {
			t.Fatalf("bad pair %+v", pt)
		}
		if !pt.ForwardIndex || !pt.FTPIndex {
			t.Fatal("missing recovery actions")
		}
		file, err := r.exportArchive(ctx, pt, "")
		must(t, err)
		if filepath.Base(file) != "cpmove-alice."+string(format) {
			t.Fatal(file)
		}
		files := archiveMembers(t, file)
		if files["cpmove-alice/homedir/public_html/index.php"] != "homedir/public_html/index.php" || files["cpmove-alice/mysql/alice_shop.sql"] != "mysql/alice_shop.sql" || files["cpmove-alice/homedir/link"] != "public_html/index.php" {
			t.Fatal(files)
		}
		if _, ok := files["cpmove-alice/homedir/empty/"]; !ok {
			t.Fatal("empty directory missing")
		}
		out, err := r.recover(ctx, pt.ID)
		must(t, err)
		assertContent(t, filepath.Join(out, "homedir/.hidden"), "homedir/.hidden")
		if _, err = r.recover(ctx, pt.Archive.Snapshot); err != missing {
			t.Fatal("orphaned data surfaced")
		}
		corrupted := *pt.Archive
		corrupted.SHA256 = token()
		if !errors.Is(r.readArchive(ctx, pt, corrupted, io.Discard), archiveIncomplete) {
			t.Fatal("digest mismatch accepted")
		}
		t.Log(format, "archive bytes", pt.Archive.Bytes, "new packed bytes", pt.Added)
	}
	pts, err := r.snapshots(ctx)
	must(t, err)
	mirror := r
	mirror.Repo = filepath.Join(r.Work, "mirror")
	mirror.Key = filepath.Join(r.Work, "key2")
	must(t, os.WriteFile(mirror.Key, []byte(token()), 0600))
	mirror.Env = []string{"RESTIC_FROM_REPOSITORY=" + r.Repo, "RESTIC_FROM_PASSWORD_FILE=" + r.Key}
	must(t, mirror.run(ctx, r.Work, nil, "init", "--copy-chunker-params"))
	must(t, mirror.run(ctx, r.Work, nil, "copy", "--host", r.ID, "--tag", "ready"))
	copies, err := mirror.snapshots(ctx)
	must(t, err)
	must(t, verifyRebuild(pts, copies))
	for _, pt := range copies {
		if pt.Archive == nil || pt.Archive.Snapshot == "" {
			t.Fatal("missing archive on replica")
		}
		must(t, mirror.readArchive(ctx, pt, *pt.Archive, io.Discard))
	}
	// Lose only the test mirror's newest tar payload. Recovery of files
	// must survive, while a complete rebuild or expiry must fail closed.
	must(t, mirror.run(ctx, r.Work, nil, "forget", copies[0].Archive.Snapshot))
	impaired, err := mirror.snapshots(ctx)
	must(t, err)
	if len(impaired) != 2 || impaired[0].Archive.Snapshot != "" || verifyRebuild(impaired, pts) == nil || verifyRebuild(pts, impaired) == nil {
		t.Fatal("missing archive accepted for rebuild")
	}
	if _, err = mirror.exportArchive(ctx, impaired[0], ""); !errors.Is(err, archiveIncomplete) {
		t.Fatal("missing archive served", err)
	}
	if _, err = mirror.retain(ctx, State{Format: gzipTar, Retention: Retention{Last: 2}}); !errors.Is(err, archiveIncomplete) {
		t.Fatal("expiry allowed on incomplete pair", err)
	}
	tree, err := mirror.recover(ctx, impaired[0].ID)
	must(t, err)
	assertContent(t, filepath.Join(tree, "homedir/.hidden"), "homedir/.hidden")
}

func TestArchiveScopedSelection(t *testing.T) {
	r, dir := archiveFixture(t)
	plan := BackupPlan{ID: token(), Scope: CaptureScope{Format: gzipTar, Parts: []string{"home", "mysql"}, Include: []string{"public_html"}, Exclude: []string{"public_html/cache"}, MySQL: &DatabaseFilter{Mode: "only", Names: []string{"alice_shop"}, selected: []string{"alice_shop"}}}}
	ctx := t.Context()
	must(t, r.storeRun(ctx, dir, "account", plan, token()))
	pts, err := r.snapshots(ctx)
	must(t, err)
	if len(pts) != 1 || !pts[0].Partial || pts[0].Account || pts[0].SelectedDatabases != 1 {
		t.Fatal(pts)
	}
	pt := pts[0]
	file, err := r.exportArchive(ctx, pt, "")
	must(t, err)
	files := archiveMembers(t, file)
	if filepath.Base(file) != "partial-alice.tar.gz" || len(files) != 6 || files["partial-alice/mysql/alice_shop.sql"] != "mysql/alice_shop.sql" || files["partial-alice/homedir/public_html/index.php"] != "homedir/public_html/index.php" {
		t.Fatal(files)
	}
	temp, err := os.CreateTemp(r.Work, "home-*")
	must(t, err)
	name, err := r.archiveTo(ctx, pt, plainTar, true, temp)
	must(t, err)
	must(t, temp.Close())
	home := archiveMembers(t, temp.Name())
	if name != "home-alice.tar" || len(home) != 3 || home["home-alice/public_html/index.php"] != "homedir/public_html/index.php" {
		t.Fatal(home)
	}
	if _, err = r.restoreTree(ctx, pt.ID, "cpmove-alice", true); err == nil {
		t.Fatal("partial package used for disaster recovery")
	}
}

func TestArchivePolicies(t *testing.T) {
	p := BackupPlan{Name: "Nightly", Scope: CaptureScope{Format: gzipTar, Parts: []string{"home"}}}
	plans, err := changePlan(nil, p, false)
	must(t, err)
	v := portable(State{Format: plainTar, Plans: plans})
	must(t, v.validate(Account{}))
	next := v.resume(time.Now(), nil, token())
	if next.Format != plainTar || next.Plans[0].Scope.Format != gzipTar {
		t.Fatal("vault lost archive policy")
	}
	p = next.Plans[0]
	p.Scope.Format = plainTar
	if p.group() == next.Plans[0].group() {
		t.Fatal("format mixed retention")
	}
	p.Scope.Format = "zip"
	if p.Scope.valid(false) {
		t.Fatal("unsupported format")
	}
	v.Format = "bad"
	if v.validate(Account{}) == nil {
		t.Fatal("malformed vault accepted")
	}
	a := archiveInfo{Format: plainTar, Bytes: 1234, SHA256: token(), Source: token()}
	for _, value := range []string{a.tag() + ":junk", "tb-archive:zip:1:a:b", "tb-archive:tar:-1:" + a.SHA256 + ":" + a.Source} {
		if new(Point).readTags([]string{"account", value}) == nil {
			t.Fatal("malformed tags")
		}
	}
	var pt Point
	if pt.readTags([]string{"account", a.tag(), a.tag()}) == nil {
		t.Fatal("duplicate archive")
	}
	pt = Point{Archive: &a, Partial: true, Parts: []string{"home"}}
	tenant := Tenant{}
	if tenant.visiblePoints(100, State{Points: []Point{pt}})[0].Archive != nil {
		t.Fatal("private archive metadata leaked")
	}
}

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
		must(t, tw.WriteHeader(&tar.Header{Name: item.name, Linkname: item.link, Typeflag: item.kind}))
		must(t, tw.Close())
		if err := packageTar(&b, io.Discard, "home-alice", Point{}, plainTar, true); !errors.Is(err, archiveUnsafe) {
			t.Fatalf("%v %v", item, err)
		}
	}
	// Names from old websites, and only below the home folder.
	for _, name := range []string{"homedir/\xe1\xf1\xf7\xe5\xdf\xef.html", "homedir/a\\b", "homedir/two\nlines"} {
		var in, out bytes.Buffer
		tw := tar.NewWriter(&in)
		must(t, tw.WriteHeader(&tar.Header{Name: "homedir/", Typeflag: tar.TypeDir}))
		must(t, tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg}))
		must(t, tw.WriteHeader(&tar.Header{Name: name + "-link", Linkname: name, Typeflag: tar.TypeSymlink}))
		must(t, tw.Close())
		must(t, packageTar(&in, &out, "home-alice", Point{}, plainTar, true))
		if tr := tar.NewReader(&out); true {
			_, err := tr.Next()
			must(t, err)
			h, err := tr.Next()
			must(t, err)
			if h.Name != "home-alice/"+strings.TrimPrefix(name, "homedir/") {
				t.Fatalf("%q became %q", name, h.Name)
			}
		}
		in.Reset()
		tw = tar.NewWriter(&in)
		must(t, tw.WriteHeader(&tar.Header{Name: strings.TrimPrefix(name, "homedir/"), Typeflag: tar.TypeReg}))
		must(t, tw.Close())
		if err := packageTar(&in, io.Discard, "cpmove-alice", Point{Account: true}, plainTar, false); err != archiveUnsafe {
			t.Fatalf("%q beside the home folder: %v", name, err)
		}
	}
	if err := streamArchive(func(w io.Writer) error { _, err := w.Write(make([]byte, 1024)); return err }, func(r io.Reader) error { return denied }); !errors.Is(err, denied) {
		t.Fatal(err)
	}
	if err := streamArchive(func(w io.Writer) error { return missing }, func(r io.Reader) error { _, err := io.ReadAll(r); return err }); !errors.Is(err, missing) {
		t.Fatal(err)
	}
	if err := packageTar(bytes.NewReader(nil), io.Discard, "cpmove-alice", Point{Account: true}, gzipTar, false); err != archiveIncomplete {
		t.Fatal("missing home accepted")
	}
}

func TestArchiveLinks(t *testing.T) {
	type entry struct{ name, link string }
	build := func(account bool, entries ...entry) error {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		files := int64(0)
		must(t, tw.WriteHeader(&tar.Header{Name: "homedir/", Typeflag: tar.TypeDir}))
		for _, e := range entries {
			h := &tar.Header{Name: e.name, Linkname: e.link, Typeflag: tar.TypeSymlink}
			if e.link == "" {
				h.Typeflag = tar.TypeReg
				files++
			}
			must(t, tw.WriteHeader(h))
		}
		must(t, tw.Close())
		return packageTar(&b, io.Discard, "cpmove-alice", Point{Account: account, Files: files}, plainTar, false)
	}
	// Links like the ones in every real home folder.
	must(t, build(true, entry{"homedir/access-logs", "/etc/apache2/logs/domlogs/alice"}, entry{"homedir/www", "public_html"}, entry{"homedir/up", "../../elsewhere"}, entry{"homedir/www2", ""}))
	must(t, build(false, entry{"current", "/srv/releases/9"}))
	for _, bad := range [][]entry{
		{{"homedir/out", "/etc"}, {"homedir/out/passwd", ""}},
		{{"homedir/out", "/etc"}, {"homedir/out/a/b", ""}},
		{{"homedir/out", "/etc"}, {"homedir/out", ""}},
		{{"cp", "/etc"}},
		{{"cp/alice", "/etc/shadow"}},
	} {
		if err := build(true, bad...); err != archiveUnsafe {
			t.Fatal(bad, err)
		}
	}
}

func TestArchiveRetention(t *testing.T) {
	r, dir := archiveFixture(t)
	ctx := t.Context()
	keep := Retention{Last: 2}
	p := BackupPlan{Retention: keep, Scope: CaptureScope{Format: plainTar}}
	must(t, r.backup(ctx, dir))
	for range 4 {
		must(t, r.storeRun(ctx, dir, "account", p, token()))
	}
	points, err := r.snapshots(ctx)
	must(t, err)
	if len(points) != 5 {
		t.Fatal("catalogue", len(points))
	}
	pinned := points[3]
	after, err := r.retainPlan(ctx, State{Notes: map[string]Annotation{pinned.ID: {Pinned: true}}}, p)
	must(t, err)
	if len(after) != 4 || !hasPoint(after, pinned.ID) || !hasPoint(after, points[4].ID) || hasPoint(after, points[2].ID) {
		t.Fatal("wrong expiry")
	}
	var raw bounded
	must(t, r.run(ctx, r.Work, &raw, "snapshots", "--json", "--tag", "ready"))
	var snapshots []struct{ ID string }
	must(t, json.Unmarshal(raw.Bytes(), &snapshots))
	if len(snapshots) != 7 || slices.ContainsFunc(snapshots, func(p struct{ ID string }) bool { return p.ID == points[2].Archive.Snapshot }) {
		t.Fatal("payload not expired with recovery point")
	}
}

func TestArchiveRejectedLeavesNoDraft(t *testing.T) {
	r, dir := archiveFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	must(t, r.backup(ctx, dir))
	before, err := r.snapshots(ctx)
	must(t, err)
	// Reject the first member while restic is still writing a large
	// following member. A broken stdout pipe can prevent lock cleanup.
	must(t, os.Symlink("/outside", filepath.Join(dir, "0-unsafe")))
	must(t, os.WriteFile(filepath.Join(dir, "z-remaining"), make([]byte, 2<<20), 0600))
	err = r.storeRun(ctx, dir, "account", BackupPlan{Scope: CaptureScope{Format: plainTar}}, token())
	if !errors.Is(err, archiveUnsafe) {
		t.Fatal("unsafe link", err)
	}
	var raw bounded
	must(t, r.run(ctx, r.Work, &raw, "snapshots", "--json"))
	var all []struct{ ID string }
	must(t, json.Unmarshal(raw.Bytes(), &all))
	if len(all) != 1 || all[0].ID != before[0].ID {
		var locks bounded
		must(t, r.run(ctx, r.Work, &locks, "list", "locks"))
		t.Fatalf("expected only the original snapshot, found %d after %v; lock bytes %d", len(all), err, locks.Len())
	}
}

func TestArchiveQueuePermissions(t *testing.T) {
	r := Repository{Account: Account{Identity: Identity{Name: "alice", UID: 22}}, Work: t.TempDir()}
	tnt, err := openTenant(r)
	must(t, err)
	now := time.Now()
	pt := Point{ID: token(), Account: true}
	sql := Point{ID: token(), Partial: true, Parts: []string{"mysql"}}
	tnt.state.Points = []Point{pt, sql}
	for _, q := range []Request{
		{Action: "downloadArchive", ID: pt.ID, Format: gzipTar},
		{Action: "downloadArchive", ID: pt.ID, Format: plainTar, Path: "homedir/../mysql"},
		{Action: "downloadArchive", ID: pt.ID, Format: "zip", Path: "homedir"},
		{Action: "downloadArchive", ID: pt.ID, Path: "homedir"},
		{Action: "downloadArchive", ID: sql.ID, Format: plainTar, Path: "homedir"},
	} {
		if tnt.request(q, 22, "Account", now) == nil {
			t.Fatal("unsafe export", q)
		}
	}
	must(t, tnt.request(Request{ID: pt.ID, Action: "downloadArchive", Format: gzipTar, Path: "homedir"}, 22, "Account", now))
	j := tnt.view().Jobs[0]
	if j.Path != "homedir" || j.Format != gzipTar || !tnt.view().retentionNotes(now)[pt.ID].Pinned {
		t.Fatal(j)
	}
	j.State, j.Finished = "Completed", now
	tnt.state.Jobs = []Job{j}
	file := filepath.Join(r.Work, "download-"+j.ID)
	must(t, os.WriteFile(file, []byte("temporary"), 0600))
	if _, _, err = tnt.download(j.ID, 23, now); err == nil {
		t.Fatal("foreign archive fetch")
	}
	if _, _, err = tnt.download(j.ID, 22, now.Add(lifetime)); err == nil {
		t.Fatal("expired archive fetch")
	}
	tnt.expire(now.Add(lifetime + time.Minute))
	if _, err = os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("expired archive left behind")
	}
}

func TestInterruptedArchiveStream(t *testing.T) {
	r, dir := archiveFixture(t)
	// Leave enough work after lock acquisition for both stream processes
	// to run concurrently, even with a fast cached repository.
	must(t, os.WriteFile(filepath.Join(dir, "homedir", "big"), bytes.Repeat([]byte("abcd"), 16<<20), 0600))
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	observed := make(chan bool, 1)
	go func() {
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				observed <- false
				return
			case <-ticker.C:
				locks, err := os.ReadDir(filepath.Join(r.Repo, "locks"))
				if err != nil {
					observed <- false
					cancel()
					return
				}
				count := 0
				for _, lock := range locks {
					if digest.MatchString(lock.Name()) {
						count++
					}
				}
				if count >= 2 {
					observed <- true
					cancel()
					return
				}
			}
		}
	}()
	err := r.storeRun(ctx, dir, "account", BackupPlan{Scope: CaptureScope{Format: gzipTar}}, token())
	cancel()
	if !<-observed || !errors.Is(err, context.Canceled) {
		t.Fatalf("did not cancel an active stream: %v", err)
	}
	var raw bounded
	must(t, r.run(t.Context(), r.Work, &raw, "snapshots", "--json"))
	var pts []struct{ ID string }
	must(t, json.Unmarshal(raw.Bytes(), &pts))
	locks, e := os.ReadDir(filepath.Join(r.Repo, "locks"))
	must(t, e)
	if len(locks) > 0 || len(pts) > 0 {
		t.Fatalf("after cancelling encrypted stream: %d locks, %d snapshots, %v", len(locks), len(pts), err)
	}
}
