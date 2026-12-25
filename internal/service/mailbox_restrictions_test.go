package service

import (
	"os"
	"path/filepath"
	"testing"

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestMailboxRestrictionReview(t *testing.T) {
	r := ftpTestRepo(t)
	const name = "sales@example.test"
	path := filepath.Join(r.Home, mail.MailboxDir(name))
	live := mail.MailboxState{Domains: map[string]bool{"example.test": true}, Users: map[string]mail.MailboxLive{}, Maximum: 40}
	saved := mail.MailboxSettings{Address: name, Login: true, Held: true, QuotaMB: 32}
	point := system.Token()
	review := func(uid uint32) mail.MailboxComparison {
		c := mail.CompareMailbox(r, live, uid, point, saved)
		mail.PlanRestrictions(r, &c, live, uid, point)
		return c
	}
	c := review(0)
	if c.Revision != "" || c.Restrictions == nil || c.Restrictions.After != saved {
		t.Fatal("missing protected creation")
	}
	req := &job.MailboxSelection{Revision: c.Restrictions.Revision, Confirm: true, Restrictions: true}
	testkit.Must(t, c.Approve(req))
	if review(1).Approve(req) != mail.MailboxChanged || c.Approve(&job.MailboxSelection{Revision: req.Revision, Confirm: true}) == nil {
		t.Fatal("action or actor independent consent")
	}
	live.Maximum = 12
	if review(0).Restrictions != nil {
		t.Fatal("creation over quota")
	}
	testkit.Must(t, os.MkdirAll(path, 0700))
	current := mail.MailboxLive{MailboxSettings: mail.MailboxSettings{Address: name, QuotaMB: 12, Incoming: true, Outgoing: true}}
	live.Users[name] = current
	c = review(0)
	if c.Restrictions == nil || c.Restrictions.After.QuotaMB != 12 || !c.Restrictions.After.Incoming || !c.Restrictions.After.Outgoing || !c.Restrictions.After.Login || c.Restrictions.After.Held {
		t.Fatal("overrode a current setting")
	}
	if c.Approve(req) != mail.MailboxChanged {
		t.Fatal("replayed create review against an existing account")
	}
	current.Held, current.Outgoing = true, false
	live.Users[name] = current
	saved.Outgoing, saved.Held = true, false
	live.Maximum = 40
	c = review(0)
	if c.Restrictions == nil || !c.Restrictions.After.Held || c.Restrictions.After.Outgoing || c.Revision == "" {
		t.Fatal("replaced hold or lost independent quota operation")
	}
	if c.Approve(&job.MailboxSelection{Revision: c.Revision, Confirm: true, Restrictions: true}) == nil {
		t.Fatal("quota consent used for restrictions")
	}
	saved.QuotaMB = current.QuotaMB
	equal := review(0)
	if equal.Revision != "" || equal.Restrictions == nil {
		t.Fatal("quota match hid restrictions")
	}
	saved.Login = false
	if review(0).Restrictions != nil {
		t.Fatal("offered to replace hold")
	}
	delete(live.Domains, "example.test")
	saved.Login = true
	if review(0).Restrictions != nil {
		t.Fatal("domain no longer belongs to account")
	}
}

func TestMailboxRestrictionAccess(t *testing.T) {
	tnt := &Tenant{repo: storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice", UID: 501}}}}
	for _, p := range []job.State{{}, {MailboxRecovery: true}, {MailboxRestrictions: true}} {
		if tnt.restrictionAccess(501, p) {
			t.Fatal("missing grant")
		}
	}
	s := job.State{MailboxRecovery: true, MailboxRestrictions: true}
	if !tnt.restrictionAccess(501, s) || !job.Portable(s).MailboxRestrictions || tnt.restrictionAccess(502, s) {
		t.Fatal("grant scope")
	}
	for _, p := range []access.ResellerPolicy{{Defaults: account.ResellerRules{"mailboxes": "allow"}}, {Defaults: account.ResellerRules{"mailRestrictions": "allow"}}, {Defaults: account.ResellerRules{"mailboxes": "never", "mailRestrictions": "allow"}}} {
		if p.Allows(nil, "mailRestrictions", true) {
			t.Fatal("reseller inherited restriction access")
		}
	}
}
