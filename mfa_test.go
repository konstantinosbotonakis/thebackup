package main

import (
	"bytes"
	"errors"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
)

func TestFactorProof(t *testing.T) {
	now := time.Unix(1800000000, 0)
	setup, qr, err := newFactor("alice", "lab.example.test")
	must(t, err)
	image, err := png.Decode(bytes.NewReader(qr))
	must(t, err)
	if image.Bounds().Dx() < 240 || len(setup) != 32 {
		t.Fatal("unreadable authenticator setup")
	}
	f := factorRecord{Secret: setup}
	for _, shift := range []time.Duration{-30 * time.Second, 0, 30 * time.Second} {
		code, err := totp.GenerateCode(setup, now.Add(shift))
		must(t, err)
		if !f.use(code, now) || f.use(code, now) {
			t.Fatal("valid code or replay handling")
		}
	}
	future, err := totp.GenerateCode(setup, now.Add(90*time.Second))
	must(t, err)
	if f.use(future, now) || f.use("bad", now) {
		t.Fatal("invalid proof accepted")
	}
	codes := f.newCodes()
	if len(codes) != 8 || len(f.Codes) != len(codes) || strings.Contains(strings.Join(f.Codes, ","), codes[0]) {
		t.Fatal("recovery codes not protected")
	}
	if !f.use(codes[0], now) || f.use(codes[0], now) || len(f.Codes) != 7 {
		t.Fatal("recovery code reused")
	}
	f.newCodes()
	if f.use(codes[1], now) {
		t.Fatal("rotated recovery code reused")
	}
}

func TestFactorSessionScope(t *testing.T) {
	now := time.Now()
	m := newMFAStore(defaultFactorPolicy())
	actor := Identity{Name: "alice", UID: 1000, Created: "1"}
	token, lease := m.issueSession(actor, "panel", now)
	if m.session(actor, "panel", token, now) != lease || m.session(actor, "cli", token, now) != nil {
		t.Fatal("client binding")
	}
	other := actor
	other.Created = "2"
	if m.session(other, "panel", token, now) != nil {
		t.Fatal("reused UID")
	}
	if m.session(actor, "panel", token, lease.expires) != nil {
		t.Fatal("expired session")
	}
	token, lease = m.issueSession(actor, "panel", now)
	m.revoke(actor.Name)
	if m.session(actor, "panel", token, now) != nil || lease.live(now) {
		t.Fatal("revocation failed")
	}
	stream := protectedStream{source: strings.NewReader("private"), lease: lease}
	if n, err := stream.Read(make([]byte, 64)); n != 0 || !errors.Is(err, denied) {
		t.Fatal("revoked stream returned data")
	}
}

func TestFactorPolicyRestore(t *testing.T) {
	p := defaultFactorPolicy()
	p.Mode = "optional"
	p.Version = token()
	p.RequireCLI = false
	p.Bindings["alice"] = factorBinding{Subject: token(), Device: token()}
	p.Bindings["root"] = factorBinding{Subject: token(), Device: token()}
	if !p.valid() {
		t.Fatal("valid policy refused")
	}
	recovered := p.restored()
	if !recovered.valid() || recovered.Version == p.Version || !recovered.RequireCLI || len(recovered.Bindings) != 2 {
		t.Fatal("recovery weakened policy")
	}
	for _, binding := range recovered.Bindings {
		if binding.Device != "" || binding.Subject != "" {
			t.Fatal("replacement host inherited a device")
		}
	}
	if p.Bindings["root"].Device == "" {
		t.Fatal("mutated source policy")
	}
	for _, minutes := range []int{-1, 0, 4, 61} {
		bad := p
		bad.Minutes = minutes
		if bad.valid() {
			t.Fatal("unsafe duration")
		}
	}
	p.Mode = "unknown"
	if p.valid() {
		t.Fatal("invalid mode")
	}
}

func TestFactorSessionLimits(t *testing.T) {
	now := time.Now()
	m := newMFAStore(defaultFactorPolicy())
	who := Identity{Name: "root"}
	first, lease := m.issueSession(who, "panel", now)
	for i := 1; i <= 8; i++ {
		m.issueSession(who, "panel", now.Add(time.Duration(i)*time.Second))
	}
	if len(m.sessions) != 8 || lease.live(now) || m.session(who, "panel", first, now) != nil {
		t.Fatal("session bound not enforced")
	}
	key, last := m.issueSession(who, "cli", now.Add(10*time.Second))
	if m.session(who, "cli", key, now) != nil {
		t.Fatal("accepted future session after clock rollback")
	}
	m.revoke("")
	if last.live(now) || len(m.sessions) != 0 {
		t.Fatal("global sign-out failed")
	}
}

func TestFactorSetupExpiry(t *testing.T) {
	now := time.Now()
	m := newMFAStore(defaultFactorPolicy())
	who := Identity{Name: "alice", UID: 91, Created: "123"}
	code := randomProof()
	m.invites[who.Name] = factorInvitation{subject: reviewDigest(who), codeHash: proofHash(code), expires: now.Add(setupLifetime)}
	v := m.view(who, nil)
	if err := m.begin(who, "panel", v, factorInput{Code: code}, now.Add(setupLifetime)); err != factorSetupInvalid {
		t.Fatal("expired invitation")
	}
	m.invites[who.Name] = factorInvitation{subject: reviewDigest(who), codeHash: proofHash(code), expires: now.Add(setupLifetime)}
	must(t, m.begin(who, "panel", v, factorInput{Code: code}, now))
	if err := m.begin(who, "panel", v, factorInput{Code: code}, now); err != factorSetupInvalid {
		t.Fatal("replayed invitation")
	}
	if _, err := m.confirm(who, "panel", factorInput{Ticket: v.Ticket}, now.Add(setupLifetime)); err != factorStale {
		t.Fatal("expired setup")
	}
	m.expire(now.Add(setupLifetime))
	if len(m.pending) != 0 || len(m.invites) != 0 {
		t.Fatal("expired enrolment material retained")
	}
}
