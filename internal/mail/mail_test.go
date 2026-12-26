package mail

import (
	"context"
	"encoding/json"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"thebackup/internal/testkit"
)

func TestMailBoundary(t *testing.T) {
	for _, s := range []string{"*@example.test", "t?st@example.test", "-A@example.test", "alice@../other", "a@b@domain.test", "demo\n@example.test", "demo@example..test", "demo@-example.test", "a/../../@example.test"} {
		if ValidMailbox(s) {
			t.Errorf("accepted %q", s)
		}
	}
	for _, s := range []string{"", "a\x00b", "a\nb", "\xff", strings.Repeat("a", 1025)} {
		if SafeFolder(s) {
			t.Errorf("allowed unsafe folder %q", s)
		}
	}
	// These are real folder names, but Dovecot would read them as an option,
	// a path or a pattern.
	id := strings.Repeat("0a", 16)
	for _, s := range []string{"..", "-u", "a/b/../inbox", "*", "INBOX.%", "inbox?", "Offers 50%", "a\\b"} {
		index := Index{byFolder: map[string]Folder{s: {Name: s, id: id}}}
		if !SafeFolder(s) || !slices.Equal(index.Only(s), []string{"mailbox-guid", id}) {
			t.Errorf("folder %q reaches Dovecot as a name", s)
		}
	}
	if !SafeFolder("Αρχεία/2026") || !slices.Equal(Index{}.Only("Αρχεία/2026"), []string{"mailbox", "Αρχεία/2026"}) || !ValidMailbox("support+returns@example.test") || !ValidMailbox("_info@example.test") {
		t.Fatal("valid selection denied")
	}
	for _, p := range []string{"homedir/mail/a/../x", "mail/example.test/user", "homedir/mail/example.test/user/cur", "homedir/mail/example.test/.bad"} {
		if Address(p) != "" {
			t.Errorf("allowed %q", p)
		}
	}
}

func TestMissingMailMultiplicity(t *testing.T) {
	key := DoveMessage{GUID: "m", Size: "5"}.Signature("INBOX", ".")
	src := Index{Messages: []Message{{"INBOX", "4", key}, {"INBOX", "5", key}}}
	dst := Index{signatures: map[[32]byte]int{key: 1}}
	remaining := missingMail(src, dst)
	if len(remaining["INBOX"]) != 1 || remaining["INBOX"][0] != "5" || dst.signatures[key] != 1 {
		t.Fatal("message multiplicity changed")
	}
}

func TestMailIndexFolders(t *testing.T) {
	read := func(only, rows string) (Index, error) {
		return readMailIndex(exec.CommandContext(context.Background(), "/bin/echo", rows), "", ".", only, true)
	}
	const rows = `[{"mailbox":"Offers 50%","mailbox-guid":"0123456789abcdef0123456789abcdef","uid":"1","guid":"a","size.virtual":"5"},
{"mailbox":"Offers 500","mailbox-guid":"0123456789abcdef0123456789abcdee","uid":"1","guid":"b","size.virtual":"7"}]`
	all, err := read("", rows)
	testkit.Must(t, err)
	if all.Count != 2 || len(all.folders()) != 2 {
		t.Fatal("one unusual folder name hides the mailbox", all)
	}
	one, err := read("Offers 50%", rows)
	testkit.Must(t, err)
	if one.Count != 1 || one.Messages[0].Folder != "Offers 50%" || one.Only("Offers 50%")[1] != "0123456789abcdef0123456789abcdef" {
		t.Fatal("wrong folder", one)
	}
	if _, err = read("", strings.Replace(rows, "0123456789abcdef0123456789abcdef", "ALL", 1)); err == nil {
		t.Fatal("folder number not checked")
	}
}

func TestReadableHeader(t *testing.T) {
	for _, tc := range [][3]string{
		{"Τιμολόγιο", "=?iso-8859-7?B?1Ons7+v84+nv?=", "Τιμολόγιο"},
		{"", "=?UTF-8?Q?a=20b?=", "a b"},
		{"a\n\tb\u202e", "", "a  b"},
		{"=?UTF-8?Q?kept?=", "x", "=?UTF-8?Q?kept?="},
	} {
		if got := ReadableHeader(tc[0], tc[1]); got != tc[2] {
			t.Errorf("%q: %q", tc, got)
		}
	}
}

func TestOtherFoldersStayPacked(t *testing.T) {
	entries := []string{"cur/1:2,S", "new", "dovecot-uidlist", ".Orders/cur/1", ".Orders.Paid/cur/1", ".&A5E-/cur/1", "storage/m.1", "mailboxes/INBOX/dbox-Mails/x"}
	for folder, want := range map[string]string{
		"":            "",
		"INBOX":       ".Orders/cur/1 .Orders.Paid/cur/1 .&A5E-/cur/1",
		"Orders":      "cur/1:2,S .Orders.Paid/cur/1 .&A5E-/cur/1",
		"Orders.Paid": "cur/1:2,S .Orders/cur/1 .&A5E-/cur/1",
		"Α":           "cur/1:2,S",
	} {
		var skipped []string
		for _, entry := range entries {
			if elsewhere(entry, folder) {
				skipped = append(skipped, entry)
			}
		}
		if got := strings.Join(skipped, " "); got != want {
			t.Errorf("%q skips %s", folder, got)
		}
	}
}

// These rows have the form of a real server: numbers as text, null for a
// mailbox that is new in the cache of cPanel, and fields that we do not use.
func TestRealMailboxRows(t *testing.T) {
	var pops []popRow
	testkit.Must(t, json.Unmarshal([]byte(`[{"email":"old@shop.test","login":"old@shop.test","suspended_incoming":0,"suspended_login":0},
{"email":"new@shop.test","login":"new@shop.test","suspended_incoming":0,"suspended_login":null},
{"email":"off@shop.test","suspended_login":1},{"email":"unknown@shop.test"},{"email":"bad@@shop.test","suspended_login":0}]`), &pops))
	if got := activeMailboxes(pops); !slices.Equal(got, []string{"new@shop.test", "old@shop.test"}) {
		t.Fatal(got)
	}
	var rows []mailboxRow
	testkit.Must(t, json.Unmarshal([]byte(`[{"_diskquota":"52428800","_diskused":"3036","diskquota":"50.00","diskusedpercent_float":0.0057,"domain":"shop.test","email":"info@shop.test","has_suspended":0,"hold_outgoing":0,"login":"info@shop.test","mtime":1798225616,"suspended_incoming":0,"suspended_login":0,"suspended_outgoing":0,"user":"info"}]`), &rows))
	boxes, err := parseMailboxes(rows, map[string]bool{"shop.test": true})
	testkit.Must(t, err)
	if box := boxes["info@shop.test"]; box.QuotaMB != 50 || box.Used != 3036 || box.restricted() {
		t.Fatal(box)
	}
}
