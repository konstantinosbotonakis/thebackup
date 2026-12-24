package main

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A repeatable local storage measurement. No live accounts or network.
func TestStoragePerformance(t *testing.T) {
	if os.Getenv("TEST_PERFORMANCE") != "1" {
		t.Skip("opt in with TEST_PERFORMANCE=1")
	}
	dir := t.TempDir()
	r := Repository{Account: Account{Identity: Identity{Name: "sample"}, ID: token(), Repo: filepath.Join(dir, "repo")}, Work: dir, Restic: os.Getenv("TEST_RESTIC"), Key: filepath.Join(dir, "key")}
	must(t, os.WriteFile(r.Key, []byte(token()), 0600))
	ctx := t.Context()
	must(t, r.run(ctx, dir, nil, "init"))
	src := filepath.Join(dir, "source")
	home := filepath.Join(src, "homedir")
	must(t, os.MkdirAll(home, 0700))
	rng := rand.NewChaCha8([32]byte{1})
	data := make([]byte, 64<<10)
	for i := range 1024 {
		_, err := rng.Read(data)
		must(t, err)
		must(t, os.WriteFile(filepath.Join(home, fmt.Sprint(i)), data, 0600))
	}
	start := time.Now()
	must(t, r.backup(ctx, src))
	full := time.Since(start)
	_, err := rng.Read(data)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(home, "0"), data, 0600))
	start = time.Now()
	must(t, r.backup(ctx, src))
	delta := time.Since(start)
	points, err := r.snapshots(ctx)
	must(t, err)
	if len(points) != 2 || points[0].Added >= points[1].Added/10 {
		t.Fatal("expected data reuse")
	}
	start = time.Now()
	out, err := r.recover(ctx, points[0].ID)
	must(t, err)
	elapsed := time.Since(start)
	restored, err := os.ReadFile(filepath.Join(out, "homedir", "0"))
	must(t, err)
	if !bytes.Equal(data, restored) {
		t.Fatal("updated file differs")
	}
	t.Logf("64 MiB, 1024 files. Initial %v (%d packed bytes), one change %v (%d packed bytes), verified recovery %v", full, points[1].Added, delta, points[0].Added, elapsed)
}

func TestArchiveCost(t *testing.T) {
	if os.Getenv("TEST_PERFORMANCE") != "1" {
		t.Skip("opt in with TEST_PERFORMANCE=1")
	}
	r, dir := archiveFixture(t)
	rng := rand.NewChaCha8([32]byte{42})
	random := make([]byte, 64<<10)
	text := bytes.Repeat([]byte("retail catalogue"), 4096)
	for i := range 256 {
		var data []byte
		if i%2 == 0 {
			_, err := rng.Read(random)
			must(t, err)
			data = random
		} else {
			data = text
		}
		must(t, os.WriteFile(filepath.Join(dir, "homedir", fmt.Sprint(i)), data, 0600))
	}
	for _, format := range []archiveFormat{"", plainTar, gzipTar} {
		start := time.Now()
		must(t, r.storeRun(t.Context(), dir, "account", BackupPlan{Scope: CaptureScope{Format: format}}, token()))
		elapsed := time.Since(start)
		pts, err := r.snapshots(t.Context())
		must(t, err)
		p := pts[0]
		if p.Archive == nil {
			if format != "" {
				t.Fatal("missing archive")
			}
			t.Logf("Initial incremental snapshot, %d bytes in %s, %d bytes packed", p.Bytes, elapsed, p.Added)
			continue
		}
		start = time.Now()
		dest, err := r.exportArchive(t.Context(), p, format)
		must(t, err)
		exportTime := time.Since(start)
		files := archiveMembers(t, dest)
		for i := range 256 {
			key := fmt.Sprint(i)
			b, err := os.ReadFile(filepath.Join(dir, "homedir", key))
			must(t, err)
			if files["cpmove-alice/homedir/"+key] != string(b) {
				t.Fatal("archive data differs", key)
			}
		}
		t.Logf("Same tree + %s archive %d bytes in %s, %d extra packed bytes, export %s", format, p.Archive.Bytes, elapsed, p.Added, exportTime)
	}
}
