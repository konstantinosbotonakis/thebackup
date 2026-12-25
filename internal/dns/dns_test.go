package dns

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"thebackup/internal/job"
	"thebackup/internal/refuse"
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
	for _, bad := range []string{"$INCLUDE /nonexistent", "$GENERATE 1-3 host$ A 192.0.2.$", "sibling.test. A 192.0.2.4", "www IN CNAME www", "www A 192.0.2.1\nwww CNAME other", "x A 192.0.2.3\nx A 192.0.2.3", "x 5 A 192.0.2.1\nx 6 A 192.0.2.2", "@ CNAME other", "www A 192.0.2.999", "www TXT \"a\\010b\"", "$ORIGIN other.test.\nwww A 192.0.2.1", zoneHeader} {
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
	if req["serial"] != "42" || !slices.Equal(req["remove"].([]uint32), []uint32{8, 7}) || len(req["add"].([]string)) != 2 {
		t.Fatal(req)
	}
	for _, b := range req["add"].([]string) {
		if strings.Contains(b, "line_index") {
			t.Fatal("sent stale line")
		}
	}
	if !strings.Contains(req["add"].([]string)[1], `"data":["first","second"]`) {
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
	for _, row := range []dnsLine{soaLine(), {Type: "record"}, zoneLine(0, "a", "A", "192.0.2.3"), zoneLine(1, "a.sibling.test.", "A", "192.0.2.3"), zoneLine(2, "www", "MX", "999999", "mail"), zoneLine(3, "www", "TXT", string([]byte{255})), zoneLine(4, "www", "SRV", "12")} {
		if _, err := currentZone("example.test", []dnsLine{soaLine(), row}); err == nil {
			t.Errorf("accepted %+v", row)
		}
	}
	live, err := currentZone("example.test", []dnsLine{soaLine(), zoneLine(1, "www", "A", "192.0.2.2")})
	testkit.Must(t, err)
	archive, err := archivedZone("example.test", []byte(zoneHeader+"www IN CNAME other\n"))
	testkit.Must(t, err)
	changes := CompareZones("example.test", live, archive).Changes
	if _, _, err = ZoneUpdate("example.test", live, changes[1:]); err != BadZone {
		t.Fatal("introduced conflicting alias")
	}
	_, _, err = ZoneUpdate("example.test", live, changes)
	testkit.Must(t, err)
}
