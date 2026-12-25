package job

import (
	"testing"

	"thebackup/internal/plan"
	"thebackup/internal/storage"
	"thebackup/internal/testkit"
)

func TestLockWindows(t *testing.T) {
	for _, test := range []struct {
		p       plan.Retention
		minimum int
	}{
		{plan.Retention{Last: 2, Daily: 7}, 9}, {plan.Retention{Last: 2, Weekly: 3}, 26}, {plan.Retention{Last: 2, Monthly: 1}, 38}, {plan.Retention{Last: 2, Monthly: 2, Daily: 90}, 108},
	} {
		if test.p.ValidLock(test.minimum-1) || !test.p.ValidLock(test.minimum) || !test.p.ValidLock(0) {
			t.Fatal(test)
		}
	}
	if (plan.Retention{}).ValidLock(-1) || (plan.Retention{}).ValidLock(36501) {
		t.Fatal("invalid lock duration")
	}
	p := storage.Policy{Name: "cold", Mode: storage.Active, LockDays: 7}
	if !p.Valid("s3") || p.Valid("sftp") || p.Valid("local") {
		t.Fatal("wrong backend")
	}
	l := storage.EffectiveLimits([]storage.Rule{{Policy: p}, {Policy: storage.Policy{LockDays: 15}}})
	if l.LockDays != 15 {
		t.Fatal("parent protection weakened")
	}
	item := plan.BackupPlan{Name: "Locked", LockDays: 12, Scope: plan.CaptureScope{Parts: []string{"account"}}}
	plans, err := plan.ChangePlan(nil, item, false)
	testkit.Must(t, err)
	item = plans[0]
	item.LockDays = 0
	if _, err = plan.ChangePlan(plans, item, false); err != plan.LockWindow {
		t.Fatal("downgrade accepted")
	}
	state := State{Plans: plans, LockDays: 12}
	if Portable(state).LockDays != 12 || Portable(state).Plans[0].LockDays != 12 {
		t.Fatal("lock policy lost")
	}
	for _, tag := range []string{"0", "-1", "36501", "13.5", "", "003", "abc"} {
		var pt storage.Point
		if pt.ReadTags([]string{"account", "tb-lock:" + tag}) == nil {
			t.Fatal("invalid tag", tag)
		}
	}
	var pt storage.Point
	testkit.Must(t, pt.ReadTags([]string{"account", "tb-lock:19"}))
	if pt.LockDays != 19 || pt.ReadTags([]string{"tb-lock:19"}) == nil {
		t.Fatal("invalid tag handling")
	}
	if (storage.Repository{}).RequireProtection(t.Context()) != storage.LockRequired {
		t.Fatal("unlocked destination accepted")
	}
}
