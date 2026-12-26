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
	"thebackup/internal/history"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestDeletedRule(t *testing.T) {
	for _, r := range []deletedRule{{}, {Mode: askDeleted, Email: "root@example.test"}, {Mode: expireDeleted, Days: 7, Email: "root@example.test"}} {
		testkit.Must(t, r.validate())
	}
	for _, r := range []deletedRule{{Days: 30}, {Email: "root@example.test"}, {Mode: askDeleted}, {Mode: askDeleted, Days: 3, Email: "root@example.test"},
		{Mode: expireDeleted, Days: 90}, {Mode: expireDeleted, Days: 6, Email: "root@example.test"}, {Mode: expireDeleted, Days: 3651, Email: "root@example.test"},
		{Mode: expireDeleted, Days: 90, Email: "-oQ/tmp"}, {Mode: "soon", Days: 90, Email: "root@example.test"}} {
		if r.validate() == nil {
			t.Errorf("accepted %+v", r)
		}
	}
}

// Nothing goes before the rule's days are over, and never without an email that
// went out a week earlier.
func TestDeletedClock(t *testing.T) {
	start := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	day := func(n int) time.Time { return start.AddDate(0, 0, n) }
	rule := deletedRule{Mode: expireDeleted, Days: 90}
	for name, c := range map[string]struct {
		rule           deletedRule
		account        deletedAccount
		now            int
		due            int // -1 for never
		warns, expired bool
	}{
		"fresh":                      {rule, deletedAccount{Since: day(0)}, 1, 90, false, false},
		"a week before":              {rule, deletedAccount{Since: day(0)}, 83, 90, true, false},
		"warned":                     {rule, deletedAccount{Since: day(0), Warned: day(83)}, 89, 90, false, false},
		"over":                       {rule, deletedAccount{Since: day(0), Warned: day(83)}, 90, 90, false, true},
		"late email":                 {rule, deletedAccount{Since: day(0), Warned: day(88)}, 94, 95, false, false},
		"gone long ago, no email":    {rule, deletedAccount{Since: day(-400)}, 0, 7, true, false},
		"gone long ago, just warned": {rule, deletedAccount{Since: day(-400), Warned: day(0)}, 6, 7, false, false},
		"kept":                       {rule, deletedAccount{Since: day(-400), Warned: day(-9), Keep: true}, 0, -1, false, false},
		"ask":                        {deletedRule{Mode: askDeleted}, deletedAccount{Since: day(0)}, 0, -1, true, false},
		"asked":                      {deletedRule{Mode: askDeleted}, deletedAccount{Since: day(0), Warned: day(0)}, 999, -1, false, false},
		"no rule":                    {deletedRule{}, deletedAccount{Since: day(-400), Warned: day(-300)}, 0, -1, false, false},
		"clock went back":            {rule, deletedAccount{Since: day(500), Warned: day(600)}, 0, 607, false, false},
	} {
		due := time.Time{}
		if c.due >= 0 {
			due = day(c.due)
		}
		if got := c.rule.due(c.account, day(c.now)); !got.Equal(due) {
			t.Errorf("%s: due %v", name, got)
		}
		if got := c.rule.warns(c.account, day(c.now)); got != c.warns {
			t.Errorf("%s: warns %v", name, got)
		}
		if got := c.rule.expired(c.account, day(c.now)); got != c.expired {
			t.Errorf("%s: expired %v", name, got)
		}
	}
}

func TestDeletedAccountsFollow(t *testing.T) {
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	d := deletedStore{}
	file := filepath.Join(t.TempDir(), "deleted")
	testkit.Must(t, d.open(file))
	alice, bob := system.Token(), system.Token()
	follow := func(missing map[string]string, now time.Time) {
		testkit.Must(t, d.change(func(b *deletedBook) error { b.follow(missing, now); return nil }))
	}
	follow(map[string]string{"alice": alice, "bob": bob}, now)
	follow(map[string]string{"alice": alice, "bob": bob}, now.Add(time.Hour))
	if a := d.snapshot().Accounts["alice"]; !a.Since.Equal(now) {
		t.Fatal("the clock started again", a)
	}
	// Alice is back, and bob continues with another history.
	other := system.Token()
	follow(map[string]string{"bob": other}, now.Add(2*time.Hour))
	book := d.snapshot()
	if len(book.Accounts) != 1 || book.Accounts["bob"].ID != other || !book.Accounts["bob"].Since.Equal(now.Add(2*time.Hour)) {
		t.Fatal(book.Accounts)
	}
}

func TestDeletedWarning(t *testing.T) {
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	old := testHistoryAccount("alice", "101")
	s := Service{tenants: map[string]*Tenant{"alice": {repo: storage.Repository{Account: old}}}}
	testkit.Must(t, s.deleted.open(filepath.Join(t.TempDir(), "deleted")))
	rule := deletedRule{Mode: expireDeleted, Days: 30, Email: "root@example.test"}
	testkit.Must(t, s.deleted.change(func(b *deletedBook) error {
		b.deletedRule = rule
		b.Accounts["alice"] = deletedAccount{ID: old.ID, Since: now.AddDate(0, 0, -200)}
		return nil
	}))
	warned := func() time.Time { return s.deleted.snapshot().Accounts["alice"].Warned }
	// A refused email never starts the clock.
	s.warnDeleted(t.Context(), s.deleted.snapshot(), []string{"alice"}, now, func(context.Context, string) error { return errors.New("no mail server") })
	if !warned().IsZero() || !s.deleted.mailFailed {
		t.Fatal("unsent warning counted")
	}
	var mail string
	send := func(_ context.Context, body string) error { mail = body; return nil }
	s.warnDeleted(t.Context(), s.deleted.snapshot(), []string{"alice"}, now, send)
	if !warned().Equal(now) || s.deleted.mailFailed || !strings.HasPrefix(mail, "To: root@example.test\r\n") || strings.Count(mail, "alice (shop101.test): 2027-01-01") != 2 {
		t.Fatal(warned(), mail)
	}
	// The rule changed while the email was on its way.
	book := s.deleted.snapshot()
	testkit.Must(t, s.deleted.change(func(b *deletedBook) error {
		b.Days = 60
		b.Accounts["alice"] = deletedAccount{ID: old.ID, Since: now}
		return nil
	}))
	s.warnDeleted(t.Context(), book, []string{"alice"}, now, send)
	if !warned().IsZero() {
		t.Fatal("an old warning counted for a new rule")
	}
}

// On a full disk nobody can note that the email went out. It must not go out
// again every few minutes.
func TestDeletedWarningNeedsANote(t *testing.T) {
	now := time.Now()
	old := testHistoryAccount("alice", "101")
	book := deletedBook{deletedRule: deletedRule{Mode: askDeleted, Email: "root@example.test"}, Accounts: map[string]deletedAccount{"alice": {ID: old.ID, Since: now}}}
	dir := filepath.Join(t.TempDir(), "full")
	s := Service{tenants: map[string]*Tenant{"alice": {repo: storage.Repository{Account: old}}}, deleted: deletedStore{file: filepath.Join(dir, "deleted"), book: book}}
	sent := 0
	send := func(context.Context, string) error { sent++; return nil }
	for range 3 {
		s.warnDeleted(t.Context(), s.deleted.snapshot(), []string{"alice"}, now, send)
	}
	if sent != 0 || !s.deleted.mailFailed {
		t.Fatal(sent, s.deleted.mailFailed)
	}
	testkit.Must(t, os.Mkdir(dir, 0700))
	s.warnDeleted(t.Context(), s.deleted.snapshot(), []string{"alice"}, now, send)
	if sent != 1 || s.deleted.mailFailed || s.deleted.snapshot().Accounts["alice"].Warned.IsZero() {
		t.Fatal(sent, s.deleted.mailFailed)
	}
}

func TestDeletedRetries(t *testing.T) {
	now := time.Now()
	d := deletedStore{}
	for state, want := range map[string]bool{"": true, "Interrupted": true, "Paused": true, "Scheduled": false, "Running": false, "Complete": false, "Blocked": false, "Review": false} {
		if got := d.mayStart("alice", orphanRule{OrphanStatus: history.OrphanStatus{State: state, Checked: now}}, now); got != want {
			t.Errorf("%q: %v", state, got)
		}
	}
	if !d.mayStart("alice", orphanRule{OrphanStatus: history.OrphanStatus{State: "Blocked", Checked: now.Add(-24 * time.Hour)}}, now) {
		t.Error("no attempt on the next day")
	}
	protected := orphanRule{OrphanStatus: history.OrphanStatus{State: "Complete", Checked: now, Kept: 1, Until: now.Add(time.Hour)}}
	if d.mayStart("alice", protected, now) || !d.mayStart("alice", protected, now.Add(time.Hour)) {
		t.Error("the end of a protection")
	}
	d.result("alice", orphanStorage, now)
	if d.mayStart("alice", orphanRule{}, now) || !d.mayStart("alice", orphanRule{}, now.Add(time.Hour)) || !d.mayStart("bob", orphanRule{}, now) {
		t.Error("wrong pause after a failed attempt")
	}
	// A result from an earlier deletion of this account says nothing now.
	rule := orphanRule{OrphanStatus: history.OrphanStatus{State: "Complete", Checked: now}}
	if rule.removal(now.Add(time.Minute)).State != "" || rule.removal(now.Add(-time.Minute)).State != "Complete" {
		t.Error("old result")
	}
	rule.Days = 30
	if rule.removal(now.Add(-time.Minute)).State != "" {
		t.Error("age rule taken for a removal")
	}
}

// Reading remote copies takes minutes. A rule that changed meanwhile wins.
func TestDeletedDecisionStillHolds(t *testing.T) {
	d := deletedStore{file: filepath.Join(t.TempDir(), "deleted")}
	set := func(edit func(*deletedBook)) {
		testkit.Must(t, d.change(func(b *deletedBook) error { edit(b); return nil }))
	}
	account := deletedAccount{ID: system.Token(), Since: time.Now().AddDate(-1, 0, 0), Warned: time.Now().AddDate(0, 0, -9)}
	set(func(b *deletedBook) {
		b.deletedRule = deletedRule{Mode: expireDeleted, Days: 30, Email: "root@example.test"}
		b.Accounts["alice"] = account
	})
	book, started := d.snapshot(), 0
	act := func() error { started++; return nil }
	testkit.Must(t, d.whileUnchanged(book, "alice", act))
	for name, edit := range map[string]func(*deletedBook){
		"keep everything": func(b *deletedBook) { b.deletedRule = deletedRule{} },
		"longer":          func(b *deletedBook) { b.Days = 365 },
		"kept":            func(b *deletedBook) { a := account; a.Keep = true; b.Accounts["alice"] = a },
		"returned":        func(b *deletedBook) { delete(b.Accounts, "alice") },
	} {
		set(edit)
		if err := d.whileUnchanged(book, "alice", act); err != deletedChanged {
			t.Errorf("%s: %v", name, err)
		}
		set(func(b *deletedBook) { b.deletedRule = book.deletedRule; b.Accounts["alice"] = account })
	}
	if started != 1 {
		t.Fatal(started)
	}
}

func TestDeletedPlanTakesEverythingUnprotected(t *testing.T) {
	now := time.Now().UTC()
	points := []storage.Point{{ID: system.Token(), Original: system.Token(), Time: now.Add(-time.Hour)}, {ID: system.Token(), Original: system.Token(), Time: now.AddDate(0, 0, -9)}, {ID: system.Token(), Original: system.Token(), Time: now.AddDate(0, 0, -20)}}
	a := testHistoryAccount("alice", "101")
	p := orphanPlan{view: orphanReview{ID: a.ID}, source: orphanSource{account: a, binding: system.Token(), policy: account.SavedPolicy{Notes: map[string]plan.Annotation{points[1].ID: {Pinned: true}}}},
		stores: []orphanStorePlan{{repo: storage.Repository{Account: a}, points: points}}}
	testkit.Must(t, p.prepare(now))
	if len(p.stores[0].drop) != 2 || len(p.stores[0].kept) != 1 || p.stores[0].kept[0].ID != points[1].ID {
		t.Fatal(p.stores[0])
	}
}

func TestDeletedScope(t *testing.T) {
	s := Service{}
	for _, op := range []string{"deletedAccounts", "saveDeletedRule", "keepDeleted", "releaseDeleted", "removeDeleted"} {
		if res, err := s.dispatch(t.Context(), Request{Action: op, Account: "alice"}, 1000); err != refuse.Denied || res.Deleted != nil {
			t.Fatal("private operation", op)
		}
	}
	for _, op := range []string{"keepDeleted", "releaseDeleted", "removeDeleted"} {
		if _, err := s.dispatch(t.Context(), Request{Action: op, Account: "alice", Confirmation: "alice"}, 0); err != deletedChanged {
			t.Fatal(op, err)
		}
	}
	s.deleted.unavailable = true
	if _, err := s.dispatch(t.Context(), Request{Action: "deletedAccounts"}, 0); err != deletedUnavailable {
		t.Fatal(err)
	}
}

func TestContactAddress(t *testing.T) {
	file := filepath.Join(t.TempDir(), "wwwacct.conf")
	testkit.Must(t, os.WriteFile(file, []byte("ADDR 192.0.2.1\nCONTACTEMAIL root, admin@example.test\n"), 0600))
	if got := contactAddress(file); got != "admin@example.test" {
		t.Fatal(got)
	}
	if contactAddress(file+"x") != "" {
		t.Fatal("missing file")
	}
}
