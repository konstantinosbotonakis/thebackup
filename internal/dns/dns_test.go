package dns

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

const zoneHeader = `$ORIGIN example.test.
$TTL 3600
@ IN SOA ns1.example.test. hostmaster.example.test. (
  2026122301 ; serial
  3600 900 86400 600 )
  IN NS ns1.example.test.
`

func TestDNSBackupParser(t *testing.T) {
	z, err := archivedZone("example.test", []byte(zoneHeader+`@ 0 IN MX 5 mx
www IN A 192.0.2.1
    IN A 192.0.2.2
alias IN CNAME www
mail IN AAAA 2001:db8:0::1
_service._tcp IN SRV 1 5 443 www
@ IN CAA 0 issue "ca.example; account=123"
key IN TXT ( "v=DKIM1; " "a\032b" "c\"d" )
*.cdn IN A 192.0.2.3
ptr IN PTR web
`))
	testkit.Must(t, err)
	if z.Serial != 2026122301 || len(z.Protected) != 1 || len(z.Records) != 10 {
		t.Fatal(z)
	}
	check := func(name, kind string, ttl uint32, values ...string) {
		t.Helper()
		if !slices.ContainsFunc(z.Records, func(r dnsRecord) bool {
			return r.Name == name+"example.test." && r.Kind == kind && r.TTL == ttl && slices.Equal(r.Data, values)
		}) {
			t.Errorf("%s %s %v missing: %+v", name, kind, values, z.Records)
		}
	}
	check("", "MX", 0, "5", "mx.example.test.")
	check("www.", "A", 3600, "192.0.2.2")
	check("alias.", "CNAME", 3600, "www.example.test.")
	check("mail.", "AAAA", 3600, "2001:db8::1")
	check("_service._tcp.", "SRV", 3600, "1", "5", "443", "www.example.test.")
	check("", "CAA", 3600, "0", "issue", "ca.example; account=123")
	check("key.", "TXT", 3600, "v=DKIM1; ", "a b", `c"d`)
	check("ptr.", "PTR", 3600, "web.example.test.")
}

func TestDNSRejectsAmbiguousZone(t *testing.T) {
	for _, bad := range []string{"$INCLUDE /nonexistent", "$GENERATE 1-3 host$ A 192.0.2.$", "sibling.test. A 192.0.2.4", "www A 192.0.2.999", "$ORIGIN other.test.\nwww A 192.0.2.1", zoneHeader} {
		if _, err := archivedZone("example.test", []byte(zoneHeader+bad+"\n")); !errors.Is(err, BadZone) {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, err := archivedZone("example.test", []byte("$TTL 10\nwww IN A 192.0.2.9\n")); err == nil {
		t.Fatal("accepted missing SOA")
	}
}

func zoneLine(line uint32, name, kind string, data ...string) dnsLine {
	ttl := uint32(3600)
	row := dnsLine{Type: "record", Owner: []byte(name), TTL: &ttl, Kind: kind, Index: &line}
	for _, v := range data {
		row.Data = append(row.Data, []byte(v))
	}
	return row
}
func soaLine() dnsLine {
	return zoneLine(0, "@", "SOA", "ns1", "hostmaster", "42", "3600", "900", "86400", "600")
}

func TestDNSReviewUsesCurrentLineNumbers(t *testing.T) {
	raw := []dnsLine{soaLine(), {Type: "comment"}, zoneLine(2, "@", "NS", "ns1"), zoneLine(7, "www", "A", "192.0.2.1"), zoneLine(8, "www", "A", "192.0.2.3"), zoneLine(9, "keep", "TXT", "stay"), zoneLine(11, "same.example.test.", "MX", "10", "mx")}
	b, err := json.Marshal(raw)
	testkit.Must(t, err)
	var parsed []dnsLine
	testkit.Must(t, json.Unmarshal(b, &parsed))
	live, err := currentZone("example.test", parsed)
	testkit.Must(t, err)
	backup, err := archivedZone("example.test", []byte(zoneHeader+"www A 192.0.2.4\nsame MX 10 mx\nmail TXT \"first\" \"second\"\n"))
	testkit.Must(t, err)
	review := CompareZones("example.test", live, backup)
	review.Revision = system.Token()
	if len(review.Changes) != 3 || review.Identical != 1 || review.Protected != 2 || review.Serial != 42 {
		t.Fatal(review)
	}
	selectRows := func(replace bool, ids ...int) ([]Change, error) {
		return review.Selected(&job.DNSSelection{Revision: review.Revision, Groups: ids}, replace)
	}
	for _, ids := range [][]int{nil, {-1}, {3}, {0, 0}} {
		if _, err = selectRows(true, ids...); err != refuse.Invalid {
			t.Fatal("invalid group selection", ids)
		}
	}
	if _, err = selectRows(false, 0); err != refuse.Denied {
		t.Fatal("unconfirmed deletion")
	}
	if _, err = selectRows(false, 2); err != refuse.Denied {
		t.Fatal("unconfirmed overwrite")
	}
	if _, err = review.Selected(&job.DNSSelection{Revision: system.Token(), Groups: []int{1}}, true); err != Changed {
		t.Fatal("stale comparison")
	}
	changes, err := selectRows(true, 2, 1)
	testkit.Must(t, err)
	req, want, err := ZoneUpdate(review.Zone, live, changes)
	testkit.Must(t, err)
	if req["serial"] != "42" || req["remove-0000"] != "8" || req["remove-0001"] != "7" || req["add-0000"] == "" || len(req) != 6 {
		t.Fatal(req)
	}
	if strings.Contains(req["add-0000"]+req["add-0001"], "line_index") {
		t.Fatal("sent stale line")
	}
	if !strings.Contains(req["add-0001"], `"data":["first","second"]`) {
		t.Fatal(req)
	}
	next := slices.Clone(raw[:3])
	next[0] = soaLine()
	next[0].Data[2] = []byte("43")
	next = append(next, raw[5], raw[6], zoneLine(60, "www", "A", "192.0.2.4"), zoneLine(61, "mail", "TXT", "first", "second"))
	got, err := currentZone("example.test", next)
	testkit.Must(t, err)
	if ZoneContent(got) != ZoneContent(want) || system.ReviewDigest(live) == system.ReviewDigest(got) {
		t.Fatal("incorrect expected zone")
	}
	got.Records[0].TTL++
	if ZoneContent(got) == ZoneContent(want) {
		t.Fatal("unselected change went unnoticed")
	}
}

func TestDNSMalformedUAPIAndAliasConflicts(t *testing.T) {
	for _, row := range []dnsLine{soaLine(), {Type: "record"}, zoneLine(0, "a", "A", "192.0.2.3"), zoneLine(1, "a.sibling.test.", "A", "192.0.2.3")} {
		if _, err := currentZone("example.test", []dnsLine{soaLine(), row}); err == nil {
			t.Errorf("accepted %+v", row)
		}
	}
	for _, row := range []dnsLine{zoneLine(2, "www", "MX", "999999", "mail"), zoneLine(3, "www", "TXT", string([]byte{255})), zoneLine(4, "www", "SRV", "12"), zoneLine(5, "www", "CNAME", "www"), zoneLine(6, "@", "CNAME", "www")} {
		if z, err := currentZone("example.test", []dnsLine{soaLine(), row}); err != nil || len(z.Records) != 0 || len(z.Unusual) != 1 || len(z.Protected) != 1 {
			t.Errorf("offered %+v", row)
		}
	}
	live, err := currentZone("example.test", []dnsLine{soaLine(), zoneLine(1, "www", "A", "192.0.2.2")})
	testkit.Must(t, err)
	archive, err := archivedZone("example.test", []byte(zoneHeader+"www IN CNAME other\n"))
	testkit.Must(t, err)
	changes := CompareZones("example.test", live, archive).Changes
	if _, _, err = ZoneUpdate("example.test", live, changes[1:]); err != Alias {
		t.Fatal("introduced conflicting alias")
	}
	_, _, err = ZoneUpdate("example.test", live, changes)
	testkit.Must(t, err)
}

// One unusual record must not take the rest of the zone away from the reader.
func TestDNSUnusualRecordsStayAside(t *testing.T) {
	parse := func(lines string) Zone {
		t.Helper()
		z, err := archivedZone("example.test", []byte(zoneHeader+lines+"\n"))
		testkit.Must(t, err)
		return z
	}
	for name, lines := range map[string]string{
		"different TTLs":       "x 5 A 192.0.2.1\nx 6 A 192.0.2.2",
		"tab in a text":        "x TXT \"a\tb\"",
		"mapped address":       "x AAAA ::ffff:192.0.2.1",
		"same record twice":    "x A 192.0.2.1\nX 60 A 192.0.2.1",
		"long text":            "x TXT \"" + strings.Repeat("k", 700) + "\"",
		"international name":   "xn--mxac A 192.0.2.1",
		"wildcard certificate": "*.x CAA 0 issuewild \";\"",
	} {
		z := parse("www A 192.0.2.9\n" + lines)
		if len(z.Unusual) != 0 || len(z.Records) < 2 || len(z.Protected) != 1 {
			t.Errorf("%s: %+v", name, z)
		}
	}
	if z := parse("x A 192.0.2.1\nX 60 A 192.0.2.1"); len(z.Records) != 1 {
		t.Error("the same record appears twice", z.Records)
	}
	if z := parse("x TXT \"" + strings.Repeat("k", 700) + "\""); len(z.Records[0].Data) != 3 || strings.Join(z.Records[0].Data, "") != strings.Repeat("k", 700) {
		t.Error("long text was cut", z.Records)
	}
	for _, line := range []string{"www IN CNAME www", "x TXT \"caf\\233\"", "a/b PTR web", "x CNAME foo\\.bar", "x MX 5 a/b", "@ CNAME other", "x TXT \"a\\010b\""} {
		z := parse("www A 192.0.2.9\n" + line)
		if len(z.Unusual) != 1 || len(z.Records) != 1 || len(z.Protected) != 2 {
			t.Errorf("%s: %+v", line, z)
		}
	}
	// A set stays complete. A readable value beside an unreadable one is not offered alone.
	live, err := currentZone("example.test", []dnsLine{soaLine(), zoneLine(1, "x", "TXT", "good"), zoneLine(2, "x", "TXT", "caf\xe9"), zoneLine(3, "a/b", "PTR", "web"), zoneLine(4, "www", "A", "192.0.2.1")})
	testkit.Must(t, err)
	if len(live.Records) != 1 || len(live.Unusual) != 2 || len(live.Protected) != 3 {
		t.Fatalf("%+v", live)
	}
	review := CompareZones("example.test", live, parse("www A 192.0.2.9\nx TXT \"other\"\ny TXT \"caf\\233\"\nz A 192.0.2.3"))
	if len(review.Changes) != 2 || review.Changes[0].Name != "www.example.test." || review.Changes[1].Name != "z.example.test." || review.Skipped != 2 {
		t.Fatalf("%+v", review)
	}
	_, want, err := ZoneUpdate("example.test", live, review.Changes)
	testkit.Must(t, err)
	if !slices.Equal(want.Protected, live.Protected) || !slices.Equal(want.Unusual, live.Unusual) {
		t.Fatal("an update would lose sight of the records it leaves alone")
	}
}

// The review and the check after the write must agree on the order of records
// that differ only in their TTL.
func TestDNSOrderIncludesTTL(t *testing.T) {
	one, two := zoneLine(1, "x", "A", "192.0.2.1"), zoneLine(2, "x", "A", "192.0.2.1")
	*two.TTL = 60
	a, err := currentZone("example.test", []dnsLine{soaLine(), one, two})
	testkit.Must(t, err)
	one.Index, two.Index = two.Index, one.Index
	b, err := currentZone("example.test", []dnsLine{soaLine(), two, one})
	testkit.Must(t, err)
	if ZoneContent(a) != ZoneContent(b) {
		t.Fatal("same zone, different content")
	}
}

// cPanel gives names as they stand in the file. Below another $ORIGIN a short
// name belongs elsewhere, and its line must never be mistaken for ours.
func TestDNSOtherOrigin(t *testing.T) {
	origin := func(to string) dnsLine { return dnsLine{Type: "control", Text: []byte("$ORIGIN " + to)} }
	www := zoneLine(4, "www", "A", "192.0.2.1")
	for _, to := range []string{"example.test.", "EXAMPLE.test. ; comment"} {
		if _, err := currentZone("example.test", []dnsLine{origin(to), soaLine(), www}); err != nil {
			t.Error(to, err)
		}
	}
	for _, to := range []string{"sub.example.test.", "sub", "."} {
		if _, err := currentZone("example.test", []dnsLine{soaLine(), origin(to), www}); err != BadZone {
			t.Error(to, "short name accepted")
		}
		z, err := currentZone("example.test", []dnsLine{soaLine(), origin(to), zoneLine(4, "www.example.test.", "A", "192.0.2.1"), origin("example.test."), zoneLine(6, "short", "A", "192.0.2.1")})
		if err != nil || len(z.Records) != 2 {
			t.Error(to, z, err)
		}
	}
}

func TestDNSAliasConflict(t *testing.T) {
	live, err := currentZone("example.test", []dnsLine{soaLine(), zoneLine(1, "www", "A", "192.0.2.2"), zoneLine(2, "old", "A", "192.0.2.2"), zoneLine(3, "old", "CNAME", "www")})
	testkit.Must(t, err)
	backup, err := archivedZone("example.test", []byte(zoneHeader+"www CNAME other\nnew A 192.0.2.5\nold CNAME www\n"))
	testkit.Must(t, err)
	changes := CompareZones("example.test", live, backup).Changes
	pick := func(kinds ...string) (out []Change) {
		for _, c := range changes {
			if slices.Contains(kinds, c.Name+" "+c.Kind) {
				out = append(out, c)
			}
		}
		if len(out) != len(kinds) {
			t.Fatal(changes)
		}
		return out
	}
	if _, _, err = ZoneUpdate("example.test", live, pick("www.example.test. CNAME")); err != Alias {
		t.Fatal(err)
	}
	// An older conflict elsewhere does not stop other names, and the backup can end it.
	for _, ok := range [][]string{{"www.example.test. A", "www.example.test. CNAME"}, {"new.example.test. A"}, {"old.example.test. A"}} {
		if _, _, err = ZoneUpdate("example.test", live, pick(ok...)); err != nil {
			t.Fatal(ok, err)
		}
	}
}

func TestZoneNeedsAnOwner(t *testing.T) {
	var nobody OwnedZone
	if _, err := nobody.Live(t.Context()); err != refuse.Denied {
		t.Fatal(err)
	}
	if _, err := nobody.Saved(t.Context(), storage.Repository{}, system.Token()); err != refuse.Denied {
		t.Fatal(err)
	}
	alice := OwnedZone{account.Account{Identity: account.Identity{Name: "alice", UID: 20}}, "example.test"}
	if _, err := alice.Saved(t.Context(), storage.Repository{Account: account.Account{Identity: account.Identity{Name: "bob", UID: 21}}}, system.Token()); err != refuse.Denied {
		t.Fatal("zone read from the backup of another account", err)
	}
}
