package service

import (
	"maps"
	"sync"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/mfa"
	"thebackup/internal/system"
)

type mfaStore struct {
	mu       sync.Mutex
	policy   mfa.Policy
	sessions map[string]*mfa.Session
	pending  map[string]mfa.Setup
	invites  map[string]mfa.Invitation
}

func newMFAStore(p mfa.Policy) *mfaStore {
	return &mfaStore{policy: p, sessions: make(map[string]*mfa.Session), pending: make(map[string]mfa.Setup), invites: make(map[string]mfa.Invitation)}
}

// The mutex covers code consumption and durable storage. Validate the
// caller's current identity and panel binding again on every request.
func (m *mfaStore) session(who account.Identity, client, key string, now time.Time) *mfa.Session {
	if !system.Digest.MatchString(key) {
		return nil
	}
	l := m.sessions[mfa.ProofHash(key)]
	if !l.Live(now) || l.Subject != system.ReviewDigest(who) || l.Client != client {
		return nil
	}
	return l
}
func (m *mfaStore) issueSession(who account.Identity, client string, now time.Time) (string, *mfa.Session) {
	count := 0
	var oldest string
	for id, l := range m.sessions {
		if !l.Live(now) {
			m.close(id)
			continue
		}
		if l.Name == who.Name {
			count++
			if oldest == "" || l.Issued.Before(m.sessions[oldest].Issued) {
				oldest = id
			}
		}
	}
	if count >= 8 {
		m.close(oldest)
	}
	key := system.Token()
	l := &mfa.Session{Name: who.Name, Subject: system.ReviewDigest(who), Client: client, Issued: now, Expires: now.Add(time.Duration(m.policy.Minutes) * time.Minute), Done: make(chan struct{})}
	l.ID = mfa.ProofHash(key)
	m.sessions[l.ID] = l
	return key, l
}
func (m *mfaStore) end(lease *mfa.Session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.close(lease.ID)
}

func (m *mfaStore) close(hash string) {
	if l := m.sessions[hash]; l != nil {
		close(l.Done)
		delete(m.sessions, hash)
	}
}
func (m *mfaStore) revoke(name string) {
	for hash, l := range m.sessions {
		if name == "" || l.Name == name {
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

func (m *mfaStore) enabled() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.policy.Mode != "off"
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
		if !now.Before(l.Expires) {
			m.close(key)
		}
	}
	maps.DeleteFunc(m.pending, func(_ string, p mfa.Setup) bool {
		return !now.Before(p.Expires) || p.Session != nil && !p.Session.Live(now)
	})
	maps.DeleteFunc(m.invites, func(_ string, i mfa.Invitation) bool { return !now.Before(i.Expires) })
}
