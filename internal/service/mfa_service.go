package service

import (
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"maps"
	"net/http"
	"os"
	"slices"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/mfa"
	"thebackup/internal/refuse"
	"thebackup/internal/system"

	"go.laravel.com/web"
)

func (m *mfaStore) view(who account.Identity, l *mfa.Session) *mfa.View {
	b, linked := m.policy.Bindings[who.Name]
	root := who.UID == 0
	enrolled := b.Device != "" && b.Subject == system.ReviewDigest(who)
	v := &mfa.View{Actor: who.Name, Mode: m.policy.Mode, Admin: root, Enrolled: enrolled, Required: root || linked || m.policy.Mode == "required", Verified: l != nil, Minutes: m.policy.Minutes, RequireCLI: m.policy.RequireCLI}
	if l != nil {
		v.Expires = &l.Expires
	}
	if root {
		v.Approval = m.policy.Version
	}
	return v
}

func (m *mfaStore) commit(p mfa.Policy, name string) error {
	p.Version = system.Token()
	if err := mfa.SaveFactors(p); err != nil {
		return err
	}
	old := m.policy.Bindings[name]
	m.policy = p
	m.revoke(name)
	if old.Device != "" && p.Bindings[name].Device != old.Device {
		// An old encrypted file is unreachable after its registry entry changes.
		_ = os.Remove(old.Path())
	}
	return nil
}
func (m *mfaStore) bind(name string, b mfa.Binding, remove bool) error {
	p := m.policy
	p.Bindings = maps.Clone(p.Bindings)
	if remove {
		delete(p.Bindings, name)
	} else {
		p.Bindings[name] = b
	}
	if name == "root" && p.Mode == "off" && !remove {
		p.Mode = "optional"
		p.RequireCLI = true
	}
	return m.commit(p, name)
}

// Only a root shell with the daemon stopped can recover a lost
// administrator factor. This never grants a customer an exemption.
func ResetRootFactor() error {
	lock, err := system.Acquire("serve.lock")
	if err != nil {
		return errors.New("stop TheBackup before resetting administrator authentication")
	}
	defer lock.Close()
	p, err := mfa.LoadFactors(system.ConfigDir)
	if err != nil {
		return err
	}
	if p.Version == "" {
		return refuse.Missing
	}
	p.RequireCLI = true
	m := newMFAStore(p)
	return m.bind("root", mfa.Binding{}, false)
}

func (m *mfaStore) verify(who account.Identity, code string, now time.Time) error {
	b := m.policy.Bindings[who.Name]
	if b.Subject != system.ReviewDigest(who) || b.Device == "" {
		return refuse.Denied
	}
	record, err := b.Open()
	if err != nil {
		return err
	}
	if now.Before(record.LockedUntil) {
		return mfa.Limited
	}
	record.LockedUntil = time.Time{}
	var failure error
	if record.Use(code, now) {
		record.Failures = 0
	} else {
		record.Failures++
		failure = mfa.Invalid
		if record.Failures >= mfa.MaxFactorAttempts {
			record.Failures = 0
			record.LockedUntil = now.Add(mfa.ProofWindow)
			failure = mfa.Limited
		}
	}
	// The code must be consumed durably before any session can be issued.
	if err = b.Seal(record, false); err != nil {
		return err
	}
	return failure
}

func (m *mfaStore) begin(who account.Identity, client string, v *mfa.View, in mfa.Input, now time.Time) error {
	if !v.Admin && !v.Verified {
		invite, ok := m.invites[who.Name]
		if !ok || invite.Subject != system.ReviewDigest(who) || !now.Before(invite.Expires) {
			return mfa.SetupInvalid
		}
		if subtle.ConstantTimeCompare([]byte(invite.CodeHash), []byte(mfa.ProofHash(mfa.NormalizeProof(in.Code)))) != 1 {
			invite.Attempts++
			m.invites[who.Name] = invite
			if invite.Attempts >= mfa.MaxFactorAttempts {
				delete(m.invites, who.Name)
			}
			return mfa.SetupInvalid
		}
	}
	host, _ := os.Hostname()
	key, qr, err := mfa.NewFactor(who.Name, host)
	if err != nil {
		return err
	}
	deadline := now.Add(mfa.SetupLifetime)
	ticket := system.Token()
	delete(m.invites, who.Name)
	m.pending[who.Name] = mfa.Setup{Subject: system.ReviewDigest(who), Client: client, TicketHash: mfa.ProofHash(ticket), Secret: key, Expires: deadline}
	v.Deadline = &deadline
	v.Ticket = ticket
	v.SetupKey = key
	v.QR = base64.StdEncoding.EncodeToString(qr)
	return nil
}

func (m *mfaStore) confirm(who account.Identity, client string, in mfa.Input, now time.Time) ([]string, error) {
	setup, ok := m.pending[who.Name]
	if !ok || !now.Before(setup.Expires) || setup.Session != nil && !setup.Session.Live(now) || setup.Subject != system.ReviewDigest(who) || setup.Client != client || mfa.ProofHash(in.Ticket) != setup.TicketHash {
		return nil, mfa.Stale
	}
	record := mfa.Record{Secret: setup.Secret}
	if !record.Use(in.Code, now) {
		setup.Attempts++
		m.pending[who.Name] = setup
		if setup.Attempts >= mfa.MaxFactorAttempts {
			delete(m.pending, who.Name)
			return nil, mfa.Stale
		}
		return nil, mfa.Invalid
	}
	codes := record.NewCodes()
	link := mfa.Binding{Subject: setup.Subject, Device: system.Token()}
	if err := link.Seal(record, true); err != nil {
		return nil, err
	}
	if err := m.bind(who.Name, link, false); err != nil {
		// A busy configuration lock never published this candidate device.
		if errors.Is(err, refuse.Busy) {
			_ = os.Remove(link.Path())
		}
		return nil, err
	}
	return codes, nil
}

func (s *Service) factorTargets() map[string]account.Identity {
	targets := map[string]account.Identity{}
	for _, t := range s.registry() {
		a := t.storageRepo().Account
		if a.Held != nil || a.Directory != "" || a.Role(a.UID) != "Account" {
			continue
		}
		targets[a.Name] = a.Identity
		if a.Reseller != nil && a.Role(a.Reseller.UID) == "Reseller" {
			targets[a.Reseller.Name] = *a.Reseller
		}
	}
	return targets
}

// proof is who sends a request and what they have shown so far. It holds only
// while the store is locked.
type proof struct {
	who     account.Identity
	session *mfa.Session
	view    *mfa.View
}

// recent means a code within the last minutes. Security settings need one.
func (p proof) recent(now time.Time) bool {
	return p.session != nil && now.Before(p.session.Issued.Add(mfa.ProofWindow))
}

func (p proof) challenge() *mfa.View {
	p.view.Challenge = true
	return p.view
}

// factor is the code, the ticket or the setting that came with the request.
func (c *call) factor() mfa.Input {
	if c.common.Auth == nil {
		return mfa.Input{}
	}
	return *c.common.Auth
}

func (c *call) security(v *mfa.View) *web.Response {
	status := http.StatusOK
	if v.Challenge {
		status = http.StatusPreconditionRequired
	}
	return c.encoded(status, struct{ Security *mfa.View }{v})
}

func (s *Service) proof(c *call, now time.Time) (proof, error) {
	m := s.factors
	who := account.Identity{Name: "root"}
	if c.uid != 0 {
		if m.policy.Mode == "off" {
			return proof{}, refuse.Denied
		}
		var err error
		if who, err = s.readerIdentity(c.uid); err != nil {
			return proof{}, refuse.Denied
		}
	}
	l := m.session(who, c.client, c.session, now)
	return proof{who, l, m.view(who, l)}, nil
}

// admit returns a challenge for a caller who has to verify first. A session
// or a code on the command line covers the request.
func (s *Service) admit(c *call, now time.Time) (*mfa.View, error) {
	m := s.factors
	if m == nil {
		return nil, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	in := c.common.Auth
	if m.policy.Mode == "off" && in == nil {
		return nil, nil
	}
	p, err := s.proof(c, now)
	if err != nil {
		return nil, err
	}
	if in != nil {
		if c.client != "cli" || c.session != "" || !p.view.Enrolled || m.policy.Mode == "off" || in.Code == "" {
			return nil, refuse.Denied
		}
		if err = m.verify(p.who, in.Code, now); err != nil {
			return nil, err
		}
		// Never return this session's key. It only lets an administrator
		// stop the transfer that this request starts.
		_, c.lease = m.issueSession(p.who, c.client, now)
		return nil, nil
	}
	// Local programs run with the customer's Unix identity, so an API
	// transport flag must never exempt a customer or reseller from MFA.
	if p.view.Required && p.session == nil && !(c.uid == 0 && c.client == "cli" && !m.policy.RequireCLI && p.view.Enrolled) {
		return p.challenge(), nil
	}
	c.lease = p.session
	return nil, nil
}

// signIn starts a new session and returns its key once.
func (m *mfaStore) signIn(who account.Identity, client string, codes []string, issued time.Time) *mfa.View {
	key, l := m.issueSession(who, client, issued)
	v := m.view(who, l)
	v.Session, v.BackupCodes = key, codes
	return v
}

func (s *Service) factorStatus(_ *call, p proof, _ noInput, _ time.Time) (*mfa.View, error) {
	if p.view.Required && !p.view.Verified && s.factors.policy.Mode != "off" {
		return p.challenge(), nil
	}
	return p.view, nil
}

func (s *Service) lockFactor(c *call, p proof, _ noInput, _ time.Time) (*mfa.View, error) {
	if p.session != nil {
		s.factors.close(mfa.ProofHash(c.session))
	}
	return s.factors.view(p.who, nil), nil
}

func (s *Service) unlockFactor(c *call, p proof, _ noInput, now time.Time) (*mfa.View, error) {
	if err := s.factors.verify(p.who, c.factor().Code, now); err != nil {
		return nil, err
	}
	return s.factors.signIn(p.who, c.client, nil, now), nil
}

func (s *Service) beginFactor(c *call, p proof, _ noInput, now time.Time) (*mfa.View, error) {
	m, v := s.factors, p.view
	if v.Enrolled && !p.recent(now) {
		return p.challenge(), nil
	}
	if err := m.begin(p.who, c.client, v, c.factor(), now); err != nil {
		return nil, err
	}
	if v.Enrolled {
		setup := m.pending[p.who.Name]
		setup.Session = p.session
		setup.Expires = p.session.Issued.Add(mfa.ProofWindow)
		m.pending[p.who.Name] = setup
		v.Deadline = &setup.Expires
	}
	return v, nil
}

// ownSetup checks that the caller started the setup that it wants to end.
func (s *Service) ownSetup(c *call, p proof, now time.Time) error {
	setup, ok := s.factors.pending[p.who.Name]
	if !ok || setup.Subject != system.ReviewDigest(p.who) || setup.Client != c.client || setup.TicketHash != mfa.ProofHash(c.factor().Ticket) || setup.Session != nil && (setup.Session != p.session || !p.recent(now)) {
		return mfa.Stale
	}
	return nil
}

func (s *Service) cancelFactor(c *call, p proof, _ noInput, now time.Time) (*mfa.View, error) {
	if err := s.ownSetup(c, p, now); err != nil {
		return nil, err
	}
	delete(s.factors.pending, p.who.Name)
	return p.view, nil
}

func (s *Service) confirmFactor(c *call, p proof, _ noInput, now time.Time) (*mfa.View, error) {
	if err := s.ownSetup(c, p, now); err != nil {
		return nil, err
	}
	codes, err := s.factors.confirm(p.who, c.client, c.factor(), now)
	if err != nil {
		return nil, err
	}
	return s.factors.signIn(p.who, c.client, codes, now), nil
}

type factorPolicy struct{ Approval, Confirmation string }

func (s *Service) saveFactorPolicy(c *call, p proof, in factorPolicy, _ time.Time) (*mfa.View, error) {
	m := s.factors
	if c.uid != 0 {
		return nil, refuse.Denied
	}
	if in.Approval != m.policy.Version || in.Confirmation != "root" {
		return nil, mfa.Stale
	}
	next, wanted := m.policy, c.factor()
	next.Mode, next.Minutes, next.RequireCLI = wanted.Mode, wanted.Minutes, wanted.RequireCLI
	if err := m.commit(next, ""); err != nil {
		return nil, err
	}
	// Changing a setting must not extend the five-minute proof window.
	return m.signIn(p.who, c.client, nil, p.session.Issued), nil
}

func (s *Service) newFactorCodes(c *call, p proof, _ noInput, _ time.Time) (*mfa.View, error) {
	m := s.factors
	b := m.policy.Bindings[p.who.Name]
	record, err := b.Open()
	if err != nil {
		return nil, err
	}
	codes := record.NewCodes()
	if err = b.Seal(record, false); err != nil {
		return nil, err
	}
	m.revoke(p.who.Name)
	return m.signIn(p.who, c.client, codes, p.session.Issued), nil
}

type factorRemoval struct{ Confirmation string }

func (s *Service) removeFactor(c *call, p proof, in factorRemoval, _ time.Time) (*mfa.View, error) {
	m := s.factors
	if c.uid == 0 || m.policy.Mode != "optional" || in.Confirmation != p.who.Name {
		return nil, refuse.Denied
	}
	if err := m.bind(p.who.Name, mfa.Binding{}, true); err != nil {
		return nil, err
	}
	return m.view(p.who, nil), nil
}

// managesFactors is for the administrator once the verification is on.
func (s *Service) managesFactors(c *call, p proof) error {
	if c.uid != 0 || !p.view.Verified || s.factors.policy.Mode == "off" {
		return refuse.Denied
	}
	return nil
}

func (m *mfaStore) targetApproval(who account.Identity) string {
	return system.ReviewDigest([]any{m.policy.Version, who})
}

func (s *Service) listFactors(c *call, p proof, _ noInput, _ time.Time) (*mfa.View, error) {
	m := s.factors
	if c.uid != 0 {
		return nil, refuse.Denied
	}
	// Do not block unrelated authenticated requests while enumerating WHM.
	version := m.policy.Version
	m.mu.Unlock()
	targets := s.factorTargets()
	m.mu.Lock()
	if m.policy.Version != version || !p.session.Live(time.Now()) {
		return nil, mfa.Stale
	}
	if err := s.managesFactors(c, p); err != nil {
		return nil, err
	}
	p.view.Targets = []mfa.Target{}
	for _, name := range slices.Sorted(maps.Keys(targets)) {
		b, linked := m.policy.Bindings[name]
		enrolled := b.Device != "" && b.Subject == system.ReviewDigest(targets[name])
		p.view.Targets = append(p.view.Targets, mfa.Target{Name: name, Approval: m.targetApproval(targets[name]), Enrolled: enrolled, Pending: linked && !enrolled})
	}
	return p.view, nil
}

type factorTarget struct{ Target, Confirmation, Approval string }

// chosenFactor finds the person whose verification the administrator changes.
func (s *Service) chosenFactor(c *call, p proof, in factorTarget) (account.Identity, error) {
	var none account.Identity
	if c.uid != 0 {
		return none, refuse.Denied
	}
	var target account.Identity
	if system.Username.MatchString(in.Target) && in.Target != "root" {
		if who, _, err := account.Identify(in.Target); err == nil {
			if active, err := s.readerIdentity(who.UID); err == nil && who == active {
				target = who
			}
		}
	}
	if err := s.managesFactors(c, p); err != nil {
		return none, err
	}
	if target == none || in.Target != in.Confirmation || in.Approval != s.factors.targetApproval(target) {
		return none, mfa.Stale
	}
	return target, nil
}

func (s *Service) signOutFactor(c *call, p proof, in factorTarget, _ time.Time) (*mfa.View, error) {
	target, err := s.chosenFactor(c, p, in)
	if err != nil {
		return nil, err
	}
	s.factors.revoke(target.Name)
	return p.view, nil
}

func (s *Service) inviteFactor(c *call, p proof, in factorTarget, now time.Time) (*mfa.View, error) {
	target, err := s.chosenFactor(c, p, in)
	if err != nil {
		return nil, err
	}
	b := mfa.Binding{Subject: system.ReviewDigest(target)}
	if err = s.factors.bind(target.Name, b, false); err != nil {
		return nil, err
	}
	deadline := now.Add(mfa.SetupLifetime)
	p.view.Invitation, p.view.Deadline = mfa.RandomProof(), &deadline
	s.factors.invites[target.Name] = mfa.Invitation{Subject: b.Subject, CodeHash: mfa.ProofHash(p.view.Invitation), Expires: deadline}
	return p.view, nil
}

func (s *Service) releaseFactor(c *call, p proof, in factorTarget, _ time.Time) (*mfa.View, error) {
	target, err := s.chosenFactor(c, p, in)
	if err != nil {
		return nil, err
	}
	m := s.factors
	b, linked := m.policy.Bindings[target.Name]
	if m.policy.Mode != "optional" || !linked || b.Device != "" && b.Subject == system.ReviewDigest(target) {
		return nil, refuse.Denied
	}
	if err = m.bind(target.Name, mfa.Binding{}, true); err != nil {
		return nil, err
	}
	return p.view, nil
}
