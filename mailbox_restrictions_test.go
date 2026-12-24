package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMailboxRestrictionReview(t *testing.T) {
	r := ftpTestRepo(t)
	const name = "sales@example.test"
	path := filepath.Join(r.Home, mailboxDir(name))
	live := mailboxState{map[string]bool{"example.test": true}, map[string]mailboxLive{}, 40}
	saved := mailboxSettings{Address: name, Login: true, Held: true, QuotaMB: 32}
	point := token()
	review := func(uid uint32) mailboxComparison {
		c := r.compareMailbox(live, uid, point, saved)
		r.planRestrictions(&c, live, uid, point)
		return c
	}
	c := review(0)
	if c.Revision != "" || c.Restrictions == nil || c.Restrictions.After != saved {
		t.Fatal("missing protected creation")
	}
	req := &mailboxSelection{Revision: c.Restrictions.Revision, Confirm: true, Restrictions: true}
	must(t, c.approve(req))
	if review(1).approve(req) != mailboxChanged || c.approve(&mailboxSelection{Revision: req.Revision, Confirm: true}) == nil {
		t.Fatal("action or actor independent consent")
	}
	live.maximum = 12
	if review(0).Restrictions != nil {
		t.Fatal("creation over quota")
	}
	must(t, os.MkdirAll(path, 0700))
	current := mailboxLive{mailboxSettings: mailboxSettings{Address: name, QuotaMB: 12, Incoming: true, Outgoing: true}}
	live.users[name] = current
	c = review(0)
	if c.Restrictions == nil || c.Restrictions.After.QuotaMB != 12 || !c.Restrictions.After.Incoming || !c.Restrictions.After.Outgoing || !c.Restrictions.After.Login || c.Restrictions.After.Held {
		t.Fatal("overrode a current setting")
	}
	if c.approve(req) != mailboxChanged {
		t.Fatal("replayed create review against an existing account")
	}
	current.Held, current.Outgoing = true, false
	live.users[name] = current
	saved.Outgoing, saved.Held = true, false
	live.maximum = 40
	c = review(0)
	if c.Restrictions == nil || !c.Restrictions.After.Held || c.Restrictions.After.Outgoing || c.Revision == "" {
		t.Fatal("replaced hold or lost independent quota operation")
	}
	if c.approve(&mailboxSelection{Revision: c.Revision, Confirm: true, Restrictions: true}) == nil {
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
	delete(live.domains, "example.test")
	saved.Login = true
	if review(0).Restrictions != nil {
		t.Fatal("domain no longer belongs to account")
	}
}

func TestMailboxRestrictionAccess(t *testing.T) {
	tnt := &Tenant{repo: Repository{Account: Account{Identity: Identity{Name: "alice", UID: 501}}}}
	for _, p := range []State{{}, {MailboxRecovery: true}, {MailboxRestrictions: true}} {
		if tnt.restrictionAccess(501, p) {
			t.Fatal("missing grant")
		}
	}
	s := State{MailboxRecovery: true, MailboxRestrictions: true}
	if !tnt.restrictionAccess(501, s) || !portable(s).MailboxRestrictions || tnt.restrictionAccess(502, s) {
		t.Fatal("grant scope")
	}
	for _, p := range []resellerPolicy{{Defaults: resellerRules{"mailboxes": "allow"}}, {Defaults: resellerRules{"mailRestrictions": "allow"}}, {Defaults: resellerRules{"mailboxes": "never", "mailRestrictions": "allow"}}} {
		if p.allows(nil, "mailRestrictions", true) {
			t.Fatal("reseller inherited restriction access")
		}
	}
}
