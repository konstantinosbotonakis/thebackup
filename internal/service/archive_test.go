package service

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

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/recovery"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func archiveFixture(t *testing.T) (storage.Repository, string) {
	t.Helper()
	bin := os.Getenv("TEST_RESTIC")
	if bin == "" {
		t.Skip("requires restic")
	}
	root := t.TempDir()
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice"}, ID: system.Token(), Repo: filepath.Join(root, "primary")}, Work: root, Restic: bin, Key: filepath.Join(root, "key")}
	testkit.Must(t, os.WriteFile(r.Key, []byte(system.Token()), 0600))
	testkit.Must(t, r.Run(t.Context(), root, nil, "init"))
	dir := filepath.Join(root, "stage")
	for _, file := range []string{"homedir/public_html/index.php", "homedir/public_html/cache/temp", "homedir/.hidden", "homedir/mail/a", "mysql/alice_shop.sql", "mysql/bob_other.sql", "mysql.sql", "thebackup-ftp.json", "thebackup-forwarders.json"} {
		name := filepath.Join(dir, file)
		testkit.Must(t, os.MkdirAll(filepath.Dir(name), 0700))
		testkit.Must(t, os.WriteFile(name, []byte(file), 0640))
	}
	testkit.Must(t, os.Symlink("public_html/index.php", filepath.Join(dir, "homedir", "link")))
	testkit.Must(t, os.Mkdir(filepath.Join(dir, "homedir", "empty"), 0700))
	return r, dir
}

func archiveMembers(t *testing.T, f string) map[string]string {
	t.Helper()
	in, err := os.Open(f)
	testkit.Must(t, err)
	defer in.Close()
	var reader io.Reader = in
	if strings.HasSuffix(f, ".gz") {
		gz, err := gzip.NewReader(in)
		testkit.Must(t, err)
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
		testkit.Must(t, err)
		if _, ok := files[h.Name]; ok {
			t.Fatal("duplicate", h.Name)
		}
		data, err := io.ReadAll(tr)
		testkit.Must(t, err)
		if h.Typeflag == tar.TypeSymlink {
			data = []byte(h.Linkname)
		}
		files[h.Name] = string(data)
	}
	_, err = io.Copy(io.Discard, reader)
	testkit.Must(t, err)
	return files
}

func TestArchiveRoundTrip(t *testing.T) {
	r, dir := archiveFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	for _, format := range []plan.ArchiveFormat{plan.PlainTar, plan.GzipTar} {
		item := plan.BackupPlan{Scope: plan.CaptureScope{Format: format}}
		run := system.Token()
		testkit.Must(t, r.StoreRun(ctx, dir, "account", item, run))
		pts, err := r.Snapshots(ctx)
		testkit.Must(t, err)
		if len(pts) != map[plan.ArchiveFormat]int{plan.PlainTar: 1, plan.GzipTar: 2}[format] {
			t.Fatal("payload exposed", len(pts))
		}
		pt := pts[0]
		if !pt.Account || pt.Partial || pt.RunID != run || pt.Archive == nil || pt.Archive.Format != format || !system.Digest.MatchString(pt.Archive.Snapshot) || pt.Group != item.Group() {
			t.Fatalf("bad pair %+v", pt)
		}
		if !pt.ForwardIndex || !pt.FTPIndex {
			t.Fatal("missing recovery actions")
		}
		file, err := r.ExportArchive(ctx, pt, "")
		testkit.Must(t, err)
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
		out, err := r.Recover(ctx, pt.ID)
		testkit.Must(t, err)
		assertContent(t, filepath.Join(out, "homedir/.hidden"), "homedir/.hidden")
		if _, err = r.Recover(ctx, pt.Archive.Snapshot); err != refuse.Missing {
			t.Fatal("orphaned data surfaced")
		}
		corrupted := *pt.Archive
		corrupted.SHA256 = system.Token()
		if !errors.Is(r.ReadArchive(ctx, pt, corrupted, io.Discard), storage.ArchiveIncomplete) {
			t.Fatal("digest mismatch accepted")
		}
		t.Log(format, "archive bytes", pt.Archive.Bytes, "new packed bytes", pt.Added)
	}
	pts, err := r.Snapshots(ctx)
	testkit.Must(t, err)
	mirror := r
	mirror.Repo = filepath.Join(r.Work, "mirror")
	mirror.Key = filepath.Join(r.Work, "key2")
	testkit.Must(t, os.WriteFile(mirror.Key, []byte(system.Token()), 0600))
	mirror.Env = []string{"RESTIC_FROM_REPOSITORY=" + r.Repo, "RESTIC_FROM_PASSWORD_FILE=" + r.Key}
	testkit.Must(t, mirror.Run(ctx, r.Work, nil, "init", "--copy-chunker-params"))
	testkit.Must(t, mirror.Run(ctx, r.Work, nil, "copy", "--host", r.ID, "--tag", "ready"))
	copies, err := mirror.Snapshots(ctx)
	testkit.Must(t, err)
	testkit.Must(t, recovery.VerifyRebuild(pts, copies))
	for _, pt := range copies {
		if pt.Archive == nil || pt.Archive.Snapshot == "" {
			t.Fatal("missing archive on replica")
		}
		testkit.Must(t, mirror.ReadArchive(ctx, pt, *pt.Archive, io.Discard))
	}
	// Lose only the test mirror's newest tar payload. Recovery of files
	// must survive, while a complete rebuild or expiry must fail closed.
	testkit.Must(t, mirror.Run(ctx, r.Work, nil, "forget", copies[0].Archive.Snapshot))
	impaired, err := mirror.Snapshots(ctx)
	testkit.Must(t, err)
	if len(impaired) != 2 || impaired[0].Archive.Snapshot != "" || recovery.VerifyRebuild(impaired, pts) == nil || recovery.VerifyRebuild(pts, impaired) == nil {
		t.Fatal("missing archive accepted for rebuild")
	}
	if _, err = mirror.ExportArchive(ctx, impaired[0], ""); !errors.Is(err, storage.ArchiveIncomplete) {
		t.Fatal("missing archive served", err)
	}
	if _, err = job.Retain(ctx, mirror, job.State{Format: plan.GzipTar, Retention: plan.Retention{Last: 2}}); !errors.Is(err, storage.ArchiveIncomplete) {
		t.Fatal("expiry allowed on incomplete pair", err)
	}
	tree, err := mirror.Recover(ctx, impaired[0].ID)
	testkit.Must(t, err)
	assertContent(t, filepath.Join(tree, "homedir/.hidden"), "homedir/.hidden")
}

func TestArchiveScopedSelection(t *testing.T) {
	r, dir := archiveFixture(t)
	item := plan.BackupPlan{ID: system.Token(), Scope: plan.CaptureScope{Format: plan.GzipTar, Parts: []string{"home", "mysql"}, Include: []string{"public_html"}, Exclude: []string{"public_html/cache"}, MySQL: &plan.DatabaseFilter{Mode: "only", Names: []string{"alice_shop"}, Selected: []string{"alice_shop"}}}}
	ctx := t.Context()
	testkit.Must(t, r.StoreRun(ctx, dir, "account", item, system.Token()))
	pts, err := r.Snapshots(ctx)
	testkit.Must(t, err)
	if len(pts) != 1 || !pts[0].Partial || pts[0].Account || pts[0].SelectedDatabases != 1 {
		t.Fatal(pts)
	}
	pt := pts[0]
	file, err := r.ExportArchive(ctx, pt, "")
	testkit.Must(t, err)
	files := archiveMembers(t, file)
	if filepath.Base(file) != "partial-alice.tar.gz" || len(files) != 6 || files["partial-alice/mysql/alice_shop.sql"] != "mysql/alice_shop.sql" || files["partial-alice/homedir/public_html/index.php"] != "homedir/public_html/index.php" {
		t.Fatal(files)
	}
	temp, err := os.CreateTemp(r.Work, "home-*")
	testkit.Must(t, err)
	name, err := r.ArchiveTo(ctx, pt, plan.PlainTar, true, temp)
	testkit.Must(t, err)
	testkit.Must(t, temp.Close())
	home := archiveMembers(t, temp.Name())
	if name != "home-alice.tar" || len(home) != 3 || home["home-alice/public_html/index.php"] != "homedir/public_html/index.php" {
		t.Fatal(home)
	}
	if _, err = r.RestoreTree(ctx, pt.ID, "cpmove-alice", true); err == nil {
		t.Fatal("partial package used for disaster recovery")
	}
}

func TestArchivePolicies(t *testing.T) {
	p := plan.BackupPlan{Name: "Nightly", Scope: plan.CaptureScope{Format: plan.GzipTar, Parts: []string{"home"}}}
	plans, err := plan.ChangePlan(nil, p, false)
	testkit.Must(t, err)
	v := job.Portable(job.State{Format: plan.PlainTar, Plans: plans})
	testkit.Must(t, v.Validate(account.Account{}))
	next := recovery.Resume(v, time.Now(), nil, system.Token())
	if next.Format != plan.PlainTar || next.Plans[0].Scope.Format != plan.GzipTar {
		t.Fatal("vault lost archive policy")
	}
	p = next.Plans[0]
	p.Scope.Format = plan.PlainTar
	if p.Group() == next.Plans[0].Group() {
		t.Fatal("format mixed retention")
	}
	p.Scope.Format = "zip"
	if p.Scope.Valid(false) {
		t.Fatal("unsupported format")
	}
	v.Format = "bad"
	if v.Validate(account.Account{}) == nil {
		t.Fatal("malformed vault accepted")
	}
	a := storage.ArchiveInfo{Format: plan.PlainTar, Bytes: 1234, SHA256: system.Token(), Source: system.Token()}
	for _, value := range []string{a.Tag() + ":junk", "tb-archive:zip:1:a:b", "tb-archive:tar:-1:" + a.SHA256 + ":" + a.Source} {
		if new(storage.Point).ReadTags([]string{"account", value}) == nil {
			t.Fatal("malformed tags")
		}
	}
	var pt storage.Point
	if pt.ReadTags([]string{"account", a.Tag(), a.Tag()}) == nil {
		t.Fatal("duplicate archive")
	}
	pt = storage.Point{Archive: &a, Partial: true, Parts: []string{"home"}}
	tenant := Tenant{}
	if tenant.visiblePoints(100, job.State{Points: []storage.Point{pt}})[0].Archive != nil {
		t.Fatal("private archive metadata leaked")
	}
}

func TestArchiveRetention(t *testing.T) {
	r, dir := archiveFixture(t)
	ctx := t.Context()
	keep := plan.Retention{Last: 2}
	p := plan.BackupPlan{Retention: keep, Scope: plan.CaptureScope{Format: plan.PlainTar}}
	testkit.Must(t, r.Backup(ctx, dir))
	for range 4 {
		testkit.Must(t, r.StoreRun(ctx, dir, "account", p, system.Token()))
	}
	points, err := r.Snapshots(ctx)
	testkit.Must(t, err)
	if len(points) != 5 {
		t.Fatal("catalogue", len(points))
	}
	pinned := points[3]
	after, err := job.RetainPlan(ctx, r, job.State{Notes: map[string]plan.Annotation{pinned.ID: {Pinned: true}}}, p)
	testkit.Must(t, err)
	if len(after) != 4 || !storage.HasPoint(after, pinned.ID) || !storage.HasPoint(after, points[4].ID) || storage.HasPoint(after, points[2].ID) {
		t.Fatal("wrong expiry")
	}
	var raw system.Bounded
	testkit.Must(t, r.Run(ctx, r.Work, &raw, "snapshots", "--json", "--tag", "ready"))
	var snapshots []struct{ ID string }
	testkit.Must(t, json.Unmarshal(raw.Bytes(), &snapshots))
	if len(snapshots) != 7 || slices.ContainsFunc(snapshots, func(p struct{ ID string }) bool { return p.ID == points[2].Archive.Snapshot }) {
		t.Fatal("payload not expired with recovery point")
	}
}

func TestArchiveRejectedLeavesNoDraft(t *testing.T) {
	r, dir := archiveFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	testkit.Must(t, r.Backup(ctx, dir))
	before, err := r.Snapshots(ctx)
	testkit.Must(t, err)
	// Reject the first member while restic is still writing a large
	// following member. A broken stdout pipe can prevent lock cleanup.
	testkit.Must(t, os.Symlink("/outside", filepath.Join(dir, "0-unsafe")))
	testkit.Must(t, os.WriteFile(filepath.Join(dir, "z-remaining"), make([]byte, 2<<20), 0600))
	err = r.StoreRun(ctx, dir, "account", plan.BackupPlan{Scope: plan.CaptureScope{Format: plan.PlainTar}}, system.Token())
	if !errors.Is(err, storage.ArchiveUnsafe) {
		t.Fatal("unsafe link", err)
	}
	var raw system.Bounded
	testkit.Must(t, r.Run(ctx, r.Work, &raw, "snapshots", "--json"))
	var all []struct{ ID string }
	testkit.Must(t, json.Unmarshal(raw.Bytes(), &all))
	if len(all) != 1 || all[0].ID != before[0].ID {
		var locks system.Bounded
		testkit.Must(t, r.Run(ctx, r.Work, &locks, "list", "locks"))
		t.Fatalf("expected only the original snapshot, found %d after %v; lock bytes %d", len(all), err, locks.Len())
	}
}

func TestArchiveQueuePermissions(t *testing.T) {
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice", UID: 22}}, Work: t.TempDir()}
	tnt, err := openTenant(r)
	testkit.Must(t, err)
	now := time.Now()
	pt := storage.Point{ID: system.Token(), Account: true}
	sql := storage.Point{ID: system.Token(), Partial: true, Parts: []string{"mysql"}}
	tnt.state.Points = []storage.Point{pt, sql}
	for _, q := range []Request{
		{Action: "downloadArchive", ID: pt.ID, Format: plan.GzipTar},
		{Action: "downloadArchive", ID: pt.ID, Format: plan.PlainTar, Path: "homedir/../mysql"},
		{Action: "downloadArchive", ID: pt.ID, Format: "zip", Path: "homedir"},
		{Action: "downloadArchive", ID: pt.ID, Path: "homedir"},
		{Action: "downloadArchive", ID: sql.ID, Format: plan.PlainTar, Path: "homedir"},
	} {
		if tnt.request(q, 22, "Account", now) == nil {
			t.Fatal("unsafe export", q)
		}
	}
	testkit.Must(t, tnt.request(Request{ID: pt.ID, Action: "downloadArchive", Format: plan.GzipTar, Path: "homedir"}, 22, "Account", now))
	j := tnt.view().Jobs[0]
	if j.Path != "homedir" || j.Format != plan.GzipTar || !tnt.view().RetentionNotes(now)[pt.ID].Pinned {
		t.Fatal(j)
	}
	j.State, j.Finished = "Completed", now
	tnt.state.Jobs = []job.Job{j}
	file := filepath.Join(r.Work, "download-"+j.ID)
	testkit.Must(t, os.WriteFile(file, []byte("temporary"), 0600))
	if _, _, err = tnt.download(j.ID, 23, now); err == nil {
		t.Fatal("foreign archive fetch")
	}
	if _, _, err = tnt.download(j.ID, 22, now.Add(job.Lifetime)); err == nil {
		t.Fatal("expired archive fetch")
	}
	tnt.expire(now.Add(job.Lifetime + time.Minute))
	if _, err = os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("expired archive left behind")
	}
}

func TestInterruptedArchiveStream(t *testing.T) {
	r, dir := archiveFixture(t)
	// Leave enough work after lock acquisition for both stream processes
	// to run concurrently, even with a fast cached repository.
	testkit.Must(t, os.WriteFile(filepath.Join(dir, "homedir", "big"), bytes.Repeat([]byte("abcd"), 16<<20), 0600))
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
					if system.Digest.MatchString(lock.Name()) {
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
	err := r.StoreRun(ctx, dir, "account", plan.BackupPlan{Scope: plan.CaptureScope{Format: plan.GzipTar}}, system.Token())
	cancel()
	if !<-observed || !errors.Is(err, context.Canceled) {
		t.Fatalf("did not cancel an active stream: %v", err)
	}
	var raw system.Bounded
	testkit.Must(t, r.Run(t.Context(), r.Work, &raw, "snapshots", "--json"))
	var pts []struct{ ID string }
	testkit.Must(t, json.Unmarshal(raw.Bytes(), &pts))
	locks, e := os.ReadDir(filepath.Join(r.Repo, "locks"))
	testkit.Must(t, e)
	if len(locks) > 0 || len(pts) > 0 {
		t.Fatalf("after cancelling encrypted stream: %d locks, %d snapshots, %v", len(locks), len(pts), err)
	}
}
