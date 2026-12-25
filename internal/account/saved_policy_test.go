package account

import (
	"testing"

	"thebackup/internal/plan"
	"thebackup/internal/system"
)

func TestVaultPolicyValidation(t *testing.T) {
	bad := []SavedPolicy{
		{Schedule: "24:00"}, {Calendar: plan.Calendar{Zone: "local/invalid"}}, {Retention: plan.Retention{Last: 1}},
		{AlertEmail: "unsafe\nrecipient"}, {Notes: map[string]plan.Annotation{"latest": {Pinned: true}}},
		{Origins: map[string]string{system.Token(): system.Token()}},
		{Plans: []plan.BackupPlan{{ID: system.Token(), Name: "bad", Scope: plan.CaptureScope{Parts: []string{"home"}, Include: []string{"../escape"}}}}},
		{Plans: []plan.BackupPlan{{ID: system.Token(), Name: "unknown", Scope: plan.CaptureScope{Parts: []string{"unsafe"}}}}},
	}
	for i, p := range bad {
		if p.Validate(Account{}) == nil {
			t.Errorf("accepted invalid policy %d", i)
		}
	}
	if (SavedPolicy{MailRecovery: true}).Validate(Account{Directory: "/srv/lab"}) == nil {
		t.Fatal("directory accepted mailbox access")
	}
}
