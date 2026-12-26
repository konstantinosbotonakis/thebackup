package storage

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// busyFixture is a repository with one backup that is large enough to keep a
// reader occupied.
func busyFixture(t *testing.T) (Repository, string) {
	t.Helper()
	bin := os.Getenv("TEST_RESTIC")
	if bin == "" {
		t.Skip("requires restic")
	}
	root := t.TempDir()
	r := Repository{Account: account.Account{Identity: account.Identity{Name: "alice"}, ID: system.Token(), Repo: filepath.Join(root, "repo")}, Work: root, Restic: bin, Key: filepath.Join(root, "key")}
	testkit.Must(t, os.WriteFile(r.Key, []byte(system.Token()), 0600))
	testkit.Must(t, r.Run(t.Context(), root, nil, "init"))
	stage := filepath.Join(root, "stage")
	testkit.Must(t, os.MkdirAll(filepath.Join(stage, "homedir"), 0700))
	testkit.Must(t, os.WriteFile(filepath.Join(stage, "homedir", "large"), make([]byte, 64<<20), 0600))
	testkit.Must(t, r.Backup(t.Context(), stage))
	return r, stage
}

// lockedBy starts the engine on its own and waits until it holds its lock.
func lockedBy(t *testing.T, r Repository, args ...string) (*exec.Cmd, io.ReadCloser) {
	t.Helper()
	cmd := exec.Command(r.Restic, args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + r.Work, "RESTIC_REPOSITORY=" + r.Repo, "RESTIC_PASSWORD_FILE=" + r.Key, "RESTIC_CACHE_DIR=" + r.Work + "/cache"}
	out, err := cmd.StdoutPipe()
	testkit.Must(t, err)
	testkit.Must(t, cmd.Start())
	for range 200 {
		// A lock that is still being written has a longer name.
		if locks, _ := os.ReadDir(filepath.Join(r.Repo, "locks")); len(locks) == 1 && system.Digest.MatchString(locks[0].Name()) {
			return cmd, out
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the engine never took its lock")
	return nil, nil
}

// Somebody opens a folder or downloads a file while a backup is published.
func TestPublishWhileReading(t *testing.T) {
	r, stage := busyFixture(t)
	points, err := r.Snapshots(t.Context())
	testkit.Must(t, err)
	reader, out := lockedBy(t, r, "dump", points[0].ID, "/homedir/large")
	done := make(chan error, 1)
	go func() {
		time.Sleep(4 * time.Second)
		_, err := io.Copy(io.Discard, out)
		done <- errors.Join(err, reader.Wait())
	}()
	run := system.Token()
	testkit.Must(t, r.StoreRun(t.Context(), stage, "account", plan.BackupPlan{}, run))
	testkit.Must(t, <-done)
	points, err = r.Snapshots(t.Context())
	testkit.Must(t, err)
	if len(points) != 2 || points[0].RunID != run {
		t.Fatal("the backup was not published", points)
	}
}

// A power cut or a kill leaves the lock of a process that no longer exists.
func TestLockOfDeadProcess(t *testing.T) {
	r, stage := busyFixture(t)
	points, err := r.Snapshots(t.Context())
	testkit.Must(t, err)
	reader, _ := lockedBy(t, r, "dump", points[0].ID, "/homedir/large")
	testkit.Must(t, reader.Process.Kill())
	_ = reader.Wait()
	start := time.Now()
	testkit.Must(t, r.Backup(t.Context(), stage))
	testkit.Must(t, r.Run(t.Context(), r.Work, nil, "check"))
	if took := time.Since(start); took > time.Minute {
		t.Fatal("waited for a process that is gone", took)
	}
	if locks, err := os.ReadDir(filepath.Join(r.Repo, "locks")); err != nil || len(locks) != 0 {
		t.Fatal("the old lock is still there", locks, err)
	}
}

// A check that was killed, for example because the server ran out of memory,
// leaves its cache behind. It must not collect one for every night.
func TestCacheOfKilledCheck(t *testing.T) {
	r, _ := busyFixture(t)
	left := filepath.Join(r.Work, "cache", "restic-check-cache-123")
	testkit.Must(t, os.MkdirAll(left, 0700))
	testkit.Must(t, os.WriteFile(filepath.Join(left, "index"), []byte("old"), 0600))
	testkit.Must(t, r.Run(t.Context(), r.Work, nil, "check"))
	list, err := os.ReadDir(filepath.Join(r.Work, "cache"))
	testkit.Must(t, err)
	for _, entry := range list {
		if strings.HasPrefix(entry.Name(), "restic-check-cache-") {
			t.Fatal("the cache of a killed check is still there", entry.Name())
		}
	}
}
