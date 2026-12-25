package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pquerna/otp/hotp"
	"github.com/pquerna/otp/totp"
)

const factorFile = "two-factor"
const factorKey = dataDir + "/authenticator.key"
const setupLifetime = 10 * time.Minute
const proofWindow = 5 * time.Minute
const maxFactorAttempts = 5

var factorInvalid = refuse(http.StatusUnauthorized, "The verification code was not accepted. Use a new code or a recovery code.")
var factorLimited = refuse(http.StatusTooManyRequests, "Too many incorrect codes. Wait five minutes before trying again.")
var factorStale = refuse(http.StatusConflict, "The setup or access settings changed. Refresh and start again.")
var factorUnavailable = refuse(http.StatusServiceUnavailable, "The authenticator is unavailable. Contact the server administrator.")
var factorSetupInvalid = refuse(http.StatusUnauthorized, "The setup code is invalid or expired. Request a new one from the administrator.")

type factorBinding struct {
	Subject, Device string
}

// Only the requirement and the opaque device references enter the vault.
// Each device is stored separately so a login never rewrites another
// user's state or the server configuration.
type factorPolicy struct {
	Mode, Version string
	Minutes       int
	RequireCLI    bool
	Bindings      map[string]factorBinding
}

func defaultFactorPolicy() factorPolicy {
	return factorPolicy{Mode: "off", Minutes: 15, RequireCLI: true, Bindings: map[string]factorBinding{}}
}
func (p factorPolicy) valid() bool {
	if !digest.MatchString(p.Version) || p.Mode != "off" && p.Mode != "optional" && p.Mode != "required" || p.Minutes < 5 || p.Minutes > 60 || p.Bindings == nil {
		return false
	}
	if _, ok := p.Bindings["root"]; !ok {
		return false
	}
	for name, b := range p.Bindings {
		if !username.MatchString(name) || b.Subject != "" && !digest.MatchString(b.Subject) || b.Device != "" && (!digest.MatchString(b.Device) || b.Subject == "") {
			return false
		}
	}
	return true
}

func (p factorPolicy) restored() factorPolicy {
	p.Version = token()
	p.RequireCLI = true
	p.Bindings = maps.Clone(p.Bindings)
	for name := range p.Bindings {
		p.Bindings[name] = factorBinding{}
	}
	return p
}

func loadFactors(dir string) (factorPolicy, error) {
	path := filepath.Join(dir, factorFile)
	if err := private(path, false); errors.Is(err, os.ErrNotExist) {
		return defaultFactorPolicy(), nil
	} else if err != nil {
		return factorPolicy{}, factorUnavailable
	}
	f, err := os.Open(path)
	if err != nil {
		return factorPolicy{}, factorUnavailable
	}
	defer f.Close()
	var p factorPolicy
	if readJSON(f, &p) != nil || !p.valid() {
		return factorPolicy{}, factorUnavailable
	}
	return p, nil
}
func saveFactors(p factorPolicy) error {
	if !p.valid() {
		return invalid
	}
	lock, err := acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	return writeJSON(filepath.Join(configDir, factorFile), p)
}

type factorRecord struct {
	Secret      string
	Codes       []string
	Last        uint64
	Failures    int
	LockedUntil time.Time
}

func newFactor(name, host string) (string, []byte, error) {
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "TheBackup", AccountName: name + "@" + host, Period: 30, SecretSize: 20})
	if err != nil {
		return "", nil, factorUnavailable
	}
	image, err := key.Image(288, 288)
	if err != nil {
		return "", nil, factorUnavailable
	}
	var qr bytes.Buffer
	if png.Encode(&qr, image) != nil {
		return "", nil, factorUnavailable
	}
	return key.Secret(), qr.Bytes(), nil
}

func proofHash(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}
func randomProof() string {
	var buf [16]byte
	rand.Read(buf[:])
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf[:])
}
func normalizeProof(s string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), "-", ""))
}
func (f *factorRecord) newCodes() []string {
	codes := make([]string, 8)
	f.Codes = make([]string, len(codes))
	for i := range codes {
		codes[i] = randomProof()
		f.Codes[i] = proofHash(codes[i])
	}
	return codes
}

// Track the exact moving counter accepted by the authenticator. The
// previous and next intervals allow for small clock differences.
func (f *factorRecord) use(code string, now time.Time) bool {
	code = normalizeProof(code)
	if len(code) == 6 {
		current := uint64(now.Unix() / 30)
		for _, step := range []uint64{current + 1, current, current - 1} {
			if step > f.Last && hotp.Validate(code, step, f.Secret) {
				f.Last = step
				return true
			}
		}
	} else if len(code) == 26 {
		hash := proofHash(code)
		for i, expected := range f.Codes {
			if subtle.ConstantTimeCompare([]byte(hash), []byte(expected)) == 1 {
				f.Codes = slices.Delete(f.Codes, i, i+1)
				return true
			}
		}
	}
	return false
}

func factorCipher(create bool) (cipher.AEAD, error) {
	if create {
		if _, err := os.Lstat(factorKey); errors.Is(err, os.ErrNotExist) {
			if err = createKey(factorKey); err != nil {
				return nil, factorUnavailable
			}
		}
	}
	if private(factorKey, false) != nil {
		return nil, factorUnavailable
	}
	raw, err := os.ReadFile(factorKey)
	defer clear(raw)
	if err != nil || !digest.Match(bytes.TrimSpace(raw)) {
		return nil, factorUnavailable
	}
	var key [32]byte
	defer clear(key[:])
	if _, err = hex.Decode(key[:], bytes.TrimSpace(raw)); err != nil {
		return nil, factorUnavailable
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, factorUnavailable
	}
	return cipher.NewGCMWithRandomNonce(block)
}
func (b factorBinding) path() string { return filepath.Join(dataDir, "authenticator-"+b.Device) }

func (b factorBinding) write(record factorRecord, create bool) error {
	box, err := factorCipher(create)
	if err != nil {
		return err
	}
	plain, err := json.Marshal(record)
	if err != nil {
		return factorUnavailable
	}
	defer clear(plain)
	encrypted := box.Seal(nil, nil, plain, []byte(b.Subject+b.Device))
	if writeJSON(b.path(), encrypted) != nil {
		return factorUnavailable
	}
	return nil
}
func (b factorBinding) read() (factorRecord, error) {
	var empty factorRecord
	if !digest.MatchString(b.Device) || private(b.path(), false) != nil {
		return empty, factorUnavailable
	}
	box, err := factorCipher(false)
	if err != nil {
		return empty, err
	}
	f, err := os.Open(b.path())
	if err != nil {
		return empty, factorUnavailable
	}
	defer f.Close()
	var encrypted []byte
	if readJSON(io.LimitReader(f, 8192), &encrypted) != nil {
		return empty, factorUnavailable
	}
	plain, err := box.Open(nil, nil, encrypted, []byte(b.Subject+b.Device))
	if err != nil {
		return empty, factorUnavailable
	}
	defer clear(plain)
	var record factorRecord
	if readJSON(bytes.NewReader(plain), &record) != nil || len(record.Secret) != 32 || len(record.Codes) > 8 || record.Last == 0 || record.Failures < 0 || record.Failures >= maxFactorAttempts {
		return empty, factorUnavailable
	}
	return record, nil
}

type factorSession struct {
	id                    string
	name, subject, client string
	issued, expires       time.Time
	done                  chan struct{}
}

func (l *factorSession) live(now time.Time) bool {
	if l == nil || now.Before(l.issued) || !now.Before(l.expires) {
		return false
	}
	select {
	case <-l.done:
		return false
	default:
		return true
	}
}

type protectedStream struct {
	source io.Reader
	lease  *factorSession
}

func (r protectedStream) Read(p []byte) (int, error) {
	if !r.lease.live(time.Now()) {
		return 0, denied
	}
	return r.source.Read(p)
}

type factorSetup struct {
	subject, client, ticketHash, secret string
	session                             *factorSession
	expires                             time.Time
	attempts                            int
}
type factorInvitation struct {
	subject, codeHash string
	expires           time.Time
	attempts          int
}
type mfaStore struct {
	mu       sync.Mutex
	policy   factorPolicy
	sessions map[string]*factorSession
	pending  map[string]factorSetup
	invites  map[string]factorInvitation
}

func newMFAStore(p factorPolicy) *mfaStore {
	return &mfaStore{policy: p, sessions: make(map[string]*factorSession), pending: make(map[string]factorSetup), invites: make(map[string]factorInvitation)}
}

// The mutex covers code consumption and durable storage. Validate the
// caller's current identity and panel binding again on every request.
func (m *mfaStore) session(who Identity, client, key string, now time.Time) *factorSession {
	if !digest.MatchString(key) {
		return nil
	}
	l := m.sessions[proofHash(key)]
	if !l.live(now) || l.subject != reviewDigest(who) || l.client != client {
		return nil
	}
	return l
}
func (m *mfaStore) issueSession(who Identity, client string, now time.Time) (string, *factorSession) {
	count := 0
	var oldest string
	for id, l := range m.sessions {
		if !l.live(now) {
			m.close(id)
			continue
		}
		if l.name == who.Name {
			count++
			if oldest == "" || l.issued.Before(m.sessions[oldest].issued) {
				oldest = id
			}
		}
	}
	if count >= 8 {
		m.close(oldest)
	}
	key := token()
	l := &factorSession{name: who.Name, subject: reviewDigest(who), client: client, issued: now, expires: now.Add(time.Duration(m.policy.Minutes) * time.Minute), done: make(chan struct{})}
	l.id = proofHash(key)
	m.sessions[l.id] = l
	return key, l
}
func (m *mfaStore) end(lease *factorSession) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.close(lease.id)
}

func (m *mfaStore) close(hash string) {
	if l := m.sessions[hash]; l != nil {
		close(l.done)
		delete(m.sessions, hash)
	}
}
func (m *mfaStore) revoke(name string) {
	for hash, l := range m.sessions {
		if name == "" || l.name == name {
			m.close(hash)
		}
	}
	if name == "" {
		clear(m.pending)
		clear(m.invites)
	} else {
		delete(m.pending, name)
		delete(m.invites, name)
	}
}

// Remove expired tickets and unfinished setup keys even if the actor
// never returns to the panel.
func (m *mfaStore) expire(now time.Time) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, l := range m.sessions {
		if !now.Before(l.expires) {
			m.close(key)
		}
	}
	maps.DeleteFunc(m.pending, func(_ string, p factorSetup) bool {
		return !now.Before(p.expires) || p.session != nil && !p.session.live(now)
	})
	maps.DeleteFunc(m.invites, func(_ string, i factorInvitation) bool { return !now.Before(i.expires) })
}
