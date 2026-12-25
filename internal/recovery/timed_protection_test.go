package recovery

import (
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestTimedProtectionVault(t *testing.T) {
	now := time.Now().UTC()
	first, second, original, target := system.Token(), system.Token(), system.Token(), system.Token()
	until := now.Add(24 * time.Hour)
	p := account.SavedPolicy{Notes: map[string]plan.Annotation{first: {Pinned: true, Until: until}, second: {Pinned: true, Until: until.Add(time.Hour)}}, Origins: map[string]string{first: original, second: original}}
	testkit.Must(t, p.Validate(account.Account{}))
	pts := []storage.Point{{ID: target, Original: original}}
	resumed := Resume(p, now, pts, system.Token())
	if !resumed.Notes[target].Until.Equal(until.Add(time.Hour)) {
		t.Fatal("longer window lost")
	}
	p.Notes[second] = plan.Annotation{Pinned: true}
	if got := remapNotes(p, pts)[target]; !got.Pinned || !got.Until.IsZero() {
		t.Fatal("permanent protection shortened")
	}
	p.Notes[first] = plan.Annotation{Until: until}
	if p.Validate(account.Account{}) == nil {
		t.Fatal("orphaned deadline accepted")
	}
	for days, mark := range map[int]plan.Annotation{1: {}, -1: {Pinned: true}, 36501: {Pinned: true}} {
		if _, err := job.Update((plan.Annotation{}), mark, nil, days, now); err == nil {
			t.Fatal("invalid duration")
		}
	}
}
