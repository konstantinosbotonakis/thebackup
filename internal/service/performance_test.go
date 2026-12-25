package service

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"thebackup/internal/plan"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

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
			testkit.Must(t, err)
			data = random
		} else {
			data = text
		}
		testkit.Must(t, os.WriteFile(filepath.Join(dir, "homedir", fmt.Sprint(i)), data, 0600))
	}
	for _, format := range []plan.ArchiveFormat{"", plan.PlainTar, plan.GzipTar} {
		start := time.Now()
		testkit.Must(t, r.StoreRun(t.Context(), dir, "account", plan.BackupPlan{Scope: plan.CaptureScope{Format: format}}, system.Token()))
		elapsed := time.Since(start)
		pts, err := r.Snapshots(t.Context())
		testkit.Must(t, err)
		p := pts[0]
		if p.Archive == nil {
			if format != "" {
				t.Fatal("missing archive")
			}
			t.Logf("Initial incremental snapshot, %d bytes in %s, %d bytes packed", p.Bytes, elapsed, p.Added)
			continue
		}
		start = time.Now()
		dest, err := r.ExportArchive(t.Context(), p, format)
		testkit.Must(t, err)
		exportTime := time.Since(start)
		files := archiveMembers(t, dest)
		for i := range 256 {
			key := fmt.Sprint(i)
			b, err := os.ReadFile(filepath.Join(dir, "homedir", key))
			testkit.Must(t, err)
			if files["cpmove-alice/homedir/"+key] != string(b) {
				t.Fatal("archive data differs", key)
			}
		}
		t.Logf("Same tree + %s archive %d bytes in %s, %d extra packed bytes, export %s", format, p.Archive.Bytes, elapsed, p.Added, exportTime)
	}
}
