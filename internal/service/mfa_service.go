package service

import (
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/mfa"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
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

func (m *mfaStore) manage(v *mfa.View, targets map[string]account.Identity, q Request, now time.Time) error {
	if !v.Admin || !v.Verified || m.policy.Mode == "off" {
		return refuse.Denied
	}
	if q.Action == "mfaManage" {
		v.Targets = []mfa.Target{}
		for _, name := range slices.Sorted(maps.Keys(targets)) {
			b, linked := m.policy.Bindings[name]
			enrolled := b.Device != "" && b.Subject == system.ReviewDigest(targets[name])
			v.Targets = append(v.Targets, mfa.Target{Name: name, Approval: system.ReviewDigest([]any{m.policy.Version, targets[name]}), Enrolled: enrolled, Pending: linked && !enrolled})
		}
		return nil
	}
	id, ok := targets[q.Target]
	if !ok || q.Target != q.Confirmation || q.Approval != system.ReviewDigest([]any{m.policy.Version, id}) {
		return mfa.Stale
	}
	switch q.Action {
	case "mfaSignOut":
		m.revoke(id.Name)
	case "mfaInvite":
		b := mfa.Binding{Subject: system.ReviewDigest(id)}
		if err := m.bind(id.Name, b, false); err != nil {
			return err
		}
		v.Invitation = mfa.RandomProof()
		deadline := now.Add(mfa.SetupLifetime)
		v.Deadline = &deadline
		m.invites[id.Name] = mfa.Invitation{Subject: b.Subject, CodeHash: mfa.ProofHash(v.Invitation), Expires: deadline}
	case "mfaRelease":
		b, linked := m.policy.Bindings[id.Name]
		if m.policy.Mode != "optional" || !linked || b.Device != "" && b.Subject == system.ReviewDigest(id) {
			return refuse.Denied
		}
		if err := m.bind(id.Name, mfa.Binding{}, true); err != nil {
			return err
		}
	default:
		return refuse.Invalid
	}
	return nil
}

func (s *Service) factorAccess(q Request, uid uint32, client string, now time.Time) (*mfa.View, *mfa.Session, error) {
	m := s.factors
	if m == nil {
		return nil, nil, nil
	}
	security := strings.HasPrefix(q.Action, "mfa")
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.policy.Mode == "off" && !security && q.Auth == nil {
		return nil, nil, nil
	}
	who := account.Identity{Name: "root"}
	if uid != 0 {
		if m.policy.Mode == "off" {
			return nil, nil, refuse.Denied
		}
		var err error
		who, err = s.readerIdentity(uid)
		if err != nil {
			return nil, nil, refuse.Denied
		}
	}
	l := m.session(who, client, q.Session, now)
	v := m.view(who, l)
	// Local programs run with the customer's Unix identity, so an API
	// transport flag must never exempt a customer or reseller from MFA.
	if !security {
		if q.Auth != nil {
			if client != "cli" || q.Session != "" || !v.Enrolled || m.policy.Mode == "off" || q.Auth.Code == "" {
				return nil, nil, refuse.Denied
			}
			if err := m.verify(who, q.Auth.Code, now); err != nil {
				return nil, nil, err
			}
			// Never return this lease's bearer key. Retain the lease only for
			// the duration of this request so streamed transfers can be revoked.
			_, one := m.issueSession(who, client, now)
			return nil, one, nil
		}
		if !v.Required || l != nil || uid == 0 && client == "cli" && !m.policy.RequireCLI && v.Enrolled {
			return nil, l, nil
		}
		v.Challenge = true
		return v, nil, nil
	}
	var in mfa.Input
	if q.Auth != nil {
		in = *q.Auth
	}
	fresh := l != nil && now.Before(l.Issued.Add(mfa.ProofWindow))
	var codes []string
	var err error
	switch q.Action {
	case "mfaStatus":
		if v.Required && !v.Verified && m.policy.Mode != "off" {
			v.Challenge = true
		}
		return v, l, nil
	case "mfaLock":
		if l != nil {
			m.close(mfa.ProofHash(q.Session))
		}
		return m.view(who, nil), nil, nil
	case "mfaUnlock":
		err = m.verify(who, in.Code, now)
	case "mfaCancel", "mfaConfirm":
		setup, ok := m.pending[who.Name]
		if !ok || setup.Subject != system.ReviewDigest(who) || setup.Client != client || setup.TicketHash != mfa.ProofHash(in.Ticket) || setup.Session != nil && (setup.Session != l || !fresh) {
			return nil, nil, mfa.Stale
		}
		if q.Action == "mfaCancel" {
			delete(m.pending, who.Name)
			return v, l, nil
		}
		codes, err = m.confirm(who, client, in, now)
	case "mfaBegin":
		if v.Enrolled && !fresh {
			v.Challenge = true
			return v, nil, nil
		}
		if err = m.begin(who, client, v, in, now); err != nil {
			return nil, nil, err
		}
		if v.Enrolled {
			setup := m.pending[who.Name]
			setup.Session = l
			setup.Expires = l.Issued.Add(mfa.ProofWindow)
			m.pending[who.Name] = setup
			v.Deadline = &setup.Expires
		}
		return v, l, nil
	default:
		if !fresh {
			if !v.Enrolled {
				return nil, nil, refuse.Denied
			}
			v.Challenge = true
			return v, nil, nil
		}
		switch q.Action {
		case "mfaManage", "mfaInvite", "mfaRelease", "mfaSignOut":
			if uid != 0 {
				return nil, nil, refuse.Denied
			}
			if q.Action == "mfaManage" {
				// Do not block unrelated authenticated requests while enumerating WHM.
				version := m.policy.Version
				m.mu.Unlock()
				targets := s.factorTargets()
				m.mu.Lock()
				if m.policy.Version != version || !l.Live(time.Now()) {
					return nil, nil, mfa.Stale
				}
				err = m.manage(v, targets, q, now)
			} else {
				targets := map[string]account.Identity{}
				if system.Username.MatchString(q.Target) && q.Target != "root" {
					id, _, e := account.Identify(q.Target)
					if e == nil {
						active, e := s.readerIdentity(id.UID)
						if e == nil && id == active {
							targets[id.Name] = id
						}
					}
				}
				err = m.manage(v, targets, q, now)
			}
			if err != nil {
				return nil, nil, err
			}
			return v, l, nil
		case "mfaPolicy":
			if uid != 0 {
				return nil, nil, refuse.Denied
			}
			if q.Approval != m.policy.Version || q.Confirmation != "root" {
				return nil, nil, mfa.Stale
			}
			p := m.policy
			p.Mode, p.Minutes, p.RequireCLI = in.Mode, in.Minutes, in.RequireCLI
			err = m.commit(p, "")
		case "mfaCodes":
			b := m.policy.Bindings[who.Name]
			record, e := b.Open()
			if e != nil {
				return nil, nil, e
			}
			codes = record.NewCodes()
			err = b.Seal(record, false)
			if err == nil {
				m.revoke(who.Name)
			}
		case "mfaRemove":
			if uid == 0 || m.policy.Mode != "optional" || q.Confirmation != who.Name {
				return nil, nil, refuse.Denied
			}
			if err = m.bind(who.Name, mfa.Binding{}, true); err != nil {
				return nil, nil, err
			}
			return m.view(who, nil), nil, nil
		default:
			return nil, nil, refuse.Invalid
		}
	}
	if err != nil {
		return nil, nil, err
	}
	// Changing a setting must not extend the five-minute proof window.
	if q.Action == "mfaCodes" || q.Action == "mfaPolicy" {
		now = l.Issued
	}
	key, l := m.issueSession(who, client, now)
	v = m.view(who, l)
	v.Session = key
	v.BackupCodes = codes
	return v, l, nil
}
