package mail

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"thebackup/internal/refuse"
	"thebackup/internal/testkit"
)

// A real server answers null for a mailbox that is new in its cache.
func TestSignInOfNewMailbox(t *testing.T) {
	domains := map[string]bool{"example.test": true}
	for value, want := range map[string]string{`"suspended_login":null,`: "false", `"suspended_login":0,`: "false", `"suspended_login":"1",`: "true", ``: "refused", `"suspended_login":"",`: "refused"} {
		var rows []mailboxRow
		testkit.Must(t, json.Unmarshal([]byte(`[{`+value+`"email":"new@example.test","domain":"example.test","user":"new","_diskquota":"78643200","_diskused":0,"suspended_incoming":0,"suspended_outgoing":0,"hold_outgoing":0}]`), &rows))
		got := "refused"
		if users, err := parseMailboxes(rows, domains); err == nil {
			got = strconv.FormatBool(users["new@example.test"].Login)
		}
		if got != want {
			t.Errorf("%q: suspended %s, want %s", value, got, want)
		}
	}
}

// A real server answers null or 0 for a mailbox without a limit, and says so
// in the display field. Without that word the limit is unknown.
func TestQuotaOfUnlimitedMailbox(t *testing.T) {
	domains := map[string]bool{"example.test": true}
	for value, want := range map[string]string{
		`"_diskquota":null,"diskquota":"unlimited",`:        "0",
		`"_diskquota":0,"diskquota":"unlimited",`:           "0",
		`"_diskquota":"1073741824","diskquota":"1024.00",`:  "1024",
		`"_diskquota":1073741824,"diskquota":1024,`:         "1024",
		`"_diskquota":null,"diskquota":"1024.00",`:          "refused",
		`"_diskquota":null,"diskquota":null,`:               "refused",
		`"_diskquota":null,`:                                "refused",
		`"_diskquota":"unlimited","diskquota":"unlimited",`: "refused",
	} {
		var rows []mailboxRow
		got := "refused"
		if json.Unmarshal([]byte(`[{`+value+`"email":"free@example.test","domain":"example.test","user":"free","_diskused":"81840","suspended_login":0,"suspended_incoming":0,"suspended_outgoing":0,"hold_outgoing":0}]`), &rows) == nil {
			if users, err := parseMailboxes(rows, domains); err == nil {
				got = strconv.FormatInt(users["free@example.test"].QuotaMB, 10)
			}
		}
		if got != want {
			t.Errorf("%q: limit %s, want %s", value, got, want)
		}
	}
}

func TestMailboxInventory(t *testing.T) {
	domains := map[string]bool{"example.test": true}
	row := mailboxRow{"team@example.test", "example.test", "team", "1048576", "1.00", "234", "0", "0", "1", "1"}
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
