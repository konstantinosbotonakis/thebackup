package recovery

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestVaultPortableState(t *testing.T) {
	id, original := system.Token(), system.Token()
	now := time.Date(2026, 12, 24, 17, 30, 0, 0, time.UTC)
	s := job.State{Schedule: "01:00", Retention: plan.Retention{Last: 2}, OnDemand: true, OriginalRestore: true, DatabaseRecovery: true, MailRecovery: true,
		Plans:  []plan.BackupPlan{{Name: "Daily", ID: system.Token(), Scope: plan.CaptureScope{Parts: []string{"home"}}, Times: []plan.Trigger{{At: "08:00", Last: "yesterday", Calendar: plan.Calendar{Zone: "UTC"}}}}},
		Points: []storage.Point{{ID: id, Original: original}}, Notes: map[string]plan.Annotation{id: {Pinned: true, Note: "keep"}},
		Jobs:      []job.Job{{ID: system.Token(), Action: "restoreDatabase", State: "Queued", Path: "not-portable", CleanupUser: "ephemeral-user"}},
		LastAlert: now, LastRequest: now, Checked: now}
	p := job.Portable(s)
	testkit.Must(t, p.Validate(account.Account{}))
	b, err := json.Marshal(p)
	testkit.Must(t, err)
	for _, word := range []string{"ephemeral-user", "not-portable", "Queued", "yesterday", "LastRequest", "Checked", "LastAlert"} {
		if strings.Contains(string(b), word) {
			t.Fatalf("transient field included: %s", word)
		}
	}
	if s.Plans[0].Times[0].Last != "yesterday" {
		t.Fatal("backup altered live schedule")
	}
	newID := system.Token()
	resumed := Resume(p, now, []storage.Point{{ID: newID, Original: original}}, system.Token())
	if !resumed.ExpiryHold || !resumed.Notes[newID].Pinned || resumed.Notes[newID].Note != "keep" || !resumed.DatabaseRecovery || len(resumed.Jobs) != 0 {
		t.Fatal("incorrect restore")
	}
	if p.Plans[0].Times[0].Last != "" {
		t.Fatal("mutated recovery approval")
	}
	if _, due := resumed.Due(now); due {
		t.Fatal("outage slot replayed")
	}
	if _, due := resumed.Due(now.Add(24 * time.Hour)); !due {
		t.Fatal("next run missed")
	}
}

func TestRebuildIdentity(t *testing.T) {
	point := storage.Point{ID: system.Token(), Original: system.Token(), Tree: system.Token(), Group: "group", Partial: true}
	copy := point
	copy.ID = system.Token()
	testkit.Must(t, VerifyRebuild([]storage.Point{point}, []storage.Point{copy}))
	for _, mutate := range []func(*storage.Point){
		func(p *storage.Point) { p.Tree = system.Token() }, func(p *storage.Point) { p.Original = system.Token() }, func(p *storage.Point) { p.Partial = false }, func(p *storage.Point) { p.Group = "other" },
	} {
		other := copy
		mutate(&other)
		if VerifyRebuild([]storage.Point{point}, []storage.Point{other}) == nil {
			t.Fatal("accepted different snapshot")
		}
	}
	if VerifyRebuild(nil, nil) == nil || VerifyRebuild([]storage.Point{point}, []storage.Point{copy, copy}) == nil {
		t.Fatal("bad inventory accepted")
	}
}

func TestVaultAfterWrongClock(t *testing.T) {
	now := time.Date(2026, 12, 24, 6, 30, 0, 0, time.UTC)
	cfg := VaultSchedule{LastSlot: "2031-01-01", VaultStatus: VaultStatus{Configured: true, Schedule: "02:30"}}
	if !cfg.Due(now) {
		t.Fatal("a corrected clock stops the vault for years")
	}
	cfg.LastSlot = now.Format(time.DateOnly)
	if cfg.Due(now) {
		t.Fatal("second backup on the same day")
	}
}
