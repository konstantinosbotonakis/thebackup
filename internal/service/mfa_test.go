package service

import (
	"errors"
	"strings"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/mfa"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestFactorSessionScope(t *testing.T) {
	now := time.Now()
	m := newMFAStore(mfa.DefaultFactorPolicy())
	actor := account.Identity{Name: "alice", UID: 1000, Created: "1"}
	token, lease := m.issueSession(actor, "panel", now)
	if m.session(actor, "panel", token, now) != lease || m.session(actor, "cli", token, now) != nil {
		t.Fatal("client binding")
	}
	other := actor
	other.Created = "2"
	if m.session(other, "panel", token, now) != nil {
		t.Fatal("reused UID")
	}
	if m.session(actor, "panel", token, lease.Expires) != nil {
		t.Fatal("expired session")
	}
	token, lease = m.issueSession(actor, "panel", now)
	m.revoke(actor.Name)
	if m.session(actor, "panel", token, now) != nil || lease.Live(now) {
		t.Fatal("revocation failed")
	}
	stream := mfa.ProtectedStream{Source: strings.NewReader("private"), Lease: lease}
	if n, err := stream.Read(make([]byte, 64)); n != 0 || !errors.Is(err, refuse.Denied) {
		t.Fatal("revoked stream returned data")
	}
}

func TestFactorSessionLimits(t *testing.T) {
	now := time.Now()
	m := newMFAStore(mfa.DefaultFactorPolicy())
	who := account.Identity{Name: "root"}
	first, lease := m.issueSession(who, "panel", now)
	for i := 1; i <= 8; i++ {
		m.issueSession(who, "panel", now.Add(time.Duration(i)*time.Second))
	}
	if len(m.sessions) != 8 || lease.Live(now) || m.session(who, "panel", first, now) != nil {
		t.Fatal("session bound not enforced")
	}
	key, last := m.issueSession(who, "cli", now.Add(10*time.Second))
	if m.session(who, "cli", key, now) != nil {
		t.Fatal("accepted future session after clock rollback")
	}
	m.revoke("")
	if last.Live(now) || len(m.sessions) != 0 {
		t.Fatal("global sign-out failed")
	}
}

func TestFactorSetupExpiry(t *testing.T) {
	now := time.Now()
	m := newMFAStore(mfa.DefaultFactorPolicy())
	who := account.Identity{Name: "alice", UID: 91, Created: "123"}
	code := mfa.RandomProof()
	m.invites[who.Name] = mfa.Invitation{Subject: system.ReviewDigest(who), CodeHash: mfa.ProofHash(code), Expires: now.Add(mfa.SetupLifetime)}
	v := m.view(who, nil)
	if err := m.begin(who, "panel", v, mfa.Input{Code: code}, now.Add(mfa.SetupLifetime)); err != mfa.SetupInvalid {
		t.Fatal("expired invitation")
	}
	m.invites[who.Name] = mfa.Invitation{Subject: system.ReviewDigest(who), CodeHash: mfa.ProofHash(code), Expires: now.Add(mfa.SetupLifetime)}
	testkit.Must(t, m.begin(who, "panel", v, mfa.Input{Code: code}, now))
	if err := m.begin(who, "panel", v, mfa.Input{Code: code}, now); err != mfa.SetupInvalid {
		t.Fatal("replayed invitation")
	}
	if _, err := m.confirm(who, "panel", mfa.Input{Ticket: v.Ticket}, now.Add(mfa.SetupLifetime)); err != mfa.Stale {
		t.Fatal("expired setup")
	}
	m.expire(now.Add(mfa.SetupLifetime))
	if len(m.pending) != 0 || len(m.invites) != 0 {
		t.Fatal("expired enrolment material retained")
	}
}
