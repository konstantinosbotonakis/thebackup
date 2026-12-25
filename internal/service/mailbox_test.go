package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestMailboxIndexIntegrity(t *testing.T) {
	r := ftpTestRepo(t)
	idx := mail.MailboxIndex{Version: 1, Account: r.Name, Repository: r.ID, Entries: []mail.MailboxSettings{{Address: "mail@example.test", Login: true}}}
	data, err := json.Marshal(idx)
	testkit.Must(t, err)
	_, err = mail.DecodeMailboxes(r, data)
	testkit.Must(t, err)
	for _, pair := range [][2]string{{"alice", "carol"}, {r.ID, system.Token()}, {"mail@example.test", "mail@bad/path"}, {`"QuotaMB":0`, `"QuotaMB":-1`}, {`"Login":true,`, ""}, {`"Login":true,`, `"Login":true,"Login":false,`}} {
		if _, err = mail.DecodeMailboxes(r, bytes.ReplaceAll(data, []byte(pair[0]), []byte(pair[1]))); err != refuse.Invalid {
			t.Fatal(pair[0])
		}
	}
	dir := t.TempDir()
	testkit.Must(t, os.Symlink(filepath.Join(dir, "missing"), filepath.Join(dir, plan.MailboxIndexName)))
	if mail.StageMailboxes(t.Context(), r, dir, plan.BackupPlan{}) != refuse.Invalid {
		t.Fatal("reserved path accepted")
	}
}

func TestMailboxApproval(t *testing.T) {
	r := ftpTestRepo(t)
	name := "team@example.test"
	path := filepath.Join(r.Home, mail.MailboxDir(name))
	live := mail.MailboxState{Domains: map[string]bool{"example.test": true}, Users: map[string]mail.MailboxLive{}, Maximum: mail.MaxMailboxQuota}
	saved := mail.MailboxSettings{Address: name, QuotaMB: 32}
	point := system.Token()
	preview := func() mail.MailboxComparison { return mail.CompareMailbox(r, live, 87, point, saved) }
	c := preview()
	approve := &job.MailboxSelection{Revision: c.Revision, Confirm: true}
	testkit.Must(t, c.Approve(approve))
	if c.Approve(nil) != refuse.Denied || mail.CompareMailbox(r, live, 88, point, saved).Approve(approve) != mail.MailboxChanged || mail.CompareMailbox(r, live, 87, system.Token(), saved).Approve(approve) != mail.MailboxChanged {
		t.Fatal("unbound selection")
	}
	for _, flag := range []*bool{&saved.Outgoing, &saved.Incoming, &saved.Login, &saved.Held} {
		*flag = true
		if preview().Revision != "" {
			t.Fatal("unsafe recreation")
		}
		*flag = false
	}
	delete(live.Domains, "example.test")
	if preview().Revision != "" {
		t.Fatal("domain no longer owned")
	}
	live.Domains["example.test"] = true
	testkit.Must(t, os.MkdirAll(filepath.Dir(path), 0700))
	testkit.Must(t, os.Symlink(filepath.Join(r.Home, "no-such-folder"), path))
	if preview().Revision != "" {
		t.Fatal("dangling link accepted")
	}
	testkit.Must(t, os.Remove(path))
	testkit.Must(t, os.Mkdir(path, 0700))
	if preview().Revision != "" {
		t.Fatal("untracked mailbox data could be exposed")
	}
	current := mail.MailboxLive{MailboxSettings: mail.MailboxSettings{Address: name, QuotaMB: 64, Held: true}, Used: 32<<20 + 1}
	live.Users[name] = current
	if preview().Revision != "" {
		t.Fatal("quota below usage")
	}
	current.Used = 32 << 20
	live.Users[name] = current
	c = preview()
	testkit.Must(t, c.Approve(&job.MailboxSelection{Revision: c.Revision, Confirm: true}))
	if c.Approve(approve) != mail.MailboxChanged {
		t.Fatal("approval changed from creation to quota update")
	}
	testkit.Must(t, os.Rename(path, path+"-old"))
	testkit.Must(t, os.Mkdir(path, 0700))
	if preview().Revision == c.Revision {
		t.Fatal("mailbox directory replaced")
	}
	live.Maximum = 20
	if preview().Revision != "" {
		t.Fatal("exceeds plan")
	}
	saved.QuotaMB = 0
	if preview().Revision != "" {
		t.Fatal("unlimited when capped")
	}
}

func TestMailboxPermissions(t *testing.T) {
	tenant := &Tenant{repo: storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice", UID: 1020}, ID: system.Token()}}}
	s := job.State{MailRecovery: true}
	p := plan.BackupPlan{ID: system.Token(), Scope: plan.CaptureScope{Parts: []string{"mailboxes"}}}
	var pt storage.Point
	testkit.Must(t, pt.ReadTags([]string{"account", "tb-mailboxes:1", p.Tag()}))
	if !pt.MailboxIndex || !pt.Partial || pt.HasFiles() {
		t.Fatal("unexpected settings scope")
	}
	s.Points = []storage.Point{pt, {Partial: true, Parts: []string{"home", "mailboxes"}, MailboxIndex: true}}
	for _, uid := range []uint32{1020, 1021} {
		visible := tenant.visiblePoints(uid, s)
		if len(visible) != 1 || visible[0].MailboxIndex || strings.Join(visible[0].Parts, ",") != "home" {
			t.Fatal("settings leaked")
		}
	}
	s.MailboxRecovery = true
	if len(tenant.visiblePoints(1020, s)) != 2 || len(tenant.visiblePoints(1021, s)) != 1 || !job.Portable(s).MailboxRecovery {
		t.Fatal("incorrect grant")
	}
	tenant.repo.Directory = "/srv/reports"
	if tenant.mailboxAccess(0, s) || p.Scope.Valid(true) {
		t.Fatal("directory mailbox access")
	}
	if !committing((job.Job{Stage: "applyMailbox"})) {
		t.Fatal("unsafe cancellation")
	}
}

func TestMailboxScale(t *testing.T) {
	if os.Getenv("TEST_PERFORMANCE") != "1" {
		t.Skip("set TEST_PERFORMANCE=1")
	}
	r := ftpTestRepo(t)
	entries := make([]mail.MailboxSettings, mail.MaxMailboxCount)
	for i := range entries {
		entries[i].Address = fmt.Sprintf("box%05d@example.test", i)
		entries[i].Login = true
	}
	data, err := json.Marshal(mail.MailboxIndex{Version: 1, Account: r.Name, Repository: r.ID, Entries: entries})
	testkit.Must(t, err)
	start := time.Now()
	list, err := mail.DecodeMailboxes(r, data)
	testkit.Must(t, err)
	if len(list) != mail.MaxMailboxCount || len(data) > 4<<20 {
		t.Fatal("inventory limit")
	}
	t.Logf("decoded and checked %d mailbox settings (%d bytes) in %v", len(list), len(data), time.Since(start))
	live := mail.MailboxState{Domains: map[string]bool{"example.test": true}, Users: map[string]mail.MailboxLive{}, Maximum: mail.MaxMailboxQuota}
	id := system.Token()
	start = time.Now()
	page, total, err := mail.MailboxPage(list, "", 0)
	testkit.Must(t, err)
	if total != mail.MaxMailboxCount || len(page) != mail.MailboxPageSize {
		t.Fatal("incomplete page")
	}
	review := mail.MailboxReview{Total: total}
	for _, saved := range page {
		c := mail.CompareMailbox(r, live, 0, id, saved)
		mail.PlanRestrictions(r, &c, live, 0, id)
		if c.Revision != "" || c.Restrictions == nil || !c.Restrictions.After.Login || !system.Digest.MatchString(c.Restrictions.Revision) {
			t.Fatal("unsafe restriction review")
		}
		review.Accounts = append(review.Accounts, c)
	}
	output, err := json.Marshal(review)
	testkit.Must(t, err)
	if len(output) > 32<<10 || len(review.Accounts) != mail.MailboxPageSize {
		t.Fatal("unbounded review")
	}
	t.Logf("reviewed and encoded first %d of %d restricted mailboxes (%d bytes) in %v", len(page), len(list), len(output), time.Since(start))
}
