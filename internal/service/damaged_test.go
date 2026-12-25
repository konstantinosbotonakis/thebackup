package service

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/groups"
	"thebackup/internal/history"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// Reading the files needs root, so tests/damaged.sh covers that part.

// The choice to keep the backups of a deleted account, and the clock of the
// rule, must survive a time in which nobody can read the account.
func TestDamagedAccountKeepsItsChoice(t *testing.T) {
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	s := Service{tenants: map[string]*Tenant{}, damaged: map[string]bool{"alice": true, "never": true}}
	testkit.Must(t, s.deleted.open(filepath.Join(t.TempDir(), "deleted")))
	kept := deletedAccount{ID: system.Token(), Since: now.AddDate(0, 0, -200), Keep: true}
	testkit.Must(t, s.deleted.change(func(b *deletedBook) error {
		b.deletedRule = deletedRule{Mode: expireDeleted, Days: 30, Email: "root@example.test"}
		b.Accounts["alice"] = kept
		b.Accounts["bob"] = deletedAccount{ID: system.Token(), Since: now}
		return nil
	}))
	s.followDeleted(now)
	if got := s.deleted.snapshot().Accounts; len(got) != 1 || got["alice"] != kept {
		t.Fatal("choice lost or a damaged account counted as deleted", got)
	}
	v, err := s.deletedView(now)
	testkit.Must(t, err)
	if len(v.Accounts) != 0 {
		t.Fatal("offered for deletion", v.Accounts)
	}
}

func TestDamagedHistoryNeverExpires(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root")
	}
	s := Service{tenants: map[string]*Tenant{}, damaged: map[string]bool{"alice": true}, wake: make(chan struct{}, 1)}
	testkit.Must(t, s.orphans.open(filepath.Join(t.TempDir(), "orphans")))
	commit := func(name string) orphanRule {
		r := orphanRule{OrphanStatus: history.OrphanStatus{Account: name, ID: system.Token(), State: "Scheduled", Days: 30, Next: time.Now().Add(-time.Hour).UTC()}, Binding: system.Token(), Inventory: system.Token()}
		testkit.Must(t, s.orphans.commit(&r))
		s.expireOrphan(t.Context(), r)
		rules, err := s.orphans.snapshot()
		testkit.Must(t, err)
		return rules[r.ID]
	}
	if r := commit("alice"); r.State != "Scheduled" || r.Next.IsZero() {
		t.Fatal("the rule of a damaged account changed", r.State)
	}
	if r := commit("gone"); r.State != "Blocked" {
		t.Fatal("unknown account", r.State)
	}
}

// One account of a shared job cannot be read after a restart. The others go on.
func TestSharedJobWithoutDamagedAccount(t *testing.T) {
	now := time.Now()
	g := sampleGroup()
	g.Plan.ID, g.Version = system.Token(), system.Token()
	run := func(damaged map[string]bool) groupRun {
		tenant := &Tenant{repo: storage.Repository{Work: t.TempDir()}}
		s := Service{tenants: map[string]*Tenant{"bob": tenant}, damaged: damaged, wake: make(chan struct{}, 1)}
		s.groups.jobs, s.groups.wake = []groups.GroupJob{g}, make(chan struct{}, 1)
		s.runs.file = filepath.Join(t.TempDir(), "runs")
		r := s.newRun(g, groups.Preview{Members: []groups.Member{{Name: "alice"}, {Name: "bob"}}}, s.tenants, true, now)
		testkit.Must(t, s.runs.save(r))
		testkit.Must(t, tenant.queueGroup(g, groups.Member{}, "", now, r))
		r.Phase, r.Counts.Queued = "Waiting", 2
		testkit.Must(t, s.runs.save(r))
		s.advanceRuns(t.Context(), now, "", true, false)
		if released(tenant.view().Jobs[0]) {
			tenant.state.Jobs[0].State = "Completed"
			s.advanceRuns(t.Context(), now, "", true, false)
		}
		return s.runs.snapshot()[0]
	}
	if r := run(map[string]bool{"alice": true}); r.Phase != "Done" || r.Status != "Partial" || r.Counts.Completed != 1 || r.Counts.Interrupted != 1 || !r.valid() {
		t.Fatal("the others wait", r.Phase, r.Status, r.Counts)
	}
	if r := run(nil); r.Phase != "Waiting" {
		t.Fatal("a missing receipt was guessed", r.Phase)
	}
}

func TestDamagedAccountIsShown(t *testing.T) {
	good := &Tenant{repo: storage.Repository{Account: account.Account{Directory: "/srv/reports", Identity: account.Identity{Name: "reports"}}}, resellers: &resellerStore{}}
	s := Service{tenants: map[string]*Tenant{"reports": good}, damaged: map[string]bool{"alice": true}}
	res, err := s.dispatch(t.Context(), Request{Action: "list"}, 0)
	testkit.Must(t, err)
	if len(res.Accounts) != 2 || res.Accounts[0].Name != "alice" || !res.Accounts[0].Damaged || res.Accounts[1].Damaged {
		t.Fatal(res.Accounts)
	}
	if res, _ := s.dispatch(t.Context(), Request{Action: "list"}, 1050); len(res.Accounts) != 0 {
		t.Fatal("shown to a customer")
	}
	status := Request{Action: "status", Account: "alice"}
	if _, err := s.dispatch(t.Context(), status, 0); err != accountDamaged {
		t.Fatal("the administrator does not get the reason", err)
	}
	if _, err := s.dispatch(t.Context(), status, 1050); err != refuse.Denied {
		t.Fatal("a customer learns about an account", err)
	}
	if p := s.vaultProblem(); !strings.Contains(p, "alice") || (&Service{}).vaultProblem() != "" {
		t.Fatal("the vault says nothing", p)
	}
	if err := s.mayEnrol("alice"); !errors.Is(err, accountDamaged) || s.mayEnrol("newshop") != nil {
		t.Fatal(err)
	}
	if err := s.removeLocation(storage.Book{Profiles: map[string]storage.Profile{"nas": {Policy: storage.Policy{Name: "nas"}}}}, locationName{Destination: "nas"}); err != damagedMayUseThis {
		t.Fatal("a place that may still be in use can go", err)
	}
}
