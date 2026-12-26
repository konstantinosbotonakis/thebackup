package job

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// The clock of the server ran ahead for a while. Backups from that time look
// newer than everything that follows, and must not push out the new ones.
func TestExpiryAfterWrongClock(t *testing.T) {
	bin := os.Getenv("TEST_RESTIC")
	if bin == "" {
		t.Skip("requires restic")
	}
	root := t.TempDir()
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice"}, ID: system.Token(), Repo: filepath.Join(root, "repo")}, Work: root, Restic: bin, Key: filepath.Join(root, "key")}
	testkit.Must(t, os.WriteFile(r.Key, []byte(system.Token()), 0600))
	ctx := t.Context()
	testkit.Must(t, r.Run(ctx, root, nil, "init"))
	stage := filepath.Join(root, "stage")
	testkit.Must(t, os.MkdirAll(filepath.Join(stage, "homedir"), 0700))
	testkit.Must(t, os.WriteFile(filepath.Join(stage, "homedir", "index.php"), []byte("saved"), 0600))
	for _, days := range []int{400, 401} {
		at := time.Now().AddDate(0, 0, days).Format(time.DateTime)
		testkit.Must(t, r.Run(ctx, stage, nil, "backup", "--host", r.ID, "--tag", "account", "--tag", "ready", "--time", at, "."))
	}
	run := system.Token()
	testkit.Must(t, r.StoreRun(ctx, stage, "account", plan.BackupPlan{}, run))
	points, err := RetainRun(ctx, r, State{}, plan.BackupPlan{Retention: plan.Retention{Last: 2}}, run)
	testkit.Must(t, err)
	if !Published(points, Job{ID: run}) {
		t.Fatalf("the backup that just finished was deleted, %d older ones stayed", len(points))
	}
}

func TestDaysBelongToTheSchedule(t *testing.T) {
	athens, berlin := plan.Calendar{Zone: "Europe/Athens"}, plan.Calendar{Zone: "Europe/Berlin"}
	s := State{Calendar: athens}
	for want, p := range map[string]plan.BackupPlan{
		"Europe/Athens": {},
		"Europe/Berlin": {ID: system.Token(), Times: []plan.Trigger{{At: "02:30", Calendar: berlin}, {At: "14:30", Calendar: athens}}},
		"UTC":           {ID: system.Token()},
	} {
		if got := s.place(p).String(); got != want {
			t.Errorf("%s instead of %s", got, want)
		}
	}
	if got := (State{Calendar: plan.Calendar{Zone: "Mars/Base"}}).place(plan.BackupPlan{}); got != time.UTC {
		t.Error("unknown zone", got)
	}
}
