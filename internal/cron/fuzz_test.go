package cron

import (
	"slices"
	"strings"
	"testing"

	"thebackup/internal/job"
	"thebackup/internal/testkit"
)

// Adding every missing job must keep each current line, bring every chosen job
// under the same settings, and leave nothing to add a second time.
func FuzzCronMerge(f *testing.F) {
	f.Add("MAILTO=\"\"\n0 4 * * * a\nPATH=/bin\n@reboot b\n", "0 4 * * * c\nMAILTO=\"\"\n@daily a\nPATH=/bin\n5 5 * * 1-5 d %e\n")
	f.Add("", "# only a note\n@weekly x\n")
	f.Add("\n\n", "SHELL=/bin/bash\n* * * * * y\n")
	f.Add("a = b\na = b\n* * * * * z\n", "a = b\n-*/5 1,2 * jan mon z\na = b\n~ * * * * z\n")
	f.Fuzz(func(t *testing.T, current, saved string) {
		live, backup := Table{current != "", current}, Table{true, saved}
		v, err := CompareCron("a", "p", 1, live, backup)
		if err != nil {
			return
		}
		pick := &job.CronSelection{Revision: v.Revision, Confirm: true}
		for i, e := range v.Jobs {
			if e.Status == "missing" || e.Status == "rescheduled" {
				pick.Selected = append(pick.Selected, i)
			}
		}
		if len(pick.Selected) == 0 || len(pick.Selected)+v.CurrentJobs > maxCronJobs {
			return
		}
		merged, err := v.Selected(pick, false)
		testkit.Must(t, err)
		lines := strings.SplitAfter(merged.Text, "\n")
		for _, line := range strings.SplitAfter(current, "\n") {
			i := slices.Index(lines, line)
			if i < 0 {
				t.Fatalf("current line %q lost or moved", line)
			}
			lines = lines[i+1:]
		}
		again, err := CompareCron("a", "p", 1, merged, backup)
		testkit.Must(t, err)
		if again.CurrentJobs != v.CurrentJobs+len(pick.Selected) {
			t.Fatal("wrong number of jobs")
		}
		for _, i := range pick.Selected {
			if again.Jobs[i].Status != "present" {
				t.Fatalf("job %d is %s after the restore", i, again.Jobs[i].Status)
			}
		}
	})
}
