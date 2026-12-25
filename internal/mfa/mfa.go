// Package mfa is the two-step verification.
package mfa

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
	"time"

	"thebackup/internal/refuse"
	"thebackup/internal/system"

	"github.com/pquerna/otp/hotp"
	"github.com/pquerna/otp/totp"
)

const File = "two-factor"
const factorKey = system.DataDir + "/authenticator.key"
const SetupLifetime = 10 * time.Minute
const ProofWindow = 5 * time.Minute
const MaxFactorAttempts = 5

var Invalid = refuse.New(http.StatusUnauthorized, "The verification code was not accepted. Use a new code or a recovery code.")
var Limited = refuse.New(http.StatusTooManyRequests, "Too many incorrect codes. Wait five minutes before trying again.")
var Stale = refuse.New(http.StatusConflict, "The setup or access settings changed. Refresh and start again.")
var factorUnavailable = refuse.New(http.StatusServiceUnavailable, "The authenticator is unavailable. Contact the server administrator.")
var SetupInvalid = refuse.New(http.StatusUnauthorized, "The setup code is invalid or expired. Request a new one from the administrator.")

type Binding struct {
	Subject, Device string
}

// Only the requirement and the opaque device references enter the vault.
// Each device is stored separately so a login never rewrites another
// user's state or the server configuration.
type Policy struct {
	Mode, Version string
	Minutes       int
	RequireCLI    bool
	Bindings      map[string]Binding
}

func DefaultFactorPolicy() Policy {
	return Policy{Mode: "off", Minutes: 15, RequireCLI: true, Bindings: map[string]Binding{}}
}
func (p Policy) valid() bool {
	if !system.Digest.MatchString(p.Version) || p.Mode != "off" && p.Mode != "optional" && p.Mode != "required" || p.Minutes < 5 || p.Minutes > 60 || p.Bindings == nil {
		return false
	}
	if _, ok := p.Bindings["root"]; !ok {
		return false
	}
	for name, b := range p.Bindings {
		if !system.Username.MatchString(name) || b.Subject != "" && !system.Digest.MatchString(b.Subject) || b.Device != "" && (!system.Digest.MatchString(b.Device) || b.Subject == "") {
			return false
		}
	}
	return true
}

func (p Policy) Restored() Policy {
	p.Version = system.Token()
	p.RequireCLI = true
	p.Bindings = maps.Clone(p.Bindings)
	for name := range p.Bindings {
		p.Bindings[name] = Binding{}
	}
	return p
}

func LoadFactors(dir string) (Policy, error) {
	path := filepath.Join(dir, File)
	if err := system.Private(path, false); errors.Is(err, os.ErrNotExist) {
		return DefaultFactorPolicy(), nil
	} else if err != nil {
		return Policy{}, factorUnavailable
	}
	f, err := os.Open(path)
	if err != nil {
		return Policy{}, factorUnavailable
	}
	defer f.Close()
	var p Policy
	if system.ReadJSON(f, &p) != nil || !p.valid() {
		return Policy{}, factorUnavailable
	}
	return p, nil
}
func SaveFactors(p Policy) error {
	if !p.valid() {
		return refuse.Invalid
	}
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	return system.WriteJSON(filepath.Join(system.ConfigDir, File), p)
}

type Record struct {
	Secret      string
	Codes       []string
	Last        uint64
	Failures    int
	LockedUntil time.Time
}

func NewFactor(name, host string) (string, []byte, error) {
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

func ProofHash(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}
func RandomProof() string {
	var buf [16]byte
	rand.Read(buf[:])
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf[:])
}
func NormalizeProof(s string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), "-", ""))
}
func (f *Record) NewCodes() []string {
	codes := make([]string, 8)
	f.Codes = make([]string, len(codes))
	for i := range codes {
		codes[i] = RandomProof()
		f.Codes[i] = ProofHash(codes[i])
	}
	return codes
}

// Locked limits guessing. A lock never lasts longer than the window, so a
// clock that was wrong when it started cannot shut somebody out for days.
func (f *Record) Locked(now time.Time) bool {
	return now.Before(f.LockedUntil) && !f.LockedUntil.After(now.Add(ProofWindow))
}

// Track the exact moving counter accepted by the authenticator. The
// previous and next intervals allow for small clock differences.
func (f *Record) Use(code string, now time.Time) bool {
	code = NormalizeProof(code)
	if len(code) == 6 {
		current := uint64(now.Unix() / 30)
		for _, step := range []uint64{current + 1, current, current - 1} {
			if step > f.Last && hotp.Validate(code, step, f.Secret) {
				f.Last = step
				return true
			}
		}
	} else if len(code) == 26 {
		hash := ProofHash(code)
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
			if err = system.CreateKey(factorKey); err != nil {
				// A full disk leaves an empty file, which would block every later try.
				os.Remove(factorKey)
				return nil, factorUnavailable
			}
		}
	}
	if system.Private(factorKey, false) != nil {
		return nil, factorUnavailable
	}
	raw, err := os.ReadFile(factorKey)
	defer clear(raw)
	if err != nil || !system.Digest.Match(bytes.TrimSpace(raw)) {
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
func (b Binding) Path() string { return filepath.Join(system.DataDir, "authenticator-"+b.Device) }

func (b Binding) Seal(record Record, create bool) error {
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
	if system.WriteJSON(b.Path(), encrypted) != nil {
		return factorUnavailable
	}
	return nil
}
func (b Binding) Open() (Record, error) {
	var empty Record
	if !system.Digest.MatchString(b.Device) || system.Private(b.Path(), false) != nil {
		return empty, factorUnavailable
	}
	box, err := factorCipher(false)
	if err != nil {
		return empty, err
	}
	f, err := os.Open(b.Path())
	if err != nil {
		return empty, factorUnavailable
	}
	defer f.Close()
	var encrypted []byte
	if system.ReadJSON(io.LimitReader(f, 8192), &encrypted) != nil {
		return empty, factorUnavailable
	}
	plain, err := box.Open(nil, nil, encrypted, []byte(b.Subject+b.Device))
	if err != nil {
		return empty, factorUnavailable
	}
	defer clear(plain)
	var record Record
	if system.ReadJSON(bytes.NewReader(plain), &record) != nil || len(record.Secret) != 32 || len(record.Codes) > 8 || record.Last == 0 || record.Failures < 0 || record.Failures >= MaxFactorAttempts {
		return empty, factorUnavailable
	}
	if !record.Locked(time.Now()) {
		record.LockedUntil = time.Time{}
	}
	return record, nil
}

type Session struct {
	ID                    string
	Name, Subject, Client string
	Issued, Expires       time.Time
	Done                  chan struct{}
}

func (l *Session) Live(now time.Time) bool {
	if l == nil || now.Before(l.Issued) || !now.Before(l.Expires) {
		return false
	}
	select {
	case <-l.Done:
		return false
	default:
		return true
	}
}

type ProtectedStream struct {
	Source io.Reader
	Lease  *Session
}

func (r ProtectedStream) Read(p []byte) (int, error) {
	if !r.Lease.Live(time.Now()) {
		return 0, refuse.Denied
	}
	return r.Source.Read(p)
}

type Setup struct {
	Subject, Client, TicketHash, Secret string
	Session                             *Session
	Expires                             time.Time
	Attempts                            int
}
type Invitation struct {
	Subject, CodeHash string
	Expires           time.Time
	Attempts          int
}

// These fields are stripped at the socket boundary before ordinary
// request handling, restore approvals, queue persistence or hook input.
type Input struct {
	Code, Ticket, Mode string
	Minutes            int
	RequireCLI         bool
}
type Target struct {
	Name, Approval    string
	Enrolled, Pending bool
}
type View struct {
	Actor, Mode                               string
	Admin, Enrolled, Required, Verified       bool
	Minutes                                   int
	RequireCLI                                bool
	Approval                                  string     `json:",omitempty"`
	Targets                                   []Target   `json:",omitempty"`
	SetupKey, QR, Ticket, Invitation, Session string     `json:",omitempty"`
	BackupCodes                               []string   `json:",omitempty"`
	Deadline, Expires                         *time.Time `json:",omitempty"`
	Challenge                                 bool       `json:"-"`
}
