package storage

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func childCPU(t *testing.T) time.Duration {
	t.Helper()
	var u syscall.Rusage
	testkit.Must(t, syscall.Getrusage(syscall.RUSAGE_CHILDREN, &u))
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}

// Without encryption a repository has two keys. Our own one is tried first,
// and an outdated note about it never locks anybody out.
func TestKeyHint(t *testing.T) {
	bin := os.Getenv("TEST_RESTIC")
	if bin == "" {
		t.Skip("requires restic")
	}
	ctx := t.Context()
	cost := func(r Repository) time.Duration {
		before := childCPU(t)
		for range 4 {
			_, err := r.ReadIdentity(ctx)
			testkit.Must(t, err)
		}
		return (childCPU(t) - before) / 4
	}
	for range 12 {
		root := t.TempDir()
		r := Repository{Account: account.Account{Identity: account.Identity{Name: "alice"}, ID: system.Token(), Repo: filepath.Join(root, "repo")}, Work: root, Restic: bin, Key: filepath.Join(root, "key")}
		testkit.Must(t, os.WriteFile(r.Key, []byte(system.Token()), 0600))
		testkit.Must(t, r.Run(ctx, root, nil, "init"))
		one := cost(r)
		testkit.Must(t, r.SetEncryption(ctx, false))
		plain := cost(r)
		// The file system decides which key restic sees first.
		if plain < one*3/2 {
			continue
		}
		r.Open = true
		r.findKey(ctx)
		if !system.Digest.MatchString(r.keyHint()) {
			t.Fatal("no key found")
		}
		hinted := cost(r)
		t.Logf("computing time of one command: one key %v, two keys %v, two keys with the hint %v", one, plain, hinted)
		if hinted > plain*3/4 {
			t.Fatal("the hint saves nothing")
		}
		testkit.Must(t, os.WriteFile(r.hintFile(), []byte(system.Token()), 0600))
		_, err := r.ReadIdentity(ctx)
		testkit.Must(t, err)
		return
	}
	t.Skip("restic saw its own key first every time")
}
