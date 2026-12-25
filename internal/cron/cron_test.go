package cron

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestCronEnvironmentAndMerge(t *testing.T) {
	live := Table{true, "# current\n@daily /bin/true\nMAILTO=\"\"\n15 4 * * * /bin/date\nPATH=/bin\n@reboot /bin/echo boot\n"}
	backup := Table{true, "# archive\n0 0 * * * /bin/true\n0 1 * * sun /bin/echo a\\%b\nMAILTO=\"\"\n10 4 * * * /bin/date\n@weekly /bin/echo weekly\n@weekly /bin/echo weekly\nPATH=/other\n@hourly /bin/echo archive\n"}
	v, err := CompareCron("tenant", "point", 20, live, backup)
	testkit.Must(t, err)
	if v.CurrentJobs != 3 || len(v.Jobs) != 6 {
		t.Fatal("wrong number of jobs")
	}
	for i, status := range []string{"present", "missing", "rescheduled", "missing", "duplicate", "environment"} {
		if v.Jobs[i].Status != status {
			t.Fatalf("row %d: %s", i, v.Jobs[i].Status)
		}
	}
	selected := &job.CronSelection{Revision: v.Revision, Selected: []int{3, 1}, Confirm: true}
	merged, err := v.Selected(selected, false)
	testkit.Must(t, err)
	want := "# current\n@daily /bin/true\n0 1 * * sun /bin/echo a\\%b\nMAILTO=\"\"\n15 4 * * * /bin/date\n@weekly /bin/echo weekly\nPATH=/bin\n@reboot /bin/echo boot\n"
	if merged.Text != want {
		t.Fatal("merge changed command order, environment or escaping")
	}
	again, err := CompareCron("tenant", "point", 20, merged, backup)
	testkit.Must(t, err)
	if _, err = again.Selected(selected, false); err != Changed {
		t.Fatal("replayed merge accepted")
	}
	if again.Jobs[1].Status != "present" || again.Jobs[3].Status != "present" {
		t.Fatal("jobs would be duplicated")
	}
	replaced, err := v.Selected(&job.CronSelection{Revision: v.Revision, Confirm: true}, true)
	testkit.Must(t, err)
	if replaced != backup {
		t.Fatal("replacement lost comments or assignments")
	}
}

func TestCronInputLimits(t *testing.T) {
	for _, text := range []string{"@daily /bin/true", "@daily \n", "@daily /bin/true\x00\n", "@daily /bin/true\r\n", "* * * *\n", "@daily /bin/echo \u202e\n", "a=b\n\ufeff@daily /bin/true\n", string([]byte{0xff, '\n'}), strings.Repeat("x", 8193) + "\n", strings.Repeat("@daily /bin/true\n", maxCronJobs+1)} {
		if _, err := parseCron(Table{true, text}); err == nil {
			t.Fatal("accepted malformed table")
		}
	}
	if _, err := parseCron(Table{true, strings.Repeat("a", maxCronBytes+1)}); err != refuse.TooLarge {
		t.Fatal("unbounded input")
	}
	v, err := parseCron(Table{true, "# comment\n\n*/15\t1-9,11 * JAN-MAR MON-FRI /bin/date +\\%s\n@reboot /bin/true\n"})
	testkit.Must(t, err)
	if len(v.jobs) != 2 || v.jobs[0].Schedule != "*/15 1-9,11 * JAN-MAR MON-FRI" {
		t.Fatal("cron fields")
	}
}

func TestCronEncryptedUndo(t *testing.T) {
	dir := t.TempDir()
	r := storage.Repository{Account: account.Account{ID: system.Token()}, Key: filepath.Join(dir, "repo.key"), Work: dir}
	testkit.Must(t, system.CreateKey(r.Key))
	id := system.Token()
	original := Table{true, "MAILTO=\"\"\n0 4 * * * /bin/echo private_fixture\n"}
	after := Table{true, "@weekly /bin/true\n"}
	testkit.Must(t, SaveCronUndo(r, id, original, after))
	history, err := LoadCronUndo(r, id)
	testkit.Must(t, err)
	if history.Before != original || history.After != system.ReviewDigest(after) {
		t.Fatal("undo state lost")
	}
	path := filepath.Join(dir, "cronundo-"+id)
	raw, err := os.ReadFile(path)
	testkit.Must(t, err)
	st, err := os.Stat(path)
	testkit.Must(t, err)
	if st.Mode().Perm() != 0600 || bytes.Contains(raw, []byte("private_fixture")) {
		t.Fatal("undo not private")
	}
	var sealed []byte
	testkit.Must(t, json.Unmarshal(raw, &sealed))
	if bytes.Contains(sealed, []byte("private_fixture")) {
		t.Fatal("plaintext undo")
	}
	foreign := r
	foreign.ID = system.Token()
	if _, err = LoadCronUndo(foreign, id); err == nil {
		t.Fatal("undo crossed repository")
	}
	other := system.Token()
	testkit.Must(t, system.WriteJSON(filepath.Join(dir, "cronundo-"+other), sealed))
	if _, err = LoadCronUndo(r, other); err == nil {
		t.Fatal("undo crossed job")
	}
	sealed[len(sealed)-1] ^= 1
	testkit.Must(t, system.WriteJSON(path, sealed))
	if _, err = LoadCronUndo(r, id); err == nil {
		t.Fatal("corrupt undo accepted")
	}
}

func TestCronKeepsShell(t *testing.T) {
	const jail = "SHELL=\"/usr/local/cpanel/bin/jailshell\"\n"
	task := "0 5 * * * /bin/true\n"
	for _, tc := range []struct {
		live, saved, login string
		want               bool
	}{
		{jail + task, "SHELL=/bin/bash\n" + task, "/usr/local/cpanel/bin/jailshell", false},
		{jail + task, task, "/usr/local/cpanel/bin/jailshell", false},
		{jail + task, task + jail, "/usr/local/cpanel/bin/jailshell", false},
		{jail + task, jail + "MAILTO=a@example.test\n" + task, "/usr/local/cpanel/bin/jailshell", true},
		{"", jail + task, "/bin/bash", true},
		{"", "SHELL=/bin/bash\n" + task, "/bin/bash", true},
		{"", "SHELL=/bin/bash\n" + task, "/usr/local/cpanel/bin/noshell", false},
		{"", "# note\n" + task, "/usr/local/cpanel/bin/noshell", true},
		{"SHELL=/bin/bash\n" + task, "SHELL='/bin/bash'\n0 6 * * * /bin/true\n", "", true},
	} {
		if got := KeepsShell(Table{true, tc.live}, Table{true, tc.saved}, tc.login); got != tc.want {
			t.Errorf("%q -> %q (%s): %v", tc.live, tc.saved, tc.login, got)
		}
	}
	review := Review{Revision: system.Token(), Current: Table{true, jail}, Backup: Table{true, task}, OtherShell: true}
	if _, err := review.Selected(&job.CronSelection{Revision: review.Revision, Confirm: true}, true); err != Shell {
		t.Fatal(err)
	}
}
