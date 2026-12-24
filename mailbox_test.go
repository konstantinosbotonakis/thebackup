package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMailboxInventory(t *testing.T) {
	domains := map[string]bool{"example.test": true}
	row := mailboxRow{"team@example.test", "example.test", "team", "1048576", "234", "0", "0", "1", "1"}
	rows := []mailboxRow{{Email: "Main Account"}, row}
	users, err := parseMailboxes(rows, domains)
	must(t, err)
	if len(users) != 1 || users[row.Email].QuotaMB != 1 || !users[row.Email].Held || !users[row.Email].Outgoing {
		t.Fatal("mail settings lost")
	}
	for _, edit := range []func(*mailboxRow){
		func(b *mailboxRow) { b.Quota = "1234" },
		func(b *mailboxRow) { b.Used = "-1" },
		func(b *mailboxRow) { b.Login = "" },
		func(b *mailboxRow) { b.Incoming = "2" },
		func(b *mailboxRow) { b.Outgoing = "" },
		func(b *mailboxRow) { b.Held = "true" },
		func(b *mailboxRow) { b.Email = "cpanel@example.test"; b.User = "cpanel" },
		func(b *mailboxRow) { b.Email = "bad../name@example.test" },
		func(b *mailboxRow) { b.Domain = "sibling.test"; b.Email = "team@sibling.test" },
		func(b *mailboxRow) { b.User = "other" },
	} {
		bad := row
		edit(&bad)
		if _, err = parseMailboxes([]mailboxRow{bad}, domains); err != mailboxUnavailable {
			t.Fatal("accepted inconsistent inventory", bad)
		}
	}
	if _, err = parseMailboxes(append(rows, row), domains); err == nil {
		t.Fatal("duplicate account")
	}
	if _, err = parseMailboxes(nil, domains); err == nil {
		t.Fatal("absent list")
	}
}

func TestMailboxIndexIntegrity(t *testing.T) {
	r := ftpTestRepo(t)
	idx := mailboxIndex{1, r.Name, r.ID, []mailboxSettings{{Address: "mail@example.test", Login: true}}}
	data, err := json.Marshal(idx)
	must(t, err)
	_, err = r.decodeMailboxes(data)
	must(t, err)
	for _, pair := range [][2]string{{"alice", "carol"}, {r.ID, token()}, {"mail@example.test", "mail@bad/path"}, {`"QuotaMB":0`, `"QuotaMB":-1`}, {`"Login":true,`, ""}, {`"Login":true,`, `"Login":true,"Login":false,`}} {
		if _, err = r.decodeMailboxes(bytes.ReplaceAll(data, []byte(pair[0]), []byte(pair[1]))); err != invalid {
			t.Fatal(pair[0])
		}
	}
	dir := t.TempDir()
	must(t, os.Symlink(filepath.Join(dir, "missing"), filepath.Join(dir, mailboxIndexName)))
	if r.stageMailboxes(t.Context(), dir, BackupPlan{}) != invalid {
		t.Fatal("reserved path accepted")
	}
}

func TestMailboxApproval(t *testing.T) {
	r := ftpTestRepo(t)
	name := "team@example.test"
	path := filepath.Join(r.Home, mailboxDir(name))
	live := mailboxState{map[string]bool{"example.test": true}, map[string]mailboxLive{}, maxMailboxQuota}
	saved := mailboxSettings{Address: name, QuotaMB: 32}
	point := token()
	preview := func() mailboxComparison { return r.compareMailbox(live, 87, point, saved) }
	c := preview()
	approve := &mailboxSelection{Revision: c.Revision, Confirm: true}
	must(t, c.approve(approve))
	if c.approve(nil) != denied || r.compareMailbox(live, 88, point, saved).approve(approve) != mailboxChanged || r.compareMailbox(live, 87, token(), saved).approve(approve) != mailboxChanged {
		t.Fatal("unbound selection")
	}
	for _, flag := range []*bool{&saved.Outgoing, &saved.Incoming, &saved.Login, &saved.Held} {
		*flag = true
		if preview().Revision != "" {
			t.Fatal("unsafe recreation")
		}
		*flag = false
	}
	delete(live.domains, "example.test")
	if preview().Revision != "" {
		t.Fatal("domain no longer owned")
	}
	live.domains["example.test"] = true
	must(t, os.MkdirAll(filepath.Dir(path), 0700))
	must(t, os.Symlink(filepath.Join(r.Home, "no-such-folder"), path))
	if preview().Revision != "" {
		t.Fatal("dangling link accepted")
	}
	must(t, os.Remove(path))
	must(t, os.Mkdir(path, 0700))
	if preview().Revision != "" {
		t.Fatal("untracked mailbox data could be exposed")
	}
	current := mailboxLive{mailboxSettings: mailboxSettings{Address: name, QuotaMB: 64, Held: true}, used: 32<<20 + 1}
	live.users[name] = current
	if preview().Revision != "" {
		t.Fatal("quota below usage")
	}
	current.used = 32 << 20
	live.users[name] = current
	c = preview()
	must(t, c.approve(&mailboxSelection{Revision: c.Revision, Confirm: true}))
	if c.approve(approve) != mailboxChanged {
		t.Fatal("approval changed from creation to quota update")
	}
	must(t, os.Rename(path, path+"-old"))
	must(t, os.Mkdir(path, 0700))
	if preview().Revision == c.Revision {
		t.Fatal("mailbox directory replaced")
	}
	live.maximum = 20
	if preview().Revision != "" {
		t.Fatal("exceeds plan")
	}
	saved.QuotaMB = 0
	if preview().Revision != "" {
		t.Fatal("unlimited when capped")
	}
}

func TestMailboxPermissions(t *testing.T) {
	tenant := &Tenant{repo: Repository{Account: Account{Identity: Identity{Name: "alice", UID: 1020}, ID: token()}}}
	s := State{MailRecovery: true}
	p := BackupPlan{ID: token(), Scope: CaptureScope{Parts: []string{"mailboxes"}}}
	var pt Point
	must(t, pt.readTags([]string{"account", "tb-mailboxes:1", p.tag()}))
	if !pt.MailboxIndex || !pt.Partial || pt.files() {
		t.Fatal("unexpected settings scope")
	}
	s.Points = []Point{pt, {Partial: true, Parts: []string{"home", "mailboxes"}, MailboxIndex: true}}
	for _, uid := range []uint32{1020, 1021} {
		visible := tenant.visiblePoints(uid, s)
		if len(visible) != 1 || visible[0].MailboxIndex || strings.Join(visible[0].Parts, ",") != "home" {
			t.Fatal("settings leaked")
		}
	}
	s.MailboxRecovery = true
	if len(tenant.visiblePoints(1020, s)) != 2 || len(tenant.visiblePoints(1021, s)) != 1 || !portable(s).MailboxRecovery {
		t.Fatal("incorrect grant")
	}
	tenant.repo.Directory = "/srv/reports"
	if tenant.mailboxAccess(0, s) || p.Scope.valid(true) {
		t.Fatal("directory mailbox access")
	}
	if !(Job{Stage: "applyMailbox"}).committing() {
		t.Fatal("unsafe cancellation")
	}
}

func TestMailboxPage(t *testing.T) {
	entries := make([]mailboxSettings, 123)
	for i := range entries {
		entries[i].Address = fmt.Sprintf("sales%03d@example.test", i)
	}
	for _, tc := range []struct {
		q           string
		start       uint32
		size, total int
		first       string
	}{
		{"", 0, 50, 123, "sales000"}, {"", 50, 50, 123, "sales050"}, {"", 100, 23, 123, "sales100"},
		{"  SALES0 ", 50, 50, 100, "sales050"}, {"sales12", 0, 3, 3, "sales120"}, {"none", 0, 0, 0, ""},
	} {
		page, total, err := mailboxPage(entries, tc.q, tc.start)
		must(t, err)
		if total != tc.total || len(page) != tc.size || len(page) > 0 && !strings.HasPrefix(page[0].Address, tc.first) {
			t.Fatal(tc, total, len(page))
		}
	}
	for _, cursor := range []uint32{23, 123, ^uint32(0)} {
		if _, _, err := mailboxPage(entries, "sales12", cursor); err != invalid {
			t.Fatal("out of range", cursor)
		}
	}
}

func TestMailboxScale(t *testing.T) {
	if os.Getenv("TEST_PERFORMANCE") != "1" {
		t.Skip("set TEST_PERFORMANCE=1")
	}
	r := ftpTestRepo(t)
	entries := make([]mailboxSettings, maxMailboxCount)
	for i := range entries {
		entries[i].Address = fmt.Sprintf("box%05d@example.test", i)
		entries[i].Login = true
	}
	data, err := json.Marshal(mailboxIndex{1, r.Name, r.ID, entries})
	must(t, err)
	start := time.Now()
	list, err := r.decodeMailboxes(data)
	must(t, err)
	if len(list) != maxMailboxCount || len(data) > 4<<20 {
		t.Fatal("inventory limit")
	}
	t.Logf("decoded and checked %d mailbox settings (%d bytes) in %v", len(list), len(data), time.Since(start))
	live := mailboxState{map[string]bool{"example.test": true}, map[string]mailboxLive{}, maxMailboxQuota}
	id := token()
	start = time.Now()
	page, total, err := mailboxPage(list, "", 0)
	must(t, err)
	if total != maxMailboxCount || len(page) != mailboxPageSize {
		t.Fatal("incomplete page")
	}
	review := mailboxReview{Total: total}
	for _, saved := range page {
		c := r.compareMailbox(live, 0, id, saved)
		r.planRestrictions(&c, live, 0, id)
		if c.Revision != "" || c.Restrictions == nil || !c.Restrictions.After.Login || !digest.MatchString(c.Restrictions.Revision) {
			t.Fatal("unsafe restriction review")
		}
		review.Accounts = append(review.Accounts, c)
	}
	output, err := json.Marshal(review)
	must(t, err)
	if len(output) > 32<<10 || len(review.Accounts) != mailboxPageSize {
		t.Fatal("unbounded review")
	}
	t.Logf("reviewed and encoded first %d of %d restricted mailboxes (%d bytes) in %v", len(page), len(list), len(output), time.Since(start))
}
