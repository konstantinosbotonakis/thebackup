package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/groups"
	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/plan"
	"thebackup/internal/recovery"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestMailFilterPolicy(t *testing.T) {
	for _, part := range []string{"directory", "home", "mailboxes", "settings", "forwarders", "mysql", "ftp"} {
		if (plan.CaptureScope{Parts: []string{part}, ExcludeJunk: true}).Valid(part == "directory") {
			t.Fatalf("filter accepted for %s", part)
		}
	}
	for _, part := range []string{"account", "mail"} {
		group := sampleGroup()
		group.Plan.Scope = plan.CaptureScope{Parts: []string{part}, ExcludeJunk: true}
		groups, err := groups.ChangeGroup(nil, group, false)
		testkit.Must(t, err)
		item := groups[0].Plan
		if !item.Scope.ExcludeJunk || !strings.HasSuffix(item.Tag(), ":filtered") {
			t.Fatal("group dropped exclusions")
		}
		stored := job.Portable(job.State{Plans: []plan.BackupPlan{item}})
		testkit.Must(t, stored.Validate(account.Account{}))
		restored := recovery.Resume(stored, time.Now(), nil, system.Token()).Plans[0]
		if !restored.Scope.ExcludeJunk || restored.Group() != item.Group() {
			t.Fatal("vault changed selection")
		}
		var pt storage.Point
		testkit.Must(t, pt.ReadTags([]string{"account", item.Tag(), storage.MailFilterTag}))
		if !pt.ExcludeJunk || !pt.Partial || pt.Account || !pt.Supports("mail") {
			t.Fatal("filtered snapshot could be used for full recovery")
		}
		ordinary := item
		ordinary.Scope.ExcludeJunk = false
		if item.Group() == ordinary.Group() {
			t.Fatal("unfiltered history shares expiry group")
		}
		if part == "account" {
			if err := new(storage.Point).ReadTags([]string{"account", ordinary.Tag(), storage.MailFilterTag}); err != refuse.Invalid {
				t.Fatal("inconsistent tags accepted")
			}
		}
		if (storage.Repository{}).StorePlan(t.Context(), t.TempDir(), "account", item) != refuse.Invalid {
			t.Fatal("unfiltered input accepted")
		}
	}
}

func TestMailFolderRules(t *testing.T) {
	for _, name := range []string{"Draft", "DrAfTs", "junk", "JUNK/2026", "Trash/child/grandchild", "SPAM"} {
		if !mail.JunkFolder(name, "/") {
			t.Fatal(name)
		}
	}
	for _, name := range []string{"", "Trashcan", "spam.test", "Drafting", "Junkyard", "Archive/Spam", "Archive/Drafts"} {
		if mail.JunkFolder(name, "/") {
			t.Fatal(name)
		}
	}
	if mail.PersistentMailFlags("\\Recent $HasAttachment \\Seen custom \\Flagged") != "\\Flagged \\Seen custom" || mail.PersistentMailFlags("$HasNoAttachment \\Deleted \\Draft") != "\\Deleted \\Draft" {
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
		testkit.Must(t, os.WriteFile(original, []byte(tc.source), 0600))
		testkit.Must(t, os.Link(original, path))
		testkit.Must(t, mail.FilterSubscriptions(path, tc.sep))
		assertContent(t, path, tc.kept)
		assertContent(t, original, tc.source)
	}
}

func TestMailFilteringDetachedStage(t *testing.T) {
	r := ftpTestRepo(t)
	tmp := t.TempDir()
	dir := filepath.Join(tmp, "mail")
	for _, name := range []string{"cur", "new", ".Spam", ".Trash.child", ".Junkyard", ".Work.Trash", ".spam@shop.test", "dovecot.list.index.com"} {
		testkit.Must(t, os.MkdirAll(filepath.Join(dir, name), 0700))
	}
	for _, name := range []string{"maildirsize", "dovecot.list.index.log", "dovecot.mailbox.log", "subscriptions"} {
		testkit.Must(t, os.WriteFile(filepath.Join(dir, name), []byte("Trash\nWork\n"), 0600))
	}
	outside := filepath.Join(t.TempDir(), "kept")
	testkit.Must(t, os.WriteFile(outside, []byte("private"), 0600))
	testkit.Must(t, os.Symlink(outside, filepath.Join(dir, ".dRaFtS")))
	filter := func() error {
		entries, err := os.ReadDir(dir)
		testkit.Must(t, err)
		return mail.FilterMailbox(t.Context(), r, tmp, dir, entries, false)
	}
	testkit.Must(t, filter())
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
	if mail.FilterMail(t.Context(), r, tmp, dir) != refuse.Denied {
		t.Fatal("outside capture workspace")
	}
	testkit.Must(t, os.WriteFile(filepath.Join(dir, "subscriptions"), []byte("V\t3\n"), 0600))
	if filter() != refuse.Invalid {
		t.Fatal("unknown subscription format")
	}
	unknown := t.TempDir()
	testkit.Must(t, os.Mkdir(filepath.Join(unknown, "other-format"), 0700))
	entries, err := os.ReadDir(unknown)
	testkit.Must(t, err)
	if err := mail.FilterMailbox(t.Context(), r, tmp, unknown, entries, false); err != refuse.Invalid {
		t.Fatal("unrecognised mail store")
	}
	testkit.Must(t, os.Mkdir(filepath.Join(dir, "storage"), 0700))
	if filter() != refuse.Invalid {
		t.Fatal("incomplete mdbox")
	}
	testkit.Must(t, os.Mkdir(filepath.Join(dir, "mailboxes"), 0700))
	if filter() != refuse.Invalid {
		t.Fatal("mixed formats")
	}
}
