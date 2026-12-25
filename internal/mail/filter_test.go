package mail

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"thebackup/internal/files"
	"thebackup/internal/testkit"
)

func TestMdboxInputBoundary(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "data")
	testkit.Must(t, os.WriteFile(outside, []byte("synthetic message"), 0600))
	for _, link := range []func(string, string) error{os.Link, os.Symlink} {
		file := filepath.Join(dir, "shared")
		testkit.Must(t, link(outside, file))
		if _, err := checkMdbox(t.Context(), dir, uint32(os.Getuid()), uint32(os.Getuid())); !errors.Is(err, files.UnsafeTarget) {
			t.Fatal("unsafe link")
		}
		testkit.Must(t, os.Remove(file))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := checkMdbox(ctx, dir, uint32(os.Getuid()), uint32(os.Getuid())); !errors.Is(err, context.Canceled) {
		t.Fatal("cancel ignored")
	}
}
