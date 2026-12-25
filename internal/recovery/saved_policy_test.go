package recovery

import (
	"slices"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestDatabaseFilterPolicy(t *testing.T) {
	basic := plan.CaptureScope{Parts: []string{"mysql"}}
	legacy := struct{ Parts, Include, Exclude []string }{basic.Parts, nil, nil}
	basic.OwnedDumps = map[plan.DatabaseEngine]*plan.DatabaseFilter{plan.MySQLEngine: {Mode: "all", Selected: []string{"alice_live"}}}
	if system.ReviewDigest(basic) != system.ReviewDigest(legacy) {
		t.Fatal("unfiltered job changed retention identity")
	}
	filter := &plan.DatabaseFilter{Mode: "only", Names: []string{"alice_shop", "alice_blog", "alice_shop"}, MaxMiB: 64}
	for _, bad := range []plan.CaptureScope{
		{Parts: []string{"directory"}, MySQL: filter},
		{Parts: []string{"account"}, MySQL: filter},
		{Parts: []string{"mysql"}, Postgres: filter},
		{Parts: []string{"postgres"}, Postgres: &plan.DatabaseFilter{Mode: "only", Names: []string{"template1"}}},
		{Parts: []string{"mysql"}, MySQL: &plan.DatabaseFilter{Mode: "only"}},
		{Parts: []string{"mysql"}, MySQL: &plan.DatabaseFilter{Mode: "except", Names: []string{"../unsafe"}}},
		{Parts: []string{"mysql"}, MySQL: &plan.DatabaseFilter{Mode: "all", MaxMiB: -1}},
		{Parts: []string{"mysql"}, MySQL: &plan.DatabaseFilter{Mode: "all", Names: []string{"shop"}, MaxMiB: 2}},
		{Parts: []string{"mysql"}, MySQL: &plan.DatabaseFilter{Mode: "other", Names: []string{"shop"}}},
	} {
		if bad.Valid(bad.Has("directory")) {
			t.Fatalf("invalid scope %+v", bad)
		}
	}
	item := plan.BackupPlan{Name: "Web", Scope: plan.CaptureScope{Parts: []string{"mysql"}, MySQL: filter}, Times: []plan.Trigger{{At: "00:00"}}}
	plans, err := plan.ChangePlan(nil, item, false)
	testkit.Must(t, err)
	saved := plans[0]
	if !slices.Equal(saved.Scope.MySQL.Names, []string{"alice_blog", "alice_shop"}) || len(filter.Names) != 3 {
		t.Fatal("noncanonical or mutated selection")
	}
	v := job.Portable(job.State{Plans: plans, PostgresRecovery: true})
	testkit.Must(t, v.Validate(account.Account{}))
	restored := Resume(v, time.Now(), nil, system.Token())
	if !restored.PostgresRecovery || restored.Plans[0].Group() != saved.Group() {
		t.Fatal("vault changed database policy")
	}
	if _, due := restored.Due(time.Now().Add(24 * time.Hour)); !due {
		t.Fatal("schedule lost")
	}
	if v.Validate(account.Account{Directory: "/srv/lab"}) == nil {
		t.Fatal("database policy on directory")
	}
}
