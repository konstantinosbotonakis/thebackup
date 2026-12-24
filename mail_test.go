package main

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
)

func TestMailBoundary(t *testing.T) {
	for _, s := range []string{"*@example.test", "t?st@example.test", "-A@example.test", "alice@../other", "a@b@domain.test", "demo\n@example.test", "demo@example..test", "demo@-example.test", "a/../../@example.test"} {
		if validMailbox(s) {
			t.Errorf("accepted %q", s)
		}
	}
	for _, s := range []string{"", "..", "-u", "a\x00b", "a/b/../inbox", "*", "INBOX.%", "inbox?", "a\nb"} {
		if safeFolder(s) {
			t.Errorf("allowed unsafe folder %q", s)
		}
	}
	if !safeFolder("Αρχεία/2026") || !validMailbox("support+returns@example.test") {
		t.Fatal("valid selection denied")
	}
	for _, p := range []string{"homedir/mail/a/../x", "mail/example.test/user", "homedir/mail/example.test/user/cur", "homedir/mail/example.test/.bad"} {
		if mailAddress(p) != "" {
			t.Errorf("allowed %q", p)
		}
	}
}

func TestMailJobsAndExpiry(t *testing.T) {
	r := Repository{Account: Account{Identity: Identity{Name: "alice", UID: 1001}}, Work: t.TempDir()}
	tenant, err := openTenant(r)
	must(t, err)
	now := time.Now()
	point, job := token(), token()
	const folder = "homedir/mail/example.test/shop"
	tenant.state = State{MailRecovery: true, Points: []Point{{ID: point}}, Jobs: []Job{{ID: job, Action: "prepareMail", UID: 1001, Point: point, Path: folder, Finished: now, State: "Completed"}}}
	req := Request{Action: "restoreMail", ID: job, Target: "shop@example.test", Folder: "INBOX", Merge: true}
	if tenant.request(req, 0, "Administrator", now) != denied {
		t.Fatal("different actor reused a preview")
	}
	if tenant.request(req, 1001, "Account", now.Add(lifetime)) != missing {
		t.Fatal("expired mail preview accepted")
	}
	req.Target = "another@example.test"
	if tenant.request(req, 1001, "Account", now) != denied {
		t.Fatal("cross-mailbox merge allowed")
	}
	req.Merge = false
	req.Path = "homedir/mail/example.test/bob"
	must(t, tenant.request(req, 1001, "Account", now))
	actual := tenant.view().Jobs[0]
	if actual.Path != folder || actual.Point != point || actual.Parent != job || actual.Target != req.Target {
		t.Fatal("preview not bound to selected mailbox")
	}
	if tenant.mailAccess(1002, tenant.view()) {
		t.Fatal("another user received access")
	}
	if tenant.allowsExport(0, tenant.view(), "previewFiles", folder) {
		t.Fatal("raw mailbox overwrite allowed")
	}
	for _, name := range []string{"mailplan-", "maildata-"} {
		must(t, os.WriteFile(filepath.Join(r.Work, name+job), []byte("synthetic"), 0600))
	}
	tenant.expire(now.Add(2 * lifetime))
	if _, err = os.Stat(filepath.Join(r.Work, "maildata-"+job)); err != nil {
		t.Fatal("queued restore lost its payload")
	}
	must(t, tenant.request(Request{Action: "cancel", ID: actual.ID}, 1001, "Account", now))
	tenant.expire(now.Add(2 * lifetime))
	for _, name := range []string{"mailplan-", "maildata-"} {
		if _, err = os.Stat(filepath.Join(r.Work, name+job)); !os.IsNotExist(err) {
			t.Fatal("expired mail data retained")
		}
	}
}

func TestHeaderPagingAndSelection(t *testing.T) {
	rows := make([]doveMessage, 0, 120)
	for i := 1; i <= 120; i++ {
		uid := fmt.Sprint(i)
		rows = append(rows, doveMessage{Mailbox: "Orders", UID: uid, GUID: "id" + uid, Size: "42", Subject: "Receipt " + uid, From: "shop@example.test"})
	}
	q := Request{Folder: "Orders"}
	page := func(q Request) messagePage {
		var p messagePage
		for _, row := range rows {
			must(t, p.add(row, q, "."))
		}
		return p
	}
	first := page(q)
	if len(first.Messages) != 50 || first.Messages[0].uid != 120 || first.Next != 71 {
		t.Fatalf("bad newest page")
	}
	q.Cursor = first.Next
	second := page(q)
	if len(second.Messages) != 50 || second.Messages[0].uid != 70 || second.Next != 21 {
		t.Fatal("overlap or gap")
	}
	q.Cursor = second.Next
	last := page(q)
	if len(last.Messages) != 20 || last.Next != 0 || last.Messages[19].uid != 1 {
		t.Fatal("bad last page")
	}
	q.Search = "receipt 19"
	match := page(q)
	if len(match.Messages) != 1 {
		t.Fatal("case insensitive subject search failed")
	}
	src := mailIndex{}
	for _, r := range rows {
		src.messages = append(src.messages, mailMessage{r.Mailbox, r.UID, r.signature(r.Mailbox, ".")})
	}
	selected, err := src.selectMessage(match.Messages[0].Key)
	must(t, err)
	if selected.count != 1 || selected.messages[0].uid != "19" {
		t.Fatal("unexpected message selected")
	}
	if _, err = src.selectMessage(token()); !errors.Is(err, missing) {
		t.Fatal("invented message key accepted")
	}
	if cleanHeader("=?UTF-8?Q?test=20header?=\r\n\u202e") != "test header" {
		t.Fatal("MIME header display incorrect")
	}
}

func TestMissingMailMultiplicity(t *testing.T) {
	key := doveMessage{GUID: "m", Size: "5"}.signature("INBOX", ".")
	src := mailIndex{messages: []mailMessage{{"INBOX", "4", key}, {"INBOX", "5", key}}}
	dst := mailIndex{signatures: map[[32]byte]int{key: 1}}
	remaining := missingMail(src, dst)
	if len(remaining["INBOX"]) != 1 || remaining["INBOX"][0] != "5" || dst.signatures[key] != 1 {
		t.Fatal("message multiplicity changed")
	}
}

func TestHomeRestoreExcludesMail(t *testing.T) {
	home := restoreHome(t)
	var data bytes.Buffer
	writer := tar.NewWriter(&data)
	for _, p := range []string{"homedir/etc/example.test/shadow", "homedir/mail/example.test/user/dovecot.index", "homedir/mail/example.test/user/cur/new", "homedir/mailbox.txt"} {
		must(t, writer.WriteHeader(&tar.Header{Name: p, Typeflag: tar.TypeReg, Size: 3, Mode: 0644, ModTime: time.Now()}))
		_, err := writer.Write([]byte("abc"))
		must(t, err)
	}
	must(t, writer.Close())
	plan, err := previewFiles(home, bytes.NewReader(data.Bytes()), Node{Type: "dir", Path: "/homedir"})
	must(t, err)
	if len(plan.Items) != 2 || plan.Items[0].Action != "skip" || plan.Items[0].Path != "mail" || plan.Items[1].Action != "create" {
		t.Fatal("mail indexes should not be file restore targets")
	}
	must(t, applyFiles(home, undoPrefix+token(), plan, bytes.NewReader(data.Bytes()), true, false))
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
		n := Node{Path: "/homedir/" + name, Type: "file", Size: 3}
		plan, err := previewFiles(home, strings.NewReader("old"), n)
		must(t, err)
		if len(plan.Items) != 1 || plan.Items[0].Action != "skip" {
			t.Errorf("mail configuration would change at %s", name)
		}
		if tenant.allowsExport(0, State{}, "previewFiles", "homedir/"+name) {
			t.Errorf("direct restore of %s allowed", name)
		}
		// A stale preview from an earlier build must not bypass the guard.
		old := filePlan{Source: n, Items: []fileChange{{Action: "create", Path: name}}}
		folder := undoPrefix + token()
		if err := applyFiles(home, folder, old, strings.NewReader("old"), true, false); err != invalid {
			t.Errorf("accepted old manifest for %s: %v", name, err)
		}
		if err := applyFiles(home, folder, old, nil, true, true); err != invalid {
			t.Errorf("accepted old undo for %s: %v", name, err)
		}
	}
	for _, name := range []string{"etc/example.test/site.conf", "etc/quota.txt", "public_html/etc/example.test/shadow", "mailbox", "my.cpanel/email_accounts.json"} {
		if !tenant.allowsExport(0, State{}, "previewFiles", "homedir/"+name) {
			t.Fatal(name)
		}
	}
}
