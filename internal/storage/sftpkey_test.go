package storage

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"thebackup/internal/testkit"
)

// A full disk or a power cut while the key was written must not leave half a
// key that blocks every later connection.
func TestSFTPKeyOnFullDisk(t *testing.T) {
	// The limit counts for the whole program, also for the log of the other
	// tests. So a second program writes the key.
	if dir := os.Getenv("FULL_DISK"); dir != "" {
		var limit syscall.Rlimit
		testkit.Must(t, syscall.Getrlimit(syscall.RLIMIT_FSIZE, &limit))
		limit.Cur = 100
		testkit.Must(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit))
		if _, err := sftpSigner(dir); err == nil {
			t.Fatal("the limit had no effect")
		}
		return
	}
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestSFTPKeyOnFullDisk$")
	cmd.Env = append(os.Environ(), "FULL_DISK="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if info, err := os.Lstat(filepath.Join(dir, SFTPKeyFile)); err == nil {
		t.Fatalf("half a key stayed behind, %d bytes", info.Size())
	}
}
