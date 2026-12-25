package storage

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func freezeSSH() error {
	files, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	stopped := 0
	for _, file := range files {
		line, _ := os.ReadFile(file)
		pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(file)))
		if bytes.Contains(line, []byte("sshd")) && pid != os.Getpid() && syscall.Kill(pid, syscall.SIGSTOP) == nil {
			stopped++
		}
	}
	if stopped == 0 {
		return errors.New("no SSH server to stop")
	}
	return nil
}

// The storage server freezes in the middle of a backup. The connection stays
// open, as after a lost route, and nothing answers any more.
func TestFrozenSFTP(t *testing.T) {
	repo := os.Getenv("TEST_SFTP")
	if !strings.HasPrefix(repo, "sftp:lab:/tmp/thebackup-") {
		t.Skip("requires the isolated SFTP lab")
	}
	root := t.TempDir()
	id := system.Token()
	r := Repository{Account: account.Account{Identity: account.Identity{Name: "alice"}, ID: id, Repo: repo + id}, Work: root, Restic: os.Getenv("TEST_RESTIC"), Key: filepath.Join(root, "key")}
	testkit.Must(t, os.WriteFile(r.Key, []byte(system.Token()), 0600))
	testkit.Must(t, r.Run(t.Context(), root, nil, "init"))
	frozen := make(chan error, 1)
	go func() {
		for range 600 {
			if locks, _ := os.ReadDir(filepath.Join(strings.TrimPrefix(r.Repo, "sftp:lab:"), "locks")); len(locks) > 0 {
				frozen <- freezeSSH()
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		frozen <- os.ErrDeadlineExceeded
	}()
	// The source never ends, so only the connection can end this backup.
	source, err := os.Open("/dev/urandom")
	testkit.Must(t, err)
	defer source.Close()
	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- r.runInput(t.Context(), root, source, nil, "backup", "--stdin", "--quiet") }()
	testkit.Must(t, <-frozen)
	select {
	case err := <-done:
		t.Logf("noticed after %v: %v", time.Since(start).Round(time.Second), err)
		if err == nil {
			t.Fatal("a broken transfer was reported as success")
		}
	case <-time.After(150 * time.Second):
		t.Fatal("still waiting for a server that is gone")
	}
}
