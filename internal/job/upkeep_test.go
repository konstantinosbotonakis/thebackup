package job

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// copyLab makes a repository with backups of the last days, newest last, and a
// second copy of it.
func copyLab(t *testing.T, days ...int) (r, second storage.Repository) {
	t.Helper()
	bin := os.Getenv("TEST_RESTIC")
	if bin == "" {
		t.Skip("requires restic")
	}
	root := t.TempDir()
	r = storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice"}, ID: system.Token(), Repo: filepath.Join(root, "repo")}, Work: root, Restic: bin, Key: filepath.Join(root, "key")}
	second = r
	second.Repo, second.Key = filepath.Join(root, "second"), filepath.Join(root, "key2")
	second.Env = []string{"RESTIC_FROM_REPOSITORY=" + r.Repo, "RESTIC_FROM_PASSWORD_FILE=" + r.Key}
	for _, store := range []storage.Repository{r, second} {
		testkit.Must(t, os.WriteFile(store.Key, []byte(system.Token()), 0600))
	}
	testkit.Must(t, r.Run(t.Context(), root, nil, "init"))
	testkit.Must(t, second.Run(t.Context(), root, nil, "init", "--copy-chunker-params"))
	for _, ago := range days {
		addBackup(t, r, ago)
	}
	replicate(t, second)
	return r, second
}

// addBackup saves content of its own, which only this backup needs.
func addBackup(t *testing.T, r storage.Repository, ago int) {
	t.Helper()
	stage := filepath.Join(r.Work, "stage")
	testkit.Must(t, os.MkdirAll(filepath.Join(stage, "homedir"), 0700))
	testkit.Must(t, os.WriteFile(filepath.Join(stage, "homedir", "data"), []byte(strings.Repeat(system.Token(), 16<<10)), 0600))
	at := time.Now().Add(-time.Minute).AddDate(0, 0, -ago).Format(time.DateTime)
	testkit.Must(t, r.Run(t.Context(), stage, nil, "backup", "--host", r.ID, "--tag", "account", "--tag", "draft", "--time", at, "."))
	// Publishing gives a backup a new number, as in the service.
	testkit.Must(t, r.Run(t.Context(), stage, nil, "tag", "--tag", "draft", "--set", "account", "--set", "ready"))
}

func replicate(t *testing.T, second storage.Repository) {
	t.Helper()
	testkit.Must(t, second.Run(t.Context(), second.Work, nil, "copy", "--host", second.ID, "--tag", "ready"))
}

func saved(t *testing.T, r storage.Repository) []storage.Point {
	t.Helper()
	points, err := r.Snapshots(t.Context())
	testkit.Must(t, err)
	return points
}

func stored(t *testing.T, r storage.Repository) (size int64) {
	t.Helper()
	testkit.Must(t, filepath.WalkDir(filepath.Join(r.Repo, "data"), func(p string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		size += info.Size()
		return err
	}))
	return size
}

func origins(points []storage.Point) []string {
	var ids []string
	for _, pt := range points {
		ids = append(ids, pt.Original)
	}
	return ids
}

// A second copy used to keep every backup forever.
func TestCopiesFollowTheSameRule(t *testing.T) {
	r, second := copyLab(t, 9, 8, 7, 2, 1, 0)
	p, s := plan.BackupPlan{Retention: plan.Retention{Last: 2, Daily: 3}}, State{}
	points, err := RetainPlan(t.Context(), r, s, p)
	testkit.Must(t, err)
	testkit.Must(t, ExpireCopy(t.Context(), second, s, p, "", points))
	left := saved(t, second)
	if len(points) != 3 || !slices.Equal(origins(left), origins(points)) {
		t.Fatalf("%d backups in the copy, %d in the main place", len(left), len(points))
	}
	// The next copy must not bring the old ones back.
	replicate(t, second)
	if n := len(saved(t, second)); n != 3 {
		t.Fatal("old backups came back:", n)
	}
}

// Whatever the main place still has stays in the copy too, for example a
// protected backup. Otherwise every night would copy and delete it again.
func TestCopiesKeepWhatTheMainPlaceHas(t *testing.T) {
	r, second := copyLab(t, 9, 8, 1, 0)
	oldest := saved(t, r)[3]
	p := plan.BackupPlan{Retention: plan.Retention{Last: 2}}
	s := State{Notes: map[string]plan.Annotation{oldest.ID: {Pinned: true}}}
	points, err := RetainPlan(t.Context(), r, s, p)
	testkit.Must(t, err)
	testkit.Must(t, ExpireCopy(t.Context(), second, s, p, "", points))
	if left := saved(t, second); len(points) != 3 || !slices.Equal(origins(left), origins(points)) || !slices.Contains(origins(left), oldest.Original) {
		t.Fatalf("%d backups in the copy, %d in the main place", len(left), len(points))
	}
}

// When the main place lost backups, the copy may be the only one that has them.
func TestCopiesSurviveLossOfTheMainPlace(t *testing.T) {
	r, second := copyLab(t, 9, 3, 2, 1, 0)
	points := saved(t, r)
	p := plan.BackupPlan{Retention: plan.Retention{Last: 2, Daily: 3}}
	// Only the newest is left. The copy keeps its own three days.
	testkit.Must(t, ExpireCopy(t.Context(), second, State{}, p, "", points[:1]))
	if n := len(saved(t, second)); n != 3 {
		t.Fatal("the copy lost backups together with the main place:", n)
	}
	// A protected backup is missing in the main place, so nothing may go.
	r, second = copyLab(t, 9, 3, 2, 1, 0)
	points = saved(t, r)
	s := State{Notes: map[string]plan.Annotation{points[4].ID: {Pinned: true}}}
	testkit.Must(t, ExpireCopy(t.Context(), second, s, p, "", points[:4]))
	if n := len(saved(t, second)); n != 5 {
		t.Fatal("a protected backup may be gone from the copy:", n)
	}
	// Nothing expires without a rule, or while expiry waits for a review.
	testkit.Must(t, ExpireCopy(t.Context(), second, State{}, plan.BackupPlan{}, "", points))
	testkit.Must(t, ExpireCopy(t.Context(), second, State{ExpiryHold: true}, p, "", points))
	if n := len(saved(t, second)); n != 5 {
		t.Fatal("expired without a rule:", n)
	}
}

// Expiry only takes backups off the list. Freeing the space is a step of its own
// and has to reach every storage place.
func TestCompactFreesEveryPlace(t *testing.T) {
	r, second := copyLab(t, 9, 8, 7, 1, 0)
	p := plan.BackupPlan{Retention: plan.Retention{Last: 2}}
	points, err := RetainPlan(t.Context(), r, State{}, p)
	testkit.Must(t, err)
	testkit.Must(t, ExpireCopy(t.Context(), second, State{}, p, "", points))
	for _, store := range []storage.Repository{r, second} {
		before := stored(t, store)
		testkit.Must(t, freeSpace(t.Context(), store))
		if after := stored(t, store); after*2 > before {
			t.Fatalf("%s: %d bytes before, %d after", filepath.Base(store.Repo), before, after)
		}
		if n := len(saved(t, store)); n != 2 {
			t.Fatal("backups lost:", n)
		}
		testkit.Must(t, store.Run(t.Context(), store.Work, nil, "check", "--read-data"))
	}
}

func TestUpkeepIsDue(t *testing.T) {
	now := time.Now()
	ago := func(days float64) time.Time { return now.Add(-time.Duration(days * 24 * float64(time.Hour))) }
	local, bucket := "/backups/alice", "s3:https://s3.example.test/bucket/alice"
	for _, c := range []struct {
		name  string
		repo  string
		state State
		want  []string
	}{
		{"never done", local, State{}, []string{"compact", "check"}},
		{"just done", local, State{Compacted: ago(1), Checked: ago(1)}, nil},
		// Backups do not end at the same second each night.
		{"a week later", local, State{Compacted: ago(6.99), Checked: ago(6.99)}, []string{"compact"}},
		{"a month later", local, State{Compacted: ago(1), Checked: ago(29.99)}, []string{"check"}},
		{"clock ran ahead", local, State{Compacted: now.AddDate(1, 0, 0), Checked: now.AddDate(1, 0, 0)}, []string{"compact", "check"}},
		{"provider charges for reading", bucket, State{}, []string{"compact"}},
		{"expiry waits for a review", local, State{ExpiryHold: true}, []string{"check"}},
	} {
		if got := c.state.Upkeep(c.repo, now); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v instead of %v", c.name, got, c.want)
		}
	}
}
