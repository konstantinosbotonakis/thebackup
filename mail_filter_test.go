package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMailFilterPolicy(t *testing.T) {
	for _, part := range []string{"directory", "home", "mailboxes", "settings", "forwarders", "mysql", "ftp"} {
		if (CaptureScope{Parts: []string{part}, ExcludeJunk: true}).valid(part == "directory") {
			t.Fatalf("filter accepted for %s", part)
		}
	}
	for _, part := range []string{"account", "mail"} {
		group := sampleGroup()
		group.Plan.Scope = CaptureScope{Parts: []string{part}, ExcludeJunk: true}
		groups, err := changeGroup(nil, group, false)
		must(t, err)
		plan := groups[0].Plan
		if !plan.Scope.ExcludeJunk || !strings.HasSuffix(plan.tag(), ":filtered") {
			t.Fatal("group dropped exclusions")
		}
		stored := portable(State{Plans: []BackupPlan{plan}})
		must(t, stored.validate(Account{}))
		restored := stored.resume(time.Now(), nil, token()).Plans[0]
		if !restored.Scope.ExcludeJunk || restored.group() != plan.group() {
			t.Fatal("vault changed selection")
		}
		var pt Point
		must(t, pt.readTags([]string{"account", plan.tag(), mailFilterTag}))
		if !pt.ExcludeJunk || !pt.Partial || pt.Account || !pt.supports("mail") {
			t.Fatal("filtered snapshot could be used for full recovery")
		}
		ordinary := plan
		ordinary.Scope.ExcludeJunk = false
		if plan.group() == ordinary.group() {
			t.Fatal("unfiltered history shares expiry group")
		}
		if part == "account" {
			if err := new(Point).readTags([]string{"account", ordinary.tag(), mailFilterTag}); err != invalid {
				t.Fatal("inconsistent tags accepted")
			}
		}
		if (Repository{}).storePlan(t.Context(), t.TempDir(), "account", plan) != invalid {
			t.Fatal("unfiltered input accepted")
		}
	}
}

func TestMailFolderRules(t *testing.T) {
	for _, name := range []string{"Draft", "DrAfTs", "junk", "JUNK/2026", "Trash/child/grandchild", "SPAM"} {
		if !junkFolder(name, "/") {
			t.Fatal(name)
		}
	}
	for _, name := range []string{"", "Trashcan", "spam.test", "Drafting", "Junkyard", "Archive/Spam", "Archive/Drafts"} {
		if junkFolder(name, "/") {
			t.Fatal(name)
		}
	}
	if persistentMailFlags("\\Recent $HasAttachment \\Seen custom \\Flagged") != "\\Flagged \\Seen custom" || persistentMailFlags("$HasNoAttachment \\Deleted \\Draft") != "\\Deleted \\Draft" {
		t.Fatal("persistent flags changed")
	}
	for _, tc := range []struct{ sep, source, kept string }{
		{".", "Trash\nSpam.child\nProjects.Drafts\nDraft\nSpamhaus\n", "Projects.Drafts\nSpamhaus\n"},
		{"/", "Trash/Sub\nOrders/Trash\nJUNK\nFinal", "Orders/Trash\nFinal"},
		{".", "V\t2\n\nTrash\ttoday\nDrafts\nJunkyard\nArchive\tTrash\n", "V\t2\n\nJunkyard\nArchive\tTrash\n"},
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "subscriptions")
		original := filepath.Join(dir, "before")
		must(t, os.WriteFile(original, []byte(tc.source), 0600))
		must(t, os.Link(original, path))
		must(t, filterSubscriptions(path, tc.sep))
		assertContent(t, path, tc.kept)
		assertContent(t, original, tc.source)
	}
}

func TestMailFilteringDetachedStage(t *testing.T) {
	r := ftpTestRepo(t)
	tmp := t.TempDir()
	dir := filepath.Join(tmp, "mail")
	for _, name := range []string{"cur", "new", ".Spam", ".Trash.child", ".Junkyard", ".Work.Trash", ".spam@shop.test", "dovecot.list.index.com"} {
		must(t, os.MkdirAll(filepath.Join(dir, name), 0700))
	}
	for _, name := range []string{"maildirsize", "dovecot.list.index.log", "dovecot.mailbox.log", "subscriptions"} {
		must(t, os.WriteFile(filepath.Join(dir, name), []byte("Trash\nWork\n"), 0600))
	}
	outside := filepath.Join(t.TempDir(), "kept")
	must(t, os.WriteFile(outside, []byte("private"), 0600))
	must(t, os.Symlink(outside, filepath.Join(dir, ".dRaFtS")))
	filter := func() error {
		entries, err := os.ReadDir(dir)
		must(t, err)
		return r.filterMailbox(t.Context(), tmp, dir, entries, false)
	}
	must(t, filter())
	assertContent(t, outside, "private")
	assertContent(t, filepath.Join(dir, "subscriptions"), "Work\n")
	for _, name := range []string{".Spam", ".Trash.child", ".dRaFtS", "maildirsize", "dovecot.list.index.log", "dovecot.mailbox.log"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatal(name)
		}
	}
	for _, name := range []string{"cur", "new", ".Junkyard", ".Work.Trash", ".spam@shop.test", "dovecot.list.index.com"} {
		if info, err := os.Lstat(filepath.Join(dir, name)); err != nil || !info.IsDir() {
			t.Fatal(name)
		}
	}
	if r.filterMail(t.Context(), tmp, dir) != denied {
		t.Fatal("outside capture workspace")
	}
	must(t, os.WriteFile(filepath.Join(dir, "subscriptions"), []byte("V\t3\n"), 0600))
	if filter() != invalid {
		t.Fatal("unknown subscription format")
	}
	unknown := t.TempDir()
	must(t, os.Mkdir(filepath.Join(unknown, "other-format"), 0700))
	entries, err := os.ReadDir(unknown)
	must(t, err)
	if err := r.filterMailbox(t.Context(), tmp, unknown, entries, false); err != invalid {
		t.Fatal("unrecognised mail store")
	}
	must(t, os.Mkdir(filepath.Join(dir, "storage"), 0700))
	if filter() != invalid {
		t.Fatal("incomplete mdbox")
	}
	must(t, os.Mkdir(filepath.Join(dir, "mailboxes"), 0700))
	if filter() != invalid {
		t.Fatal("mixed formats")
	}
}

func TestMdboxInputBoundary(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "data")
	must(t, os.WriteFile(outside, []byte("synthetic message"), 0600))
	for _, link := range []func(string, string) error{os.Link, os.Symlink} {
		file := filepath.Join(dir, "shared")
		must(t, link(outside, file))
		if _, err := checkMdbox(t.Context(), dir, uint32(os.Getuid()), uint32(os.Getuid())); !errors.Is(err, unsafeTarget) {
			t.Fatal("unsafe link")
		}
		must(t, os.Remove(file))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := checkMdbox(ctx, dir, uint32(os.Getuid()), uint32(os.Getuid())); !errors.Is(err, context.Canceled) {
		t.Fatal("cancel ignored")
	}
}
