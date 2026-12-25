package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCronEnvironmentAndMerge(t *testing.T) {
	live := cronTable{true, "# current\n@daily /bin/true\nMAILTO=\"\"\n15 4 * * * /bin/date\nPATH=/bin\n@reboot /bin/echo boot\n"}
	backup := cronTable{true, "# archive\n0 0 * * * /bin/true\n0 1 * * sun /bin/echo a\\%b\nMAILTO=\"\"\n10 4 * * * /bin/date\n@weekly /bin/echo weekly\n@weekly /bin/echo weekly\nPATH=/other\n@hourly /bin/echo archive\n"}
	v, err := compareCron("tenant", "point", 20, live, backup)
	must(t, err)
	if v.CurrentJobs != 3 || len(v.Jobs) != 6 {
		t.Fatal("wrong number of jobs")
	}
	for i, status := range []string{"present", "missing", "rescheduled", "missing", "duplicate", "environment"} {
		if v.Jobs[i].Status != status {
			t.Fatalf("row %d: %s", i, v.Jobs[i].Status)
		}
	}
	selected := &cronSelection{v.Revision, []int{3, 1}, true}
	merged, err := v.selected(selected, false)
	must(t, err)
	want := "# current\n@daily /bin/true\n0 1 * * sun /bin/echo a\\%b\nMAILTO=\"\"\n15 4 * * * /bin/date\n@weekly /bin/echo weekly\nPATH=/bin\n@reboot /bin/echo boot\n"
	if merged.Text != want {
		t.Fatal("merge changed command order, environment or escaping")
	}
	again, err := compareCron("tenant", "point", 20, merged, backup)
	must(t, err)
	if _, err = again.selected(selected, false); err != cronChanged {
		t.Fatal("replayed merge accepted")
	}
	if again.Jobs[1].Status != "present" || again.Jobs[3].Status != "present" {
		t.Fatal("jobs would be duplicated")
	}
	replaced, err := v.selected(&cronSelection{Revision: v.Revision, Confirm: true}, true)
	must(t, err)
	if replaced != backup {
		t.Fatal("replacement lost comments or assignments")
	}
}

func TestCronBindsSelection(t *testing.T) {
	v, err := compareCron("a", "point", 20, cronTable{true, "@weekly /bin/date\n"}, cronTable{true, "@weekly /bin/date\n@midnight /bin/true\nSHELL=/bin/bash\n@daily /bin/echo changed\n"})
	must(t, err)
	other, err := compareCron("a", "point", 0, v.Current, v.Backup)
	must(t, err)
	if other.Revision == v.Revision {
		t.Fatal("review crossed caller")
	}
	for _, ids := range [][]int{nil, {0}, {-1}, {1, 1}, {3}, {2}} {
		if _, err = v.selected(&cronSelection{v.Revision, ids, true}, false); err != invalid {
			t.Fatal("invalid merge accepted", ids)
		}
	}
	if _, err = v.selected(&cronSelection{v.Revision, []int{1}, false}, false); err != denied {
		t.Fatal("unconfirmed merge")
	}
	if _, err = v.selected(&cronSelection{v.Revision, []int{1}, true}, true); err != invalid {
		t.Fatal("mixed mode")
	}
	if _, err = v.selected(&cronSelection{v.Revision, nil, false}, true); err != denied {
		t.Fatal("unconfirmed replacement")
	}
	var q Request
	if readJSON(strings.NewReader("{\"Action\":\"restoreCron\",\"Cron\":{\"Text\":\"unexpected\"}}"), &q) == nil {
		t.Fatal("accepted client-supplied cron data")
	}
	if _, err = compareCron("a", "point", 0, v.Current, cronTable{}); err != missing {
		t.Fatal("absent backup could erase live table")
	}
	if reviewDigest(cronTable{}) == reviewDigest(cronTable{Present: true}) {
		t.Fatal("missing and empty tables conflated")
	}
}

func TestCronInputLimits(t *testing.T) {
	for _, text := range []string{"@daily /bin/true", "@daily \n", "@daily /bin/true\x00\n", "@daily /bin/true\r\n", "* * * *\n", "@daily /bin/echo \u202e\n", "a=b\n\ufeff@daily /bin/true\n", string([]byte{0xff, '\n'}), strings.Repeat("x", 8193) + "\n", strings.Repeat("@daily /bin/true\n", maxCronJobs+1)} {
		if _, err := parseCron(cronTable{true, text}); err == nil {
			t.Fatal("accepted malformed table")
		}
	}
	if _, err := parseCron(cronTable{true, strings.Repeat("a", maxCronBytes+1)}); err != tooLarge {
		t.Fatal("unbounded input")
	}
	v, err := parseCron(cronTable{true, "# comment\n\n*/15\t1-9,11 * JAN-MAR MON-FRI /bin/date +\\%s\n@reboot /bin/true\n"})
	must(t, err)
	if len(v.jobs) != 2 || v.jobs[0].Schedule != "*/15 1-9,11 * JAN-MAR MON-FRI" {
		t.Fatal("cron fields")
	}
}

func TestCronEncryptedUndo(t *testing.T) {
	dir := t.TempDir()
	r := Repository{Account: Account{ID: token()}, Key: filepath.Join(dir, "repo.key"), Work: dir}
	must(t, createKey(r.Key))
	id := token()
	original := cronTable{true, "MAILTO=\"\"\n0 4 * * * /bin/echo private_fixture\n"}
	after := cronTable{true, "@weekly /bin/true\n"}
	must(t, r.saveCronUndo(id, original, after))
	history, err := r.loadCronUndo(id)
	must(t, err)
	if history.Before != original || history.After != reviewDigest(after) {
		t.Fatal("undo state lost")
	}
	path := filepath.Join(dir, "cronundo-"+id)
	raw, err := os.ReadFile(path)
	must(t, err)
	st, err := os.Stat(path)
	must(t, err)
	if st.Mode().Perm() != 0600 || bytes.Contains(raw, []byte("private_fixture")) {
		t.Fatal("undo not private")
	}
	var sealed []byte
	must(t, json.Unmarshal(raw, &sealed))
	if bytes.Contains(sealed, []byte("private_fixture")) {
		t.Fatal("plaintext undo")
	}
	foreign := r
	foreign.ID = token()
	if _, err = foreign.loadCronUndo(id); err == nil {
		t.Fatal("undo crossed repository")
	}
	other := token()
	must(t, writeJSON(filepath.Join(dir, "cronundo-"+other), sealed))
	if _, err = r.loadCronUndo(other); err == nil {
		t.Fatal("undo crossed job")
	}
	sealed[len(sealed)-1] ^= 1
	must(t, writeJSON(path, sealed))
	if _, err = r.loadCronUndo(id); err == nil {
		t.Fatal("corrupt undo accepted")
	}
}

func TestCronAccessHistoryAndRestart(t *testing.T) {
	r := Repository{Account: Account{Identity: Identity{UID: 20}}, Work: t.TempDir()}
	tenant, err := openTenant(r)
	must(t, err)
	now := time.Now()
	point := Point{ID: token(), Partial: true, Parts: []string{"cron"}}
	tenant.state.Points = []Point{point}
	if tenant.cronAccess(20, tenant.state) || len(tenant.visiblePoints(20, tenant.state)) != 0 {
		t.Fatal("default enabled")
	}
	must(t, tenant.request(Request{Action: "policy", CronRecovery: true}, 0, "Administrator", now))
	s := tenant.view()
	if !tenant.cronAccess(20, s) || tenant.cronAccess(23, s) || len(tenant.visiblePoints(20, s)) != 1 || len(tenant.visiblePoints(23, s)) != 0 {
		t.Fatal("access scope")
	}
	p := portable(s)
	if !p.resume(now, nil, token()).CronRecovery || p.validate(Account{Directory: "/srv/lab"}) == nil {
		t.Fatal("vault policy mismatch")
	}
	req := Request{Action: "restoreCron", ID: point.ID, Cron: &cronSelection{token(), []int{0}, true}}
	if tenant.request(req, 23, "Reseller", now) != denied {
		t.Fatal("reseller permission")
	}
	must(t, tenant.request(req, 20, "Account", now))
	s = tenant.view()
	s.Jobs[0].State = "Running"
	s.Jobs[0].Stage = "applyCron"
	id := s.Jobs[0].ID
	if tenant.request(Request{Action: "cancel", ID: id}, 0, "Administrator", now) != busy {
		t.Fatal("allowed cancellation during install")
	}
	must(t, tenant.save(s))
	tenant, err = openTenant(r)
	must(t, err)
	j := tenant.state.Jobs[0]
	if j.State != "Interrupted" || !j.Unconfirmed {
		t.Fatal("ambiguous install not reported")
	}
	j = Job{ID: id, Action: "restoreCron", State: "Completed", UID: 20, Finished: now}
	tenant.state.Jobs = []Job{j}
	must(t, os.WriteFile(filepath.Join(r.Work, "cronundo-"+id), []byte("fixture"), 0600))
	_, err = tenant.cronUndo(tenant.state, id, 20, now)
	must(t, err)
	if _, err = tenant.cronUndo(tenant.state, id, 0, now); err == nil {
		t.Fatal("other actor")
	}
	if _, err = tenant.cronUndo(tenant.state, id, 20, now.Add(cronUndoLifetime)); err == nil {
		t.Fatal("stale undo")
	}
	tenant.expire(now.Add(2 * cronUndoLifetime))
	if _, err = tenant.cronUndo(tenant.state, id, 20, now); err == nil {
		t.Fatal("undo file retained")
	}
	j.outcome(now, context.Canceled, cronUnverified)
	if j.State != "Partial" || !j.Unconfirmed {
		t.Fatal("unknown write hidden")
	}
	j = Job{Action: "restoreCron", Attempt: 1, RetryLimit: 3, DelaySeconds: 5}
	if j.retryable(errors.New("failed")) {
		t.Fatal("automatic retry")
	}
}

func TestCronKeepsShell(t *testing.T) {
	const jail = "SHELL=\"/usr/local/cpanel/bin/jailshell\"\n"
	job := "0 5 * * * /bin/true\n"
	for _, tc := range []struct {
		live, saved, login string
		want               bool
	}{
		{jail + job, "SHELL=/bin/bash\n" + job, "/usr/local/cpanel/bin/jailshell", false},
		{jail + job, job, "/usr/local/cpanel/bin/jailshell", false},
		{jail + job, job + jail, "/usr/local/cpanel/bin/jailshell", false},
		{jail + job, jail + "MAILTO=a@example.test\n" + job, "/usr/local/cpanel/bin/jailshell", true},
		{"", jail + job, "/bin/bash", true},
		{"", "SHELL=/bin/bash\n" + job, "/bin/bash", true},
		{"", "SHELL=/bin/bash\n" + job, "/usr/local/cpanel/bin/noshell", false},
		{"", "# note\n" + job, "/usr/local/cpanel/bin/noshell", true},
		{"SHELL=/bin/bash\n" + job, "SHELL='/bin/bash'\n0 6 * * * /bin/true\n", "", true},
	} {
		if got := keepsShell(cronTable{true, tc.live}, cronTable{true, tc.saved}, tc.login); got != tc.want {
			t.Errorf("%q -> %q (%s): %v", tc.live, tc.saved, tc.login, got)
		}
	}
	review := cronReview{Revision: token(), Current: cronTable{true, jail}, Backup: cronTable{true, job}, otherShell: true}
	if _, err := review.selected(&cronSelection{Revision: review.Revision, Confirm: true}, true); err != cronShell {
		t.Fatal(err)
	}
}
