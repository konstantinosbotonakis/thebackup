package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/cron"
	"thebackup/internal/job"
	"thebackup/internal/recovery"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestCronBindsSelection(t *testing.T) {
	v, err := cron.CompareCron("a", "point", 20, cron.Table{Present: true, Text: "@weekly /bin/date\n"}, cron.Table{Present: true, Text: "@weekly /bin/date\n@midnight /bin/true\nSHELL=/bin/bash\n@daily /bin/echo changed\n"})
	testkit.Must(t, err)
	other, err := cron.CompareCron("a", "point", 0, v.Current, v.Backup)
	testkit.Must(t, err)
	if other.Revision == v.Revision {
		t.Fatal("review crossed caller")
	}
	for _, ids := range [][]int{nil, {0}, {-1}, {1, 1}, {3}, {2}} {
		if _, err = v.Selected(&job.CronSelection{Revision: v.Revision, Selected: ids, Confirm: true}, false); err != refuse.Invalid {
			t.Fatal("invalid merge accepted", ids)
		}
	}
	if _, err = v.Selected(&job.CronSelection{Revision: v.Revision, Selected: []int{1}, Confirm: false}, false); err != refuse.Denied {
		t.Fatal("unconfirmed merge")
	}
	if _, err = v.Selected(&job.CronSelection{Revision: v.Revision, Selected: []int{1}, Confirm: true}, true); err != refuse.Invalid {
		t.Fatal("mixed mode")
	}
	if _, err = v.Selected(&job.CronSelection{Revision: v.Revision, Selected: nil, Confirm: false}, true); err != refuse.Denied {
		t.Fatal("unconfirmed replacement")
	}
	var q Request
	if system.ReadJSON(strings.NewReader("{\"Action\":\"restoreCron\",\"Cron\":{\"Text\":\"unexpected\"}}"), &q) == nil {
		t.Fatal("accepted client-supplied cron data")
	}
	if _, err = cron.CompareCron("a", "point", 0, v.Current, cron.Table{}); err != refuse.Missing {
		t.Fatal("absent backup could erase live table")
	}
	if system.ReviewDigest(cron.Table{}) == system.ReviewDigest(cron.Table{Present: true}) {
		t.Fatal("missing and empty tables conflated")
	}
}

func TestCronAccessHistoryAndRestart(t *testing.T) {
	r := storage.Repository{Account: account.Account{Identity: account.Identity{UID: 20}}, Work: t.TempDir()}
	tenant, err := openTenant(r)
	testkit.Must(t, err)
	now := time.Now()
	point := storage.Point{ID: system.Token(), Partial: true, Parts: []string{"cron"}}
	tenant.state.Points = []storage.Point{point}
	if tenant.cronAccess(20, tenant.state) || len(tenant.visiblePoints(20, tenant.state)) != 0 {
		t.Fatal("default enabled")
	}
	testkit.Must(t, tenant.request(Request{Action: "policy", CronRecovery: true}, 0, "Administrator", now))
	s := tenant.view()
	if !tenant.cronAccess(20, s) || tenant.cronAccess(23, s) || len(tenant.visiblePoints(20, s)) != 1 || len(tenant.visiblePoints(23, s)) != 0 {
		t.Fatal("access scope")
	}
	p := job.Portable(s)
	if !recovery.Resume(p, now, nil, system.Token()).CronRecovery || p.Validate(account.Account{Directory: "/srv/lab"}) == nil {
		t.Fatal("vault policy mismatch")
	}
	req := Request{Action: "restoreCron", ID: point.ID, Cron: &job.CronSelection{Revision: system.Token(), Selected: []int{0}, Confirm: true}}
	if tenant.request(req, 23, "Reseller", now) != refuse.Denied {
		t.Fatal("reseller permission")
	}
	testkit.Must(t, tenant.request(req, 20, "Account", now))
	s = tenant.view()
	s.Jobs[0].State = "Running"
	s.Jobs[0].Stage = "applyCron"
	id := s.Jobs[0].ID
	if tenant.request(Request{Action: "cancel", ID: id}, 0, "Administrator", now) != refuse.Busy {
		t.Fatal("allowed cancellation during install")
	}
	testkit.Must(t, tenant.save(s))
	tenant, err = openTenant(r)
	testkit.Must(t, err)
	j := tenant.state.Jobs[0]
	if j.State != "Interrupted" || !j.Unconfirmed {
		t.Fatal("ambiguous install not reported")
	}
	j = job.Job{ID: id, Action: "restoreCron", State: "Completed", UID: 20, Finished: now}
	tenant.state.Jobs = []job.Job{j}
	testkit.Must(t, os.WriteFile(filepath.Join(r.Work, "cronundo-"+id), []byte("fixture"), 0600))
	_, err = tenant.cronUndo(tenant.state, id, 20, now)
	testkit.Must(t, err)
	if _, err = tenant.cronUndo(tenant.state, id, 0, now); err == nil {
		t.Fatal("other actor")
	}
	if _, err = tenant.cronUndo(tenant.state, id, 20, now.Add(cron.UndoLifetime)); err == nil {
		t.Fatal("stale undo")
	}
	tenant.expire(now.Add(2 * cron.UndoLifetime))
	if _, err = tenant.cronUndo(tenant.state, id, 20, now); err == nil {
		t.Fatal("undo file retained")
	}
	outcome(&j, now, context.Canceled, cron.Unverified)
	if j.State != "Partial" || !j.Unconfirmed {
		t.Fatal("unknown write hidden")
	}
	j = job.Job{Action: "restoreCron", Attempt: 1, RetryLimit: 3, DelaySeconds: 5}
	if j.Retryable(errors.New("failed")) {
		t.Fatal("automatic retry")
	}
}
