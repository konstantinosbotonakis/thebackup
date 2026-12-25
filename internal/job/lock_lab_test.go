package job

import (
	"os"
	"testing"

	"thebackup/internal/account"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestAbsentProtectedCapture(t *testing.T) {
	if os.Getenv("TEST_LOCK_LAB") != "1" {
		t.Skip("requires isolated S3 lock lab")
	}
	if _, err := os.Stat("/.dockerenv"); err != nil {
		t.Fatal("requires container")
	}
	a, err := account.LoadAccount("alice")
	testkit.Must(t, err)
	r, err := storage.For(a)
	testkit.Must(t, err)
	if r.Repo != "s3:http://127.0.0.1:19011/protected/accounts/alice" {
		t.Fatal("requires the disposable fixture")
	}
	if err = ProtectCurrent(t.Context(), r, &Job{ID: system.Token(), Action: "backup"}); err != storage.LockUnverified {
		t.Fatalf("missing capture: %v", err)
	}
	report, err := r.ProtectedHistory(t.Context(), "")
	testkit.Must(t, err)
	if len(report.Sets) != 1 {
		t.Fatal("published a set for the wrong capture")
	}
	t.Log("PASS: missing run receipt prevented publication of a misleading recovery set")
}
