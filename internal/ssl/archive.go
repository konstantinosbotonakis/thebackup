package ssl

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

	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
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
type Material struct {
	Leaf  *x509.Certificate
	chain []*x509.Certificate
	key   []byte
}
type Archive struct {
	Leaves  map[string]*x509.Certificate
	issuers *x509.CertPool
	Keys    map[string][]byte
	seen    map[[32]byte]bool
}

// maxPEMBlocks limits the different certificates and keys of one review.
const maxPEMBlocks = 2048

func NewSSLArchive() *Archive {
	return &Archive{Leaves: make(map[string]*x509.Certificate), issuers: x509.NewCertPool(), Keys: make(map[string][]byte), seen: make(map[[32]byte]bool)}
}

func ID(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func sslDetails(c *x509.Certificate) sslCertificate {
	return sslCertificate{Fingerprint: ID(c.Raw), Issuer: c.Issuer.CommonName, NotBefore: c.NotBefore, NotAfter: c.NotAfter, Names: plan.Normalized(c.DNSNames)}
}

func (s *Archive) Clear() {
	for _, key := range s.Keys {
		clear(key)
	}
	clear(s.Keys)
}

func (s *Archive) addKey(block *pem.Block) {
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
	id := ID(pub)
	if s.Keys[id] == nil {
		s.Keys[id] = pem.EncodeToMemory(block)
	}
}

func (s *Archive) AddPEM(raw []byte) error {
	for len(raw) > 0 {
		block, rest := pem.Decode(raw)
		if block == nil {
			break
		}
		raw = rest
		if block.Type != "CERTIFICATE" && !strings.HasSuffix(block.Type, "PRIVATE KEY") {
			continue
		}
		// An account package holds the same certificate in several places.
		id := sha256.Sum256(block.Bytes)
		if s.seen[id] {
			clear(block.Bytes)
			continue
		}
		if len(s.seen) >= maxPEMBlocks {
			clear(block.Bytes)
			return refuse.TooLarge
		}
		s.seen[id] = true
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
			s.Leaves[ID(cert.Raw)] = cert
		}
	}
	return nil
}

// restic dump returns a tar stream for a directory. Never extract paths or
// follow links. Only inspect bounded, regular PEM files inside that root.
func (s *Archive) readDir(root string, b *system.Bounded) error {
	defer clear(b.Bytes())
	tr := tar.NewReader(b)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return refuse.Invalid
		}
		if h.Typeflag != tar.TypeReg || h.Size == 0 || !system.ValidPath(h.Name) || path.Clean(h.Name) != h.Name || !strings.HasPrefix(h.Name, root+"/") {
			continue
		}
		if h.Size > 512<<10 {
			continue
		}
		raw, err := io.ReadAll(tr)
		if err != nil {
			clear(raw)
			return refuse.Invalid
		}
		err = s.AddPEM(raw)
		clear(raw)
		if err != nil {
			return err
		}
	}
}

func ReadSSL(ctx context.Context, r storage.Repository, id string, s *Archive) error {
	if !system.Digest.MatchString(id) {
		return refuse.Invalid
	}
	roots := []string{"apache_tls", "sslcerts", "sslkeys", "ssl", "homedir/ssl"}
	args := []string{"ls", "--json", id}
	for _, root := range roots {
		args = append(args, "/"+root)
	}
	var listing system.Bounded
	if err := r.Run(ctx, r.Work, &listing, args...); err != nil {
		return err
	}
	dirs := map[string]bool{}
	decoder := json.NewDecoder(&listing)
	for {
		var n storage.Node
		if err := decoder.Decode(&n); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return refuse.Invalid
		}
		if n.Type == "dir" {
			dirs[n.Path] = true
		}
	}
	for _, root := range roots {
		if !dirs["/"+root] {
			continue
		}
		var data system.Bounded
		if err := r.Run(ctx, r.Work, &data, "dump", id, "/"+root); err != nil {
			clear(data.Bytes())
			return err
		}
		if err := s.readDir(root, &data); err != nil {
			return err
		}
	}
	return nil
}

func PublicPEM(certs []*x509.Certificate) []byte {
	var b bytes.Buffer
	for _, c := range certs {
		pem.Encode(&b, &pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
	}
	return b.Bytes()
}

func Coverage(c *x509.Certificate, names []string) bool {
	for _, name := range names {
		if c.VerifyHostname(name) != nil {
			return false
		}
	}
	return true
}

func SupportedSSLKey(pub any) bool {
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
func (s *Archive) Validate(c *x509.Certificate, site Site, now time.Time, requireKey bool) (Material, string) {
	m := Material{Leaf: c, key: s.Keys[ID(c.RawSubjectPublicKeyInfo)]}
	switch {
	case now.Before(c.NotBefore):
		return m, "Not valid yet"
	case now.After(c.NotAfter):
		return m, "Expired"
	case !SupportedSSLKey(c.PublicKey):
		return m, "Unsupported key"
	case !Coverage(c, site.Required):
		return m, "Missing coverage for a current name"
	case !site.OwnsNames(c):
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

// Options stops early when the time is over. The caller checks for that.
func (s *Archive) Options(ctx context.Context, site Site, now time.Time) ([]sslOption, map[string]Material) {
	var options []sslOption
	available := map[string]Material{}
	for id, c := range s.Leaves {
		if ctx.Err() != nil {
			break
		}
		if c.VerifyHostname(site.Target) != nil || !site.OwnsNames(c) {
			continue
		}
		material, issue := s.Validate(c, site, now, true)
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
