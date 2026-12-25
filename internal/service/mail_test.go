package service

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/files"
	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestMailJobsAndExpiry(t *testing.T) {
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "alice", UID: 1001}}, Work: t.TempDir()}
	tenant, err := openTenant(r)
	testkit.Must(t, err)
	now := time.Now()
	point, task := system.Token(), system.Token()
	const folder = "homedir/mail/example.test/shop"
	tenant.state = job.State{MailRecovery: true, Points: []storage.Point{{ID: point}}, Jobs: []job.Job{{ID: task, Action: "prepareMail", UID: 1001, Point: point, Path: folder, Finished: now, State: "Completed"}}}
	req := Request{Action: "restoreMail", ID: task, Target: "shop@example.test", Folder: "INBOX", Merge: true}
	if tenant.request(req, 0, "Administrator", now) != refuse.Denied {
		t.Fatal("different actor reused a preview")
	}
	if tenant.request(req, 1001, "Account", now.Add(job.Lifetime)) != refuse.Missing {
		t.Fatal("expired mail preview accepted")
	}
	req.Target = "another@example.test"
	if tenant.request(req, 1001, "Account", now) != refuse.Denied {
		t.Fatal("cross-mailbox merge allowed")
	}
	req.Merge = false
	req.Path = "homedir/mail/example.test/bob"
	testkit.Must(t, tenant.request(req, 1001, "Account", now))
	actual := tenant.view().Jobs[0]
	if actual.Path != folder || actual.Point != point || actual.Parent != task || actual.Target != req.Target {
		t.Fatal("preview not bound to selected mailbox")
	}
	if tenant.mailAccess(1002, tenant.view()) {
		t.Fatal("another user received access")
	}
	if tenant.allowsExport(0, tenant.view(), "previewFiles", folder) {
		t.Fatal("raw mailbox overwrite allowed")
	}
	for _, name := range []string{"mailplan-", "maildata-"} {
		testkit.Must(t, os.WriteFile(filepath.Join(r.Work, name+task), []byte("synthetic"), 0600))
	}
	tenant.expire(now.Add(2 * job.Lifetime))
	if _, err = os.Stat(filepath.Join(r.Work, "maildata-"+task)); err != nil {
		t.Fatal("queued restore lost its payload")
	}
	testkit.Must(t, tenant.request(Request{Action: "cancel", ID: actual.ID}, 1001, "Account", now))
	tenant.expire(now.Add(2 * job.Lifetime))
	for _, name := range []string{"mailplan-", "maildata-"} {
		if _, err = os.Stat(filepath.Join(r.Work, name+task)); !os.IsNotExist(err) {
			t.Fatal("expired mail data retained")
		}
	}
}

func TestHeaderPagingAndSelection(t *testing.T) {
	rows := make([]mail.DoveMessage, 0, 120)
	for i := 1; i <= 120; i++ {
		uid := fmt.Sprint(i)
		rows = append(rows, mail.DoveMessage{Mailbox: "Orders", UID: uid, GUID: "id" + uid, Size: "42", Subject: "Receipt " + uid, From: "shop@example.test"})
	}
	q := messageSearch{Folder: "Orders"}
	page := func(q messageSearch) mail.MessagePage {
		var p mail.MessagePage
		for _, row := range rows {
			testkit.Must(t, add(&p, row, q, "."))
		}
		return p
	}
	first := page(q)
	if len(first.Messages) != 50 || first.Messages[0].UID != 120 || first.Next != 71 {
		t.Fatalf("bad newest page")
	}
	q.Cursor = first.Next
	second := page(q)
	if len(second.Messages) != 50 || second.Messages[0].UID != 70 || second.Next != 21 {
		t.Fatal("overlap or gap")
	}
	q.Cursor = second.Next
	last := page(q)
	if len(last.Messages) != 20 || last.Next != 0 || last.Messages[19].UID != 1 {
		t.Fatal("bad last page")
	}
	q.Search = "receipt 19"
	match := page(q)
	if len(match.Messages) != 1 {
		t.Fatal("case insensitive subject search failed")
	}
	src := mail.Index{}
	for _, r := range rows {
		src.Messages = append(src.Messages, mail.Message{Folder: r.Mailbox, UID: r.UID, Key: r.Signature(r.Mailbox, ".")})
	}
	selected, err := src.SelectMessage(match.Messages[0].Key)
	testkit.Must(t, err)
	if selected.Count != 1 || selected.Messages[0].UID != "19" {
		t.Fatal("unexpected message selected")
	}
	if _, err = src.SelectMessage(system.Token()); !errors.Is(err, refuse.Missing) {
		t.Fatal("invented message key accepted")
	}
	if mail.CleanHeader("=?UTF-8?Q?test=20header?=\r\n\u202e") != "test header" {
		t.Fatal("MIME header display incorrect")
	}
}

func TestHomeRestoreExcludesMail(t *testing.T) {
	home := restoreHome(t)
	var data bytes.Buffer
	writer := tar.NewWriter(&data)
	for _, p := range []string{"homedir/etc/example.test/shadow", "homedir/mail/example.test/user/dovecot.index", "homedir/mail/example.test/user/cur/new", "homedir/mailbox.txt"} {
		testkit.Must(t, writer.WriteHeader(&tar.Header{Name: p, Typeflag: tar.TypeReg, Size: 3, Mode: 0644, ModTime: time.Now()}))
		_, err := writer.Write([]byte("abc"))
		testkit.Must(t, err)
	}
	testkit.Must(t, writer.Close())
	plan, err := files.PreviewFiles(home, bytes.NewReader(data.Bytes()), storage.Node{Type: "dir", Path: "/homedir"})
	testkit.Must(t, err)
	if len(plan.Items) != 2 || plan.Items[0].Action != "skip" || plan.Items[0].Path != "mail" || plan.Items[1].Action != "create" {
		t.Fatal("mail indexes should not be file restore targets")
	}
	testkit.Must(t, files.ApplyFiles(home, files.UndoPrefix+system.Token(), plan, bytes.NewReader(data.Bytes()), true, false))
	if _, err = os.Stat("mail"); !os.IsNotExist(err) {
		t.Fatal("raw mail files restored")
	}
	assertContent(t, "mailbox.txt", "abc")
	if strings.Contains(fmt.Sprint(plan.Items), "example.test") {
		t.Fatal("mail path in file preview")
	}
}

func TestHomeRestoreProtectsMailboxSettings(t *testing.T) {
	home := restoreHome(t)
	tenant := Tenant{}
	for _, name := range []string{"etc/example.test/passwd", "etc/example.test/shadow", "etc/example.test/quota", "etc/example.test/@pwcache/test", "etc/example.test/@pwcache", ".cpanel/email_accounts.json", ".cpanel/email_accounts_count"} {
		n := storage.Node{Path: "/homedir/" + name, Type: "file", Size: 3}
		plan, err := files.PreviewFiles(home, strings.NewReader("old"), n)
		testkit.Must(t, err)
		if len(plan.Items) != 1 || plan.Items[0].Action != "skip" {
			t.Errorf("mail configuration would change at %s", name)
		}
		if tenant.allowsExport(0, job.State{}, "previewFiles", "homedir/"+name) {
			t.Errorf("direct restore of %s allowed", name)
		}
		// A stale preview from an earlier build must not bypass the guard.
		old := files.Plan{Source: n, Items: []files.Change{{Action: "create", Path: name}}}
		folder := files.UndoPrefix + system.Token()
		if err := files.ApplyFiles(home, folder, old, strings.NewReader("old"), true, false); err != refuse.Invalid {
			t.Errorf("accepted old manifest for %s: %v", name, err)
		}
		if err := files.ApplyFiles(home, folder, old, nil, true, true); err != refuse.Invalid {
			t.Errorf("accepted old undo for %s: %v", name, err)
		}
	}
	for _, name := range []string{"etc/example.test/site.conf", "etc/quota.txt", "public_html/etc/example.test/shadow", "mailbox", "my.cpanel/email_accounts.json"} {
		if !tenant.allowsExport(0, job.State{}, "previewFiles", "homedir/"+name) {
			t.Fatal(name)
		}
	}
}
