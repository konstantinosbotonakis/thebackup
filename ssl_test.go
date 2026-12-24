package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func testSite() sslSite {
	return sslSite{Target: "shop.test", Names: []string{"shop.test", "www.shop.test"}, required: []string{"shop.test", "www.shop.test"}, owned: map[string]bool{"shop.test": true, "www.shop.test": true}}
}

func testPair(t *testing.T, now time.Time, names ...string) (*x509.Certificate, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(t, err)
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: names, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	must(t, err)
	leaf, err := x509.ParseCertificate(der)
	must(t, err)
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	must(t, err)
	return leaf, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw})
}

func TestSSLCandidates(t *testing.T) {
	now := time.Now()
	site := testSite()
	leaf, key := testPair(t, now, "shop.test", "www.shop.test")
	alternate, other := testPair(t, now, "shop.test")
	foreign, _ := testPair(t, now, "shop.test", "www.shop.test", "sibling.test")
	store := newSSLArchive()
	must(t, store.addPEM(sslPublicPEM([]*x509.Certificate{leaf, alternate, foreign})))
	must(t, store.addPEM(other))
	if _, reason := store.validate(leaf, site, now, true); !strings.Contains(reason, "private key") {
		t.Fatal("mismatched key accepted")
	}
	must(t, store.addPEM(key))
	for _, tc := range []struct {
		c      *x509.Certificate
		at     time.Time
		reason string
	}{
		{leaf, now, "not trusted"}, {leaf, now.Add(-2 * time.Hour), "Not valid yet"}, {leaf, now.Add(2 * time.Hour), "Expired"},
		{alternate, now, "coverage"}, {foreign, now, "outside"},
	} {
		if _, reason := store.validate(tc.c, site, tc.at, true); !strings.Contains(reason, tc.reason) {
			t.Fatalf("expected %q, got %q", tc.reason, reason)
		}
	}
	options, allowed := store.options(site, now)
	if len(options) != 2 || len(allowed) != 0 {
		t.Fatal("foreign or untrusted option allowed")
	}
	raw, err := json.Marshal(options)
	must(t, err)
	if bytes.Contains(raw, []byte("PRIVATE KEY")) || bytes.Contains(raw, []byte("sibling.test")) {
		t.Fatal("sensitive material in review")
	}
	saved := store.keys[sslID(leaf.RawSubjectPublicKeyInfo)]
	if len(saved) == 0 {
		t.Fatal("matching key not discovered")
	}
	store.clear()
	if !bytes.Equal(saved, make([]byte, len(saved))) {
		t.Fatal("retained key bytes")
	}
}

func TestSSLArchiveBoundaries(t *testing.T) {
	cert, key := testPair(t, time.Now(), "shop.test")
	raw := sslPublicPEM([]*x509.Certificate{cert})
	var buf bounded
	w := tar.NewWriter(&buf)
	for _, file := range []struct {
		name string
		kind byte
		data []byte
	}{
		{"apache_tls/shop.test/combined", tar.TypeReg, raw},
		{"apache_tls/shop.test/link", tar.TypeSymlink, nil},
		{"apache_tls/../outside", tar.TypeReg, key},
		{"sslkeys/site", tar.TypeReg, key},
		{"apache_tls2/shop.test", tar.TypeReg, key},
	} {
		h := &tar.Header{Name: file.name, Typeflag: file.kind, Size: int64(len(file.data))}
		if file.kind == tar.TypeSymlink {
			h.Linkname = "/etc/synthetic"
		}
		must(t, w.WriteHeader(h))
		_, err := w.Write(file.data)
		must(t, err)
	}
	must(t, w.Close())
	store := newSSLArchive()
	defer store.clear()
	backing := buf.Bytes()
	must(t, store.readDir("apache_tls", &buf))
	if len(store.leaves) != 1 || len(store.keys) != 0 || !bytes.Equal(backing, make([]byte, len(backing))) {
		t.Fatal("archive containment or cleanup failed")
	}
	store.blocks = 2048
	if store.addPEM(raw) != tooLarge {
		t.Fatal("unbounded certificate records")
	}
}

func TestSSLVirtualHostScope(t *testing.T) {
	yes, no := 1, 0
	rows := []webName{{"shop.test", "shop.test", &no}, {"www.shop.test", "shop.test", &no}, {"cpanel.shop.test", "shop.test", &yes}, {"sibling.test", "sibling.test", &no}}
	domains := map[string]bool{"shop.test": true}
	sites, err := groupSites(domains, rows)
	must(t, err)
	s := sites["shop.test"]
	if len(sites) != 1 || !slices.Equal(s.required, []string{"shop.test", "www.shop.test"}) || !s.owned["cpanel.shop.test"] {
		t.Fatal("proxy or alias used as website")
	}
	if !s.ownsNames(&x509.Certificate{DNSNames: []string{"shop.test", "*.shop.test"}}) || s.ownsNames(&x509.Certificate{DNSNames: []string{"shop.test", "*.test"}}) {
		t.Fatal("wildcard ownership mismatch")
	}
	if _, err = groupSites(domains, []webName{{"shop.test", "shop.test", nil}}); err == nil {
		t.Fatal("unknown proxy status")
	}
	domains["other.test"] = true
	if _, err = groupSites(domains, append(rows, webName{"shop.test", "other.test", &no})); err == nil {
		t.Fatal("ambiguous virtual host")
	}
	for _, ip := range []string{"", "localhost", "203.0.113.1", "0.0.0.0", "ff02::1", "::", "127.0.0.1:8080", "::1%lo"} {
		if _, err = localHTTPS(ip); err == nil {
			t.Fatal("allowed nonlocal or invalid endpoint", ip)
		}
	}
	if addr, err := localHTTPS("127.0.0.1"); err != nil || addr != "127.0.0.1:443" {
		t.Fatal(addr, err)
	}
}

func TestSSLAdmission(t *testing.T) {
	tenant, err := openTenant(Repository{Account: Account{Identity: Identity{UID: 20}}, Work: t.TempDir()})
	must(t, err)
	now := time.Now()
	point := Point{ID: token(), Partial: true, Parts: []string{"ssl"}}
	tenant.state.Points = []Point{point}
	if tenant.sslAccess(20, tenant.state) || len(tenant.visiblePoints(20, tenant.state)) > 0 {
		t.Fatal("enabled by default")
	}
	must(t, tenant.request(Request{Action: "policy", SSLRecovery: true}, 0, "Administrator", now))
	s := tenant.view()
	if !tenant.sslAccess(20, s) || tenant.sslAccess(21, s) || len(tenant.visiblePoints(20, s)) != 1 || len(tenant.visiblePoints(21, s)) != 0 {
		t.Fatal("reseller isolation")
	}
	p := portable(s)
	if !p.resume(now, nil, token()).SSLRecovery || p.validate(Account{Directory: "/srv/lab"}) == nil {
		t.Fatal("incorrect portable policy")
	}
	var q Request
	if readJSON(strings.NewReader("{\"Action\":\"restoreSSL\",\"SSL\":{\"Key\":\"unexpected\"}}"), &q) == nil {
		t.Fatal("client private key accepted")
	}
	j := Job{ID: token(), Action: "restoreSSL", State: "Completed", UID: 20, SSLUndoHash: token(), Finished: now}
	tenant.state.Jobs = []Job{j}
	must(t, os.WriteFile(filepath.Join(tenant.repo.Work, "sslundo-"+j.ID), []byte("{}"), 0600))
	_, err = tenant.sslUndo(tenant.state, j.ID, 20, now)
	must(t, err)
	if _, err = tenant.sslUndo(tenant.state, j.ID, 0, now); err == nil {
		t.Fatal("different actor allowed")
	}
	if _, err = tenant.sslUndo(tenant.state, j.ID, 20, now.Add(sslUndoLifetime)); err == nil {
		t.Fatal("expired undo allowed")
	}
	tenant.expire(now.Add(2 * sslUndoLifetime))
	if _, err = tenant.sslUndo(tenant.state, j.ID, 20, now); err == nil {
		t.Fatal("expired undo retained")
	}
	j.outcome(now, context.Canceled, sslUnverified)
	if j.State != "Partial" || !j.Unconfirmed {
		t.Fatal("unknown installation hidden")
	}
}

func TestSSLScopedCapture(t *testing.T) {
	root := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(root, "homedir", "ssl", "keys"), 0700))
	scope := CaptureScope{Parts: []string{"ssl"}}
	if slices.Contains(scope.pkgacctArgs("alice", root), "--skiphomedir") {
		t.Fatal("skipped home certificate store")
	}
	must(t, scope.stageSSL(root))
	sources, err := scope.sources(root)
	must(t, err)
	if !slices.Equal(sources, []string{"./ssl"}) {
		t.Fatal(sources)
	}
	if _, err = os.Stat(filepath.Join(root, "homedir", "ssl")); !os.IsNotExist(err) {
		t.Fatal("keys still in browsable path")
	}
	linked := t.TempDir()
	must(t, os.Symlink(root, filepath.Join(linked, "homedir")))
	if scope.stageSSL(linked) != denied {
		t.Fatal("followed home link")
	}
}
