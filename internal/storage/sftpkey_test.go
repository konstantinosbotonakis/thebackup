package storage

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"thebackup/internal/testkit"
)

// A full disk or a power cut while the key was written must not leave half a
// key that blocks every later connection.
func TestSFTPKeyOnFullDisk(t *testing.T) {
	dir := t.TempDir()
	var old syscall.Rlimit
	testkit.Must(t, syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old))
	small := old
	small.Cur = 100
	testkit.Must(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &small))
	_, err := sftpSigner(dir)
	testkit.Must(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old))
	if err == nil {
		t.Fatal("the limit had no effect")
	}
	if info, err := os.Lstat(filepath.Join(dir, SFTPKeyFile)); err == nil {
		t.Fatalf("half a key stayed behind, %d bytes", info.Size())
	}
}
