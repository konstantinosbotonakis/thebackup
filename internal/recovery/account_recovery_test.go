package recovery

import (
	"os"
	"path/filepath"
	"testing"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestHoldRetainsPreviousState(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "state.json")
	testkit.Must(t, os.WriteFile(path, []byte("original"), 0600))
	tag, err := account.FileDigest(path)
	testkit.Must(t, err)
	id := system.Token()
	if preserveAccountState(path, id, system.Token()) == nil {
		t.Fatal("accepted changed history")
	}
	testkit.Must(t, preserveAccountState(path, id, tag))
	testkit.Must(t, preserveAccountState(path, id, tag))
	testkit.Must(t, system.WriteJSON(path, job.State{}))
	before, err := os.ReadFile(filepath.Join(d, "before-"+id))
	testkit.Must(t, err)
	if string(before) != "original" {
		t.Fatal("prior state lost")
	}
}
