package mail

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"thebackup/internal/refuse"
	"thebackup/internal/testkit"
)

func TestMailboxInventory(t *testing.T) {
	domains := map[string]bool{"example.test": true}
	row := mailboxRow{"team@example.test", "example.test", "team", "1048576", "234", "0", "0", "1", "1"}
	rows := []mailboxRow{{Email: "Main Account"}, row}
	users, err := parseMailboxes(rows, domains)
	testkit.Must(t, err)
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
		if _, err = parseMailboxes([]mailboxRow{bad}, domains); !errors.Is(err, MailboxUnavailable) {
			t.Fatal("accepted inconsistent inventory", bad)
		}
	}
	if _, err = parseMailboxes(append(rows, row), domains); err == nil {
		t.Fatal("duplicate account")
	}
	// An address that cPanel allows and we do not must not hide the others.
	for _, local := range []string{"_info", "o'neil", "a=b", "-x"} {
		other := row
		other.Email, other.User = local+"@example.test", local
		users, err = parseMailboxes([]mailboxRow{other, row}, domains)
		testkit.Must(t, err)
		if _, own := users[row.Email]; !own || (len(users) == 2) != (local == "_info") {
			t.Fatal(local, users)
		}
	}
	if _, err = parseMailboxes(nil, domains); err == nil {
		t.Fatal("absent list")
	}
}

func TestMailboxPage(t *testing.T) {
	entries := make([]MailboxSettings, 123)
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
		page, total, err := MailboxPage(entries, tc.q, tc.start)
		testkit.Must(t, err)
		if total != tc.total || len(page) != tc.size || len(page) > 0 && !strings.HasPrefix(page[0].Address, tc.first) {
			t.Fatal(tc, total, len(page))
		}
	}
	for _, cursor := range []uint32{23, 123, ^uint32(0)} {
		if _, _, err := MailboxPage(entries, "sales12", cursor); err != refuse.Invalid {
			t.Fatal("out of range", cursor)
		}
	}
}
