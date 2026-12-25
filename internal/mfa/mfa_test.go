package mfa

import (
	"bytes"
	"image/png"
	"strings"
	"testing"
	"time"

	"thebackup/internal/system"
	"thebackup/internal/testkit"

	"github.com/pquerna/otp/totp"
)

func TestFactorProof(t *testing.T) {
	now := time.Unix(1800000000, 0)
	setup, qr, err := NewFactor("alice", "lab.example.test")
	testkit.Must(t, err)
	image, err := png.Decode(bytes.NewReader(qr))
	testkit.Must(t, err)
	if image.Bounds().Dx() < 240 || len(setup) != 32 {
		t.Fatal("unreadable authenticator setup")
	}
	f := Record{Secret: setup}
	for _, shift := range []time.Duration{-30 * time.Second, 0, 30 * time.Second} {
		code, err := totp.GenerateCode(setup, now.Add(shift))
		testkit.Must(t, err)
		if !f.Use(code, now) || f.Use(code, now) {
			t.Fatal("valid code or replay handling")
		}
	}
	future, err := totp.GenerateCode(setup, now.Add(90*time.Second))
	testkit.Must(t, err)
	if f.Use(future, now) || f.Use("bad", now) {
		t.Fatal("invalid proof accepted")
	}
	codes := f.NewCodes()
	if len(codes) != 8 || len(f.Codes) != len(codes) || strings.Contains(strings.Join(f.Codes, ","), codes[0]) {
		t.Fatal("recovery codes not protected")
	}
	if !f.Use(codes[0], now) || f.Use(codes[0], now) || len(f.Codes) != 7 {
		t.Fatal("recovery code reused")
	}
	f.NewCodes()
	if f.Use(codes[1], now) {
		t.Fatal("rotated recovery code reused")
	}
}

func TestFactorPolicyRestore(t *testing.T) {
	p := DefaultFactorPolicy()
	p.Mode = "optional"
	p.Version = system.Token()
	p.RequireCLI = false
	p.Bindings["alice"] = Binding{Subject: system.Token(), Device: system.Token()}
	p.Bindings["root"] = Binding{Subject: system.Token(), Device: system.Token()}
	if !p.valid() {
		t.Fatal("valid policy refused")
	}
	recovered := p.Restored()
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

func TestLockAfterClockChange(t *testing.T) {
	now := time.Unix(1800000000, 0)
	for _, tc := range []struct {
		until time.Duration
		want  bool
	}{{ProofWindow, true}, {time.Second, true}, {0, false}, {-time.Second, false}, {ProofWindow + time.Second, false}, {72 * time.Hour, false}} {
		if got := (&Record{LockedUntil: now.Add(tc.until)}).Locked(now); got != tc.want {
			t.Errorf("%s: %v", tc.until, got)
		}
	}
}
