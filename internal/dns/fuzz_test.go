package dns

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"thebackup/internal/testkit"
)

// Whatever stands in a zone file, the same records in cPanel must count as
// identical, and what goes to cPanel must come back unchanged.
func FuzzArchivedZone(f *testing.F) {
	for _, s := range []string{
		"@ 0 IN MX 5 mx\nwww IN A 192.0.2.1\n    IN A 192.0.2.2",
		"key IN TXT ( \"v=DKIM1; \" \"a\\032b\" \"c\\\"d\" )\n@ CAA 128 issue \"ca.test; a=b\"",
		"x 5 A 192.0.2.1\nx 6 A 192.0.2.1\nm AAAA ::ffff:192.0.2.1",
		"_s._tcp SRV 0 0 0 .\n*.x CNAME .\nx DS 12345 13 2 49FD46E6C4B45C55D4AC",
		"$ORIGIN sub\nwww A 192.0.2.1\n$ORIGIN example.test.\nx TXT \"\" \"caf\\233\"",
		" AAAA\nx A \\# 0\nx CNAME\nx TXT \\# 0",
		"a/b PTR foo\\.bar\nx TYPE1 \\# 4 c0000201\nx TXT \"a\tb\"",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, records string) {
		saved, err := archivedZone("example.test", []byte(zoneHeader+records+"\n"))
		if err != nil {
			return
		}
		lines := []dnsLine{soaLine()}
		for i, r := range saved.Records {
			lines = append(lines, zoneLine(uint32(i+1), r.Name, r.Kind, r.Data...))
			*lines[i+1].TTL = r.TTL
		}
		live, err := currentZone("example.test", lines)
		testkit.Must(t, err)
		if len(live.Unusual) != 0 {
			t.Fatal("cannot read back", live.Unusual)
		}
		if review := CompareZones("example.test", live, saved); len(review.Changes) != 0 || review.Skipped != len(saved.Unusual) {
			t.Fatal("same zone, different content", review.Changes)
		}
		empty, err := currentZone("example.test", lines[:1])
		testkit.Must(t, err)
		changes := CompareZones("example.test", empty, saved).Changes
		params, want, err := ZoneUpdate("example.test", empty, changes)
		if err != nil {
			return
		}
		for name, text := range params {
			if !strings.HasPrefix(name, "add-") {
				continue
			}
			var r dnsRecord
			testkit.Must(t, json.Unmarshal([]byte(text), &r))
			if !slices.ContainsFunc(want.Records, func(w dnsRecord) bool { return w.key() == r.key() && w.TTL == r.TTL && slices.Equal(w.Data, r.Data) }) {
				t.Fatal("record changed on its way to cPanel", text)
			}
		}
	})
}

func FuzzCurrentZone(f *testing.F) {
	f.Add("www", "A", "192.0.2.1", "")
	f.Add("_sip._tcp.example.test.", "SRV", "1", "5")
	f.Add("@", "TXT", "caf\xe9", "\t")
	f.Add("a.sibling.test.", "CAA", "0", "issue")
	f.Fuzz(func(t *testing.T, name, kind, one, two string) {
		z, err := currentZone("example.test", []dnsLine{soaLine(), zoneLine(1, name, kind, one, two), zoneLine(2, name, kind, one), zoneLine(3, "keep", "A", "192.0.2.1")})
		if err != nil {
			return
		}
		if len(z.Records)+len(z.Protected) != 3 {
			t.Fatal("a record got lost", z)
		}
		for _, r := range z.Records {
			if !strings.HasSuffix("."+r.Name, ".example.test.") || r.Line == nil {
				t.Fatal("record outside the zone", r)
			}
		}
	})
}
