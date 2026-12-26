package ssl

import (
	"archive/tar"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"thebackup/internal/refuse"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func testSite() Site {
	return Site{Target: "shop.test", Names: []string{"shop.test", "www.shop.test"}, Required: []string{"shop.test", "www.shop.test"}, owned: map[string]bool{"shop.test": true, "www.shop.test": true}}
}

func testPair(t testing.TB, now time.Time, names ...string) (*x509.Certificate, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	testkit.Must(t, err)
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: names, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	testkit.Must(t, err)
	leaf, err := x509.ParseCertificate(der)
	testkit.Must(t, err)
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	testkit.Must(t, err)
	return leaf, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw})
}

func TestSSLCandidates(t *testing.T) {
	now := time.Now()
	site := testSite()
	leaf, key := testPair(t, now, "shop.test", "www.shop.test")
	alternate, other := testPair(t, now, "shop.test")
	foreign, _ := testPair(t, now, "shop.test", "www.shop.test", "sibling.test")
	store := NewSSLArchive()
	testkit.Must(t, store.AddPEM(PublicPEM([]*x509.Certificate{leaf, alternate, foreign})))
	testkit.Must(t, store.AddPEM(other))
	if _, reason := store.Validate(leaf, site, now, true); !strings.Contains(reason, "private key") {
		t.Fatal("mismatched key accepted")
	}
	testkit.Must(t, store.AddPEM(key))
	for _, tc := range []struct {
		c      *x509.Certificate
		at     time.Time
		reason string
	}{
		{leaf, now, "not trusted"}, {leaf, now.Add(-2 * time.Hour), "Not valid yet"}, {leaf, now.Add(2 * time.Hour), "Expired"},
		{alternate, now, "coverage"}, {foreign, now, "outside"},
	} {
		if _, reason := store.Validate(tc.c, site, tc.at, true); !strings.Contains(reason, tc.reason) {
			t.Fatalf("expected %q, got %q", tc.reason, reason)
		}
	}
	options, allowed := store.Options(t.Context(), site, now)
	if len(options) != 2 || len(allowed) != 0 {
		t.Fatal("foreign or untrusted option allowed")
	}
	raw, err := json.Marshal(options)
	testkit.Must(t, err)
	if bytes.Contains(raw, []byte("PRIVATE KEY")) || bytes.Contains(raw, []byte("sibling.test")) {
		t.Fatal("sensitive material in review")
	}
	saved := store.Keys[ID(leaf.RawSubjectPublicKeyInfo)]
	if len(saved) == 0 {
		t.Fatal("matching key not discovered")
	}
	store.Clear()
	if !bytes.Equal(saved, make([]byte, len(saved))) {
		t.Fatal("retained key bytes")
	}
}

func TestSSLArchiveBoundaries(t *testing.T) {
	cert, key := testPair(t, time.Now(), "shop.test")
	raw := PublicPEM([]*x509.Certificate{cert})
	var buf system.Bounded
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
		testkit.Must(t, w.WriteHeader(h))
		_, err := w.Write(file.data)
		testkit.Must(t, err)
	}
	testkit.Must(t, w.Close())
	store := NewSSLArchive()
	defer store.Clear()
	backing := buf.Bytes()
	testkit.Must(t, store.readDir("apache_tls", &buf))
	if len(store.Leaves) != 1 || len(store.Keys) != 0 || !bytes.Equal(backing, make([]byte, len(backing))) {
		t.Fatal("archive containment or cleanup failed")
	}
	// The package holds each certificate up to four times. Copies do not count.
	for range 3 * maxPEMBlocks {
		testkit.Must(t, store.AddPEM(raw))
	}
	for i := len(store.seen); i < maxPEMBlocks; i++ {
		store.seen[[32]byte{byte(i), byte(i >> 8)}] = true
	}
	testkit.Must(t, store.AddPEM(raw))
	testkit.Must(t, store.AddPEM([]byte("-----BEGIN CERTIFICATE REQUEST-----\nAAAA\n-----END CERTIFICATE REQUEST-----\n")))
	if store.AddPEM(key) != refuse.TooLarge {
		t.Fatal("unbounded certificate records")
	}
}

// Websites with a homemade certificate are the ones that need the saved one.
func TestSSLSelfSignedCurrentCertificate(t *testing.T) {
	now := time.Now()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	testkit.Must(t, err)
	cert := &x509.Certificate{SerialNumber: big.NewInt(7), DNSNames: []string{"shop.test", "gone.test", "cpanel.shop.test"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	testkit.Must(t, err)
	own := installedSSL{Servername: "SHOP.test", IP: "127.0.0.1", FQDNs: []string{"shop.test", "www.shop.test"}, PEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))}
	other := installedSSL{Servername: "other.test", FQDNs: []string{"other.test"}, PEM: "unreadable"}
	own.FQDNs = append(own.FQDNs, "cpanel.shop.test")
	base := testSite()
	base.owned["cpanel.shop.test"] = true
	site, err := base.withInstalled([]installedSSL{other, own})
	testkit.Must(t, err)
	if site.Current == nil || site.Current.Fingerprint != ID(der) || !slices.Equal(site.Current.Names, []string{"cpanel.shop.test", "shop.test"}) || !slices.Equal(site.Required, []string{"shop.test", "www.shop.test"}) {
		t.Fatal(site.Current)
	}
	leaf, err := x509.ParseCertificate(der)
	testkit.Must(t, err)
	if site.CanReturnTo([]*x509.Certificate{leaf}) {
		t.Fatal("undo promised for a certificate that cannot be installed again")
	}
	regular, _ := testPair(t, now, "shop.test", "www.shop.test")
	if !site.CanReturnTo([]*x509.Certificate{regular}) {
		t.Fatal("undo missing")
	}
	for _, rows := range [][]installedSSL{{own, own}, {{Servername: "x.test", FQDNs: []string{"shop.test"}}}, {{Servername: "shop.test", PEM: "none"}}} {
		if _, err := testSite().withInstalled(rows); err != Unavailable {
			t.Fatal("contradicting configuration accepted")
		}
	}
}

// Nobody can use the service names of an expired certificate any more. They
// must not keep a valid one away that covers the website.
func TestSSLExpiredCurrentCertificate(t *testing.T) {
	now := time.Now()
	saved, savedKey := testPair(t, now, "shop.test", "www.shop.test")
	store := NewSSLArchive()
	testkit.Must(t, store.AddPEM(savedKey))
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	testkit.Must(t, err)
	names := []string{"shop.test", "www.shop.test", "cpanel.shop.test"}
	for _, tc := range []struct {
		left time.Duration
		want string
	}{{time.Hour, "Missing coverage for a current name"}, {-time.Hour, "Chain not trusted by this server"}} {
		cert := &x509.Certificate{SerialNumber: big.NewInt(8), DNSNames: names, NotBefore: now.Add(-48 * time.Hour), NotAfter: now.Add(tc.left)}
		der, err := x509.CreateCertificate(rand.Reader, cert, &x509.Certificate{Subject: pkix.Name{CommonName: "Lab"}}, &key.PublicKey, key)
		testkit.Must(t, err)
		base := testSite()
		base.owned["cpanel.shop.test"] = true
		site, err := base.withInstalled([]installedSSL{{Servername: "shop.test", FQDNs: names, PEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))}})
		testkit.Must(t, err)
		if _, issue := store.Validate(saved, site, now, true); issue != tc.want {
			t.Errorf("%s left: %s", tc.left, issue)
		}
	}
}

func TestSSLVirtualHostScope(t *testing.T) {
	yes, no := 1, 0
	rows := []webName{{"shop.test", "shop.test", &no}, {"www.shop.test", "shop.test", &no}, {"cpanel.shop.test", "shop.test", &yes}, {"sibling.test", "sibling.test", &no}}
	domains := map[string]bool{"shop.test": true}
	sites, err := groupSites(domains, rows)
	testkit.Must(t, err)
	s := sites["shop.test"]
	if len(sites) != 1 || !slices.Equal(s.Required, []string{"shop.test", "www.shop.test"}) || !s.owned["cpanel.shop.test"] {
		t.Fatal("proxy or alias used as website")
	}
	if !s.OwnsNames(&x509.Certificate{DNSNames: []string{"shop.test", "*.shop.test"}}) || s.OwnsNames(&x509.Certificate{DNSNames: []string{"shop.test", "*.test"}}) {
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
		if _, err = localHTTPS(ip, ""); err == nil {
			t.Fatal("allowed nonlocal or invalid endpoint", ip)
		}
	}
	const nat = "192.0.2.5 203.0.113.1\n127.0.0.1 203.0.113.1\nbroken\n203.0.113.9 203.0.113.2\n127.0.0.1 0.0.0.0\n"
	for _, ip := range []string{"127.0.0.1", "203.0.113.1", "::ffff:203.0.113.1"} {
		if addr, err := localHTTPS(ip, nat); err != nil || addr != "127.0.0.1:443" {
			t.Fatal(ip, addr, err)
		}
	}
	for _, ip := range []string{"203.0.113.2", "203.0.113.3", "0.0.0.0", "192.0.2.5"} {
		if addr, err := localHTTPS(ip, nat); err == nil {
			t.Fatal("not an address of this server", ip, addr)
		}
	}
}
