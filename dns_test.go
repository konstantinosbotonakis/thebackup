package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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
	must(t, err)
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
		if _, err := archivedZone("example.test", []byte(zoneHeader+bad+"\n")); !errors.Is(err, badZone) {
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
	must(t, err)
	var parsed []dnsLine
	must(t, json.Unmarshal(b, &parsed))
	live, err := currentZone("example.test", parsed)
	must(t, err)
	backup, err := archivedZone("example.test", []byte(zoneHeader+"www A 192.0.2.4\nsame MX 10 mx\nmail TXT \"first\" \"second\"\n"))
	must(t, err)
	review := compareZones("example.test", live, backup)
	review.Revision = token()
	if len(review.Changes) != 3 || review.Identical != 1 || review.Protected != 2 || review.Serial != 42 {
		t.Fatal(review)
	}
	selectRows := func(replace bool, ids ...int) ([]dnsChange, error) {
		return review.selected(&dnsSelection{review.Revision, ids}, replace)
	}
	for _, ids := range [][]int{nil, {-1}, {3}, {0, 0}} {
		if _, err = selectRows(true, ids...); err != invalid {
			t.Fatal("invalid group selection", ids)
		}
	}
	if _, err = selectRows(false, 0); err != denied {
		t.Fatal("unconfirmed deletion")
	}
	if _, err = selectRows(false, 2); err != denied {
		t.Fatal("unconfirmed overwrite")
	}
	if _, err = review.selected(&dnsSelection{token(), []int{1}}, true); err != dnsChanged {
		t.Fatal("stale comparison")
	}
	changes, err := selectRows(true, 2, 1)
	must(t, err)
	req, want, err := zoneUpdate(review.Zone, live, changes)
	must(t, err)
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
	must(t, err)
	if zoneContent(got) != zoneContent(want) || reviewDigest(live) == reviewDigest(got) {
		t.Fatal("incorrect expected zone")
	}
	got.Records[0].TTL++
	if zoneContent(got) == zoneContent(want) {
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
	must(t, err)
	archive, err := archivedZone("example.test", []byte(zoneHeader+"www IN CNAME other\n"))
	must(t, err)
	changes := compareZones("example.test", live, archive).Changes
	if _, _, err = zoneUpdate("example.test", live, changes[1:]); err != badZone {
		t.Fatal("introduced conflicting alias")
	}
	_, _, err = zoneUpdate("example.test", live, changes)
	must(t, err)
}

func TestDNSRecoveryPolicyAndHistory(t *testing.T) {
	now := time.Now()
	id := token()
	tenant := &Tenant{repo: Repository{Account: Account{Identity: Identity{UID: 20}}, Work: t.TempDir()}, state: State{Points: []Point{{ID: token(), Partial: true, Parts: []string{"dns"}}}}}
	if tenant.dnsAccess(20, tenant.state) || len(tenant.visiblePoints(20, tenant.state)) != 0 {
		t.Fatal("access enabled initially")
	}
	tenant.state.DNSRecovery = true
	if len(tenant.visiblePoints(20, tenant.state)) != 1 || tenant.dnsAccess(21, tenant.state) {
		t.Fatal("reseller isolation")
	}
	p := portable(tenant.state)
	if !p.resume(now, nil, token()).DNSRecovery || p.validate(Account{Directory: "/srv/lab"}) == nil {
		t.Fatal("portable policy mismatch")
	}
	j := Job{ID: id, Action: "restoreDNS", UID: 20, State: "Completed", Finished: now}
	tenant.state.Jobs = []Job{j}
	must(t, os.WriteFile(filepath.Join(tenant.repo.Work, "dnsundo-"+id), []byte("{}"), 0600))
	if _, err := tenant.dnsUndo(tenant.state, id, 0, now); err == nil {
		t.Fatal("other actor accepted")
	}
	if _, err := tenant.dnsUndo(tenant.state, id, 20, now.Add(dnsUndoLifetime)); err == nil {
		t.Fatal("expired undo")
	}
	_, err := tenant.dnsUndo(tenant.state, id, 20, now)
	must(t, err)
	tenant.expire(now.Add(2 * dnsUndoLifetime))
	if _, err := tenant.dnsUndo(tenant.state, id, 20, now); err == nil {
		t.Fatal("stale undo material")
	}
	j.outcome(now, context.Canceled, dnsUnverified)
	if j.State != "Partial" || !j.Unconfirmed {
		t.Fatal("unknown write hidden")
	}
}

func TestDNSConcurrentPreview(t *testing.T) {
	tenant, err := openTenant(Repository{Work: t.TempDir()})
	must(t, err)
	if !tenant.beginRead(t.Context(), "zones") {
		t.Fatal("first read failed")
	}
	ready := make(chan bool, 1)
	go func() { ready <- tenant.beginRead(t.Context(), "dnsReview") }()
	until := time.Now().Add(time.Second)
	for !tenant.previewWaiting.Load() && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if !tenant.previewWaiting.Load() || tenant.beginRead(t.Context(), "zones") || tenant.beginRead(t.Context(), "restoreDNS") {
		t.Fatal("unbounded waiting")
	}
	<-tenant.browsing
	if !<-ready {
		t.Fatal("second preview should proceed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if tenant.beginRead(ctx, "dnsReview") || tenant.previewWaiting.Load() {
		t.Fatal("cancelled reader stayed in queue")
	}
	<-tenant.browsing
}
