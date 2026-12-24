package main

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"path"
	"slices"
	"strings"
	"time"
)

// Only public details are serializable. PEM data stays in the worker.
type sslCertificate struct {
	Fingerprint, Issuer string
	NotBefore, NotAfter time.Time
	Names               []string
}
type sslOption struct {
	sslCertificate
	Issue string
}
type sslMaterial struct {
	leaf  *x509.Certificate
	chain []*x509.Certificate
	key   []byte
}
type sslArchive struct {
	leaves  map[string]*x509.Certificate
	issuers *x509.CertPool
	keys    map[string][]byte
	blocks  int
}

func newSSLArchive() *sslArchive {
	return &sslArchive{leaves: make(map[string]*x509.Certificate), issuers: x509.NewCertPool(), keys: make(map[string][]byte)}
}

func sslID(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func sslDetails(c *x509.Certificate) sslCertificate {
	return sslCertificate{Fingerprint: sslID(c.Raw), Issuer: c.Issuer.CommonName, NotBefore: c.NotBefore, NotAfter: c.NotAfter, Names: normalized(c.DNSNames)}
}

func (s *sslArchive) clear() {
	for _, key := range s.keys {
		clear(key)
	}
	clear(s.keys)
}

func (s *sslArchive) addKey(block *pem.Block) {
	if len(block.Bytes) > 8192 || len(block.Headers) != 0 {
		return
	}
	var key any
	var err error
	switch block.Type {
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	case "EC PRIVATE KEY":
		key, err = x509.ParseECPrivateKey(block.Bytes)
	case "PRIVATE KEY":
		key, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	default:
		return
	}
	if err != nil {
		return
	}
	signer, ok := key.(crypto.Signer)
	if !ok {
		return
	}
	pub, err := x509.MarshalPKIXPublicKey(signer.Public())
	if err != nil {
		return
	}
	id := sslID(pub)
	if s.keys[id] == nil {
		s.keys[id] = pem.EncodeToMemory(block)
	}
}

func (s *sslArchive) addPEM(raw []byte) error {
	for len(raw) > 0 {
		block, rest := pem.Decode(raw)
		if block == nil {
			break
		}
		raw = rest
		s.blocks++
		if s.blocks > 2048 {
			clear(block.Bytes)
			return tooLarge
		}
		if block.Type != "CERTIFICATE" {
			s.addKey(block)
			clear(block.Bytes)
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			continue
		}
		if cert.IsCA {
			s.issuers.AddCert(cert)
		} else {
			s.leaves[sslID(cert.Raw)] = cert
		}
	}
	return nil
}

// restic dump returns a tar stream for a directory. Never extract paths or
// follow links. Only inspect bounded, regular PEM files inside that root.
func (s *sslArchive) readDir(root string, b *bounded) error {
	defer clear(b.Bytes())
	tr := tar.NewReader(b)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return invalid
		}
		if h.Typeflag != tar.TypeReg || h.Size == 0 || !validPath(h.Name) || path.Clean(h.Name) != h.Name || !strings.HasPrefix(h.Name, root+"/") {
			continue
		}
		if h.Size > 512<<10 {
			continue
		}
		raw, err := io.ReadAll(tr)
		if err != nil {
			clear(raw)
			return invalid
		}
		err = s.addPEM(raw)
		clear(raw)
		if err != nil {
			return err
		}
	}
}

func (r Repository) readSSL(ctx context.Context, id string, s *sslArchive) error {
	if !digest.MatchString(id) {
		return invalid
	}
	roots := []string{"apache_tls", "sslcerts", "sslkeys", "ssl", "homedir/ssl"}
	args := []string{"ls", "--json", id}
	for _, root := range roots {
		args = append(args, "/"+root)
	}
	var listing bounded
	if err := r.run(ctx, r.Work, &listing, args...); err != nil {
		return err
	}
	dirs := map[string]bool{}
	decoder := json.NewDecoder(&listing)
	for {
		var n Node
		if err := decoder.Decode(&n); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return invalid
		}
		if n.Type == "dir" {
			dirs[n.Path] = true
		}
	}
	for _, root := range roots {
		if !dirs["/"+root] {
			continue
		}
		var data bounded
		if err := r.run(ctx, r.Work, &data, "dump", id, "/"+root); err != nil {
			clear(data.Bytes())
			return err
		}
		if err := s.readDir(root, &data); err != nil {
			return err
		}
	}
	return nil
}

func sslPublicPEM(certs []*x509.Certificate) []byte {
	var b bytes.Buffer
	for _, c := range certs {
		pem.Encode(&b, &pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
	}
	return b.Bytes()
}

func sslCoverage(c *x509.Certificate, names []string) bool {
	for _, name := range names {
		if c.VerifyHostname(name) != nil {
			return false
		}
	}
	return true
}

func supportedSSLKey(pub any) bool {
	switch k := pub.(type) {
	case *rsa.PublicKey:
		return k.N.BitLen() >= 2048 && k.N.BitLen() <= 8192
	case *ecdsa.PublicKey:
		return k.Curve.Params().BitSize == 256 || k.Curve.Params().BitSize == 384
	}
	return false
}

// Only the operating system supplies trust anchors. Certificates saved
// alongside the leaf may serve as intermediates, never as new roots.
func (s *sslArchive) validate(c *x509.Certificate, site sslSite, now time.Time, requireKey bool) (sslMaterial, string) {
	m := sslMaterial{leaf: c, key: s.keys[sslID(c.RawSubjectPublicKeyInfo)]}
	switch {
	case now.Before(c.NotBefore):
		return m, "Not valid yet"
	case now.After(c.NotAfter):
		return m, "Expired"
	case !supportedSSLKey(c.PublicKey):
		return m, "Unsupported key"
	case !sslCoverage(c, site.required):
		return m, "Missing coverage for a current name"
	case !site.ownsNames(c):
		return m, "Includes names outside this account"
	case requireKey && len(m.key) == 0:
		return m, "Matching private key unavailable"
	}
	chains, err := c.Verify(x509.VerifyOptions{DNSName: site.Target, CurrentTime: now, Intermediates: s.issuers})
	if err != nil || len(chains) == 0 || len(chains[0]) < 2 {
		return m, "Chain not trusted by this server"
	}
	m.chain = chains[0][1 : len(chains[0])-1]
	return m, ""
}

func (s *sslArchive) options(site sslSite, now time.Time) ([]sslOption, map[string]sslMaterial) {
	var options []sslOption
	available := map[string]sslMaterial{}
	for id, c := range s.leaves {
		if c.VerifyHostname(site.Target) != nil || !site.ownsNames(c) {
			continue
		}
		material, issue := s.validate(c, site, now, true)
		if site.Current != nil && site.Current.Fingerprint == id {
			issue = "Already installed"
		}
		if issue == "" {
			available[id] = material
		}
		options = append(options, sslOption{sslDetails(c), issue})
	}
	slices.SortFunc(options, func(a, b sslOption) int {
		if a.Issue == "" && b.Issue != "" {
			return -1
		}
		if b.Issue == "" && a.Issue != "" {
			return 1
		}
		if n := b.NotAfter.Compare(a.NotAfter); n != 0 {
			return n
		}
		return cmp.Compare(a.Fingerprint, b.Fingerprint)
	})
	return options, available
}
