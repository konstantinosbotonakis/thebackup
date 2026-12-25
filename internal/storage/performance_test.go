package storage

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// A repeatable local storage measurement. No live accounts or network.
func TestStoragePerformance(t *testing.T) {
	if os.Getenv("TEST_PERFORMANCE") != "1" {
		t.Skip("opt in with TEST_PERFORMANCE=1")
	}
	dir := t.TempDir()
	r := Repository{Account: account.Account{Identity: account.Identity{Name: "sample"}, ID: system.Token(), Repo: filepath.Join(dir, "repo")}, Work: dir, Restic: os.Getenv("TEST_RESTIC"), Key: filepath.Join(dir, "key")}
	testkit.Must(t, os.WriteFile(r.Key, []byte(system.Token()), 0600))
	ctx := t.Context()
	testkit.Must(t, r.Run(ctx, dir, nil, "init"))
	src := filepath.Join(dir, "source")
	home := filepath.Join(src, "homedir")
	testkit.Must(t, os.MkdirAll(home, 0700))
	rng := rand.NewChaCha8([32]byte{1})
	data := make([]byte, 64<<10)
	for i := range 1024 {
		_, err := rng.Read(data)
		testkit.Must(t, err)
		testkit.Must(t, os.WriteFile(filepath.Join(home, fmt.Sprint(i)), data, 0600))
	}
	start := time.Now()
	testkit.Must(t, r.Backup(ctx, src))
	full := time.Since(start)
	_, err := rng.Read(data)
	testkit.Must(t, err)
	testkit.Must(t, os.WriteFile(filepath.Join(home, "0"), data, 0600))
	start = time.Now()
	testkit.Must(t, r.Backup(ctx, src))
	delta := time.Since(start)
	points, err := r.Snapshots(ctx)
	testkit.Must(t, err)
	if len(points) != 2 || points[0].Added >= points[1].Added/10 {
		t.Fatal("expected data reuse")
	}
	start = time.Now()
	out, err := r.Recover(ctx, points[0].ID)
	testkit.Must(t, err)
	elapsed := time.Since(start)
	restored, err := os.ReadFile(filepath.Join(out, "homedir", "0"))
	testkit.Must(t, err)
	if !bytes.Equal(data, restored) {
		t.Fatal("updated file differs")
	}
	t.Logf("64 MiB, 1024 files. Initial %v (%d packed bytes), one change %v (%d packed bytes), verified recovery %v", full, points[1].Added, delta, points[0].Added, elapsed)
}
