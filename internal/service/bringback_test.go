package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// The engine of this test knows the key only after "key add".
const keyEngine = `#!/bin/sh
echo "$1" >>"$LAB/calls"
case "$1" in
 cat) test -e "$LAB/known" || exit 12; echo '{"id":"` + "0000000000000000000000000000000000000000000000000000000000000001" + `"}';;
 key) touch "$LAB/known";;
esac
`

func TestReturningKey(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, key, second, known string)
		calls string
		kept  bool
		fails bool
	}{
		{"a fresh start", func(*testing.T, string, string, string) {}, "key", false, false},
		{"stopped while writing the key", func(t *testing.T, _, second, _ string) {
			testkit.Must(t, os.WriteFile(second, []byte("ha"), 0600))
		}, "key", false, false},
		{"stopped before the storage knew the key", func(t *testing.T, key, second, _ string) {
			testkit.Must(t, os.WriteFile(second, []byte("ours"), 0600))
			testkit.Must(t, os.Link(second, key))
		}, "cat key", true, false},
		{"stopped before the account was saved", func(t *testing.T, key, second, known string) {
			testkit.Must(t, os.WriteFile(second, []byte("ours"), 0600))
			testkit.Must(t, os.Link(second, key))
			testkit.Must(t, os.WriteFile(known, nil, 0600))
		}, "cat", true, false},
		{"the key of somebody else", func(t *testing.T, key, _, _ string) {
			testkit.Must(t, os.WriteFile(key, []byte("ours"), 0600))
		}, "", true, true},
		{"the same key by chance", func(t *testing.T, key, second, _ string) {
			testkit.Must(t, os.WriteFile(key, []byte("ours"), 0600))
			testkit.Must(t, os.WriteFile(second, []byte("ours"), 0600))
		}, "", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			engine, key := filepath.Join(dir, "engine"), filepath.Join(dir, system.Token()+".key")
			testkit.Must(t, os.WriteFile(engine, []byte(strings.ReplaceAll(keyEngine, "$LAB", dir)), 0700))
			tc.setup(t, key, returningKey(key), filepath.Join(dir, "known"))
			r := storage.Repository{Restic: engine, Work: dir, Keyless: true, HistoryOnly: true}
			own := storage.Repository{Restic: engine, Work: dir, Key: key}
			if err := ownKey(t.Context(), r, own, ""); (err != nil) != tc.fails || tc.fails && err != storage.InUse {
				t.Fatal(err)
			}
			calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
			if got := strings.Join(strings.Fields(string(calls)), " "); got != tc.calls {
				t.Fatalf("engine calls %q, want %q", got, tc.calls)
			}
			data, err := os.ReadFile(key)
			testkit.Must(t, err)
			if (string(data) == "ours") != tc.kept || !tc.kept && !system.Digest.MatchString(strings.TrimSpace(string(data))) {
				t.Fatalf("key is now %q", data)
			}
			if !tc.fails && !unfinishedReturn(key) {
				t.Fatal("nothing tells the next try that this key came from here")
			}
		})
	}
}
