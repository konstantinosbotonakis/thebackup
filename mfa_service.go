package main

import (
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"time"
)

// These fields are stripped at the socket boundary before ordinary
// request handling, restore approvals, queue persistence or hook input.
type factorInput struct {
	Code, Ticket, Mode string
	Minutes            int
	RequireCLI         bool
}
type factorTarget struct {
	Name, Approval    string
	Enrolled, Pending bool
}
type factorView struct {
	Actor, Mode                               string
	Admin, Enrolled, Required, Verified       bool
	Minutes                                   int
	RequireCLI                                bool
	Approval                                  string         `json:",omitempty"`
	Targets                                   []factorTarget `json:",omitempty"`
	SetupKey, QR, Ticket, Invitation, Session string         `json:",omitempty"`
	BackupCodes                               []string       `json:",omitempty"`
	Deadline, Expires                         *time.Time     `json:",omitempty"`
	challenge                                 bool
}

func (m *mfaStore) view(who Identity, l *factorSession) *factorView {
	b, linked := m.policy.Bindings[who.Name]
	root := who.UID == 0
	enrolled := b.Device != "" && b.Subject == reviewDigest(who)
	v := &factorView{Actor: who.Name, Mode: m.policy.Mode, Admin: root, Enrolled: enrolled, Required: root || linked || m.policy.Mode == "required", Verified: l != nil, Minutes: m.policy.Minutes, RequireCLI: m.policy.RequireCLI}
	if l != nil {
		v.Expires = &l.expires
	}
	if root {
		v.Approval = m.policy.Version
	}
	return v
}

func (m *mfaStore) commit(p factorPolicy, name string) error {
	p.Version = token()
	if err := saveFactors(p); err != nil {
		return err
	}
	old := m.policy.Bindings[name]
	m.policy = p
	m.revoke(name)
	if old.Device != "" && p.Bindings[name].Device != old.Device {
		// An old encrypted file is unreachable after its registry entry changes.
		_ = os.Remove(old.path())
	}
	return nil
}
func (m *mfaStore) bind(name string, b factorBinding, remove bool) error {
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
func resetRootFactor() error {
	lock, err := acquire("serve.lock")
	if err != nil {
		return errors.New("stop TheBackup before resetting administrator authentication")
	}
	defer lock.Close()
	p, err := loadFactors(configDir)
	if err != nil {
		return err
	}
	if p.Version == "" {
		return missing
	}
	p.RequireCLI = true
	m := newMFAStore(p)
	return m.bind("root", factorBinding{}, false)
}

func (m *mfaStore) verify(who Identity, code string, now time.Time) error {
	b := m.policy.Bindings[who.Name]
	if b.Subject != reviewDigest(who) || b.Device == "" {
		return denied
	}
	record, err := b.read()
	if err != nil {
		return err
	}
	if now.Before(record.LockedUntil) {
		return factorLimited
	}
	record.LockedUntil = time.Time{}
	var failure error
	if record.use(code, now) {
		record.Failures = 0
	} else {
		record.Failures++
		failure = factorInvalid
		if record.Failures >= maxFactorAttempts {
			record.Failures = 0
			record.LockedUntil = now.Add(proofWindow)
			failure = factorLimited
		}
	}
	// The code must be consumed durably before any session can be issued.
	if err = b.write(record, false); err != nil {
		return err
	}
	return failure
}

func (m *mfaStore) begin(who Identity, client string, v *factorView, in factorInput, now time.Time) error {
	if !v.Admin && !v.Verified {
		invite, ok := m.invites[who.Name]
		if !ok || invite.subject != reviewDigest(who) || !now.Before(invite.expires) {
			return factorSetupInvalid
		}
		if subtle.ConstantTimeCompare([]byte(invite.codeHash), []byte(proofHash(normalizeProof(in.Code)))) != 1 {
			invite.attempts++
			m.invites[who.Name] = invite
			if invite.attempts >= maxFactorAttempts {
				delete(m.invites, who.Name)
			}
			return factorSetupInvalid
		}
	}
	host, _ := os.Hostname()
	key, qr, err := newFactor(who.Name, host)
	if err != nil {
		return err
	}
	deadline := now.Add(setupLifetime)
	ticket := token()
	delete(m.invites, who.Name)
	m.pending[who.Name] = factorSetup{subject: reviewDigest(who), client: client, ticketHash: proofHash(ticket), secret: key, expires: deadline}
	v.Deadline = &deadline
	v.Ticket = ticket
	v.SetupKey = key
	v.QR = base64.StdEncoding.EncodeToString(qr)
	return nil
}

func (m *mfaStore) confirm(who Identity, client string, in factorInput, now time.Time) ([]string, error) {
	setup, ok := m.pending[who.Name]
	if !ok || !now.Before(setup.expires) || setup.session != nil && !setup.session.live(now) || setup.subject != reviewDigest(who) || setup.client != client || proofHash(in.Ticket) != setup.ticketHash {
		return nil, factorStale
	}
	record := factorRecord{Secret: setup.secret}
	if !record.use(in.Code, now) {
		setup.attempts++
		m.pending[who.Name] = setup
		if setup.attempts >= maxFactorAttempts {
			delete(m.pending, who.Name)
			return nil, factorStale
		}
		return nil, factorInvalid
	}
	codes := record.newCodes()
	link := factorBinding{Subject: setup.subject, Device: token()}
	if err := link.write(record, true); err != nil {
		return nil, err
	}
	if err := m.bind(who.Name, link, false); err != nil {
		// A busy configuration lock never published this candidate device.
		if errors.Is(err, busy) {
			_ = os.Remove(link.path())
		}
		return nil, err
	}
	return codes, nil
}

func (s *Service) factorTargets() map[string]Identity {
	targets := map[string]Identity{}
	for _, t := range s.registry() {
		a := t.storageRepo().Account
		if a.Held != nil || a.Directory != "" || a.role(a.UID) != "Account" {
			continue
		}
		targets[a.Name] = a.Identity
		if a.Reseller != nil && a.role(a.Reseller.UID) == "Reseller" {
			targets[a.Reseller.Name] = *a.Reseller
		}
	}
	return targets
}

func (m *mfaStore) manage(v *factorView, targets map[string]Identity, q Request, now time.Time) error {
	if !v.Admin || !v.Verified || m.policy.Mode == "off" {
		return denied
	}
	if q.Action == "mfaManage" {
		v.Targets = []factorTarget{}
		for _, name := range slices.Sorted(maps.Keys(targets)) {
			b, linked := m.policy.Bindings[name]
			enrolled := b.Device != "" && b.Subject == reviewDigest(targets[name])
			v.Targets = append(v.Targets, factorTarget{name, reviewDigest([]any{m.policy.Version, targets[name]}), enrolled, linked && !enrolled})
		}
		return nil
	}
	id, ok := targets[q.Target]
	if !ok || q.Target != q.Confirmation || q.Approval != reviewDigest([]any{m.policy.Version, id}) {
		return factorStale
	}
	switch q.Action {
	case "mfaSignOut":
		m.revoke(id.Name)
	case "mfaInvite":
		b := factorBinding{Subject: reviewDigest(id)}
		if err := m.bind(id.Name, b, false); err != nil {
			return err
		}
		v.Invitation = randomProof()
		deadline := now.Add(setupLifetime)
		v.Deadline = &deadline
		m.invites[id.Name] = factorInvitation{subject: b.Subject, codeHash: proofHash(v.Invitation), expires: deadline}
	case "mfaRelease":
		b, linked := m.policy.Bindings[id.Name]
		if m.policy.Mode != "optional" || !linked || b.Device != "" && b.Subject == reviewDigest(id) {
			return denied
		}
		if err := m.bind(id.Name, factorBinding{}, true); err != nil {
			return err
		}
	default:
		return invalid
	}
	return nil
}

func (s *Service) factorAccess(q Request, uid uint32, client string, now time.Time) (*factorView, *factorSession, error) {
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
	who := Identity{Name: "root"}
	if uid != 0 {
		if m.policy.Mode == "off" {
			return nil, nil, denied
		}
		var err error
		who, err = s.readerIdentity(uid)
		if err != nil {
			return nil, nil, denied
		}
	}
	l := m.session(who, client, q.Session, now)
	v := m.view(who, l)
	// Local programs run with the customer's Unix identity, so an API
	// transport flag must never exempt a customer or reseller from MFA.
	if !security {
		if q.Auth != nil {
			if client != "cli" || q.Session != "" || !v.Enrolled || m.policy.Mode == "off" || q.Auth.Code == "" {
				return nil, nil, denied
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
		v.challenge = true
		return v, nil, nil
	}
	var in factorInput
	if q.Auth != nil {
		in = *q.Auth
	}
	fresh := l != nil && now.Before(l.issued.Add(proofWindow))
	var codes []string
	var err error
	switch q.Action {
	case "mfaStatus":
		if v.Required && !v.Verified && m.policy.Mode != "off" {
			v.challenge = true
		}
		return v, l, nil
	case "mfaLock":
		if l != nil {
			m.close(proofHash(q.Session))
		}
		return m.view(who, nil), nil, nil
	case "mfaUnlock":
		err = m.verify(who, in.Code, now)
	case "mfaCancel", "mfaConfirm":
		setup, ok := m.pending[who.Name]
		if !ok || setup.subject != reviewDigest(who) || setup.client != client || setup.ticketHash != proofHash(in.Ticket) || setup.session != nil && (setup.session != l || !fresh) {
			return nil, nil, factorStale
		}
		if q.Action == "mfaCancel" {
			delete(m.pending, who.Name)
			return v, l, nil
		}
		codes, err = m.confirm(who, client, in, now)
	case "mfaBegin":
		if v.Enrolled && !fresh {
			v.challenge = true
			return v, nil, nil
		}
		if err = m.begin(who, client, v, in, now); err != nil {
			return nil, nil, err
		}
		if v.Enrolled {
			setup := m.pending[who.Name]
			setup.session = l
			setup.expires = l.issued.Add(proofWindow)
			m.pending[who.Name] = setup
			v.Deadline = &setup.expires
		}
		return v, l, nil
	default:
		if !fresh {
			if !v.Enrolled {
				return nil, nil, denied
			}
			v.challenge = true
			return v, nil, nil
		}
		switch q.Action {
		case "mfaManage", "mfaInvite", "mfaRelease", "mfaSignOut":
			if uid != 0 {
				return nil, nil, denied
			}
			if q.Action == "mfaManage" {
				// Do not block unrelated authenticated requests while enumerating WHM.
				version := m.policy.Version
				m.mu.Unlock()
				targets := s.factorTargets()
				m.mu.Lock()
				if m.policy.Version != version || !l.live(time.Now()) {
					return nil, nil, factorStale
				}
				err = m.manage(v, targets, q, now)
			} else {
				targets := map[string]Identity{}
				if username.MatchString(q.Target) && q.Target != "root" {
					id, _, e := identify(q.Target)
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
				return nil, nil, denied
			}
			if q.Approval != m.policy.Version || q.Confirmation != "root" {
				return nil, nil, factorStale
			}
			p := m.policy
			p.Mode, p.Minutes, p.RequireCLI = in.Mode, in.Minutes, in.RequireCLI
			err = m.commit(p, "")
		case "mfaCodes":
			b := m.policy.Bindings[who.Name]
			record, e := b.read()
			if e != nil {
				return nil, nil, e
			}
			codes = record.newCodes()
			err = b.write(record, false)
			if err == nil {
				m.revoke(who.Name)
			}
		case "mfaRemove":
			if uid == 0 || m.policy.Mode != "optional" || q.Confirmation != who.Name {
				return nil, nil, denied
			}
			if err = m.bind(who.Name, factorBinding{}, true); err != nil {
				return nil, nil, err
			}
			return m.view(who, nil), nil, nil
		default:
			return nil, nil, invalid
		}
	}
	if err != nil {
		return nil, nil, err
	}
	// Changing a setting must not extend the five-minute proof window.
	if q.Action == "mfaCodes" || q.Action == "mfaPolicy" {
		now = l.issued
	}
	key, l := m.issueSession(who, client, now)
	v = m.view(who, l)
	v.Session = key
	v.BackupCodes = codes
	return v, l, nil
}
