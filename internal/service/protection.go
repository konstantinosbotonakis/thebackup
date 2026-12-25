package service

import (
	"log"
	"maps"
	"time"
)

func (t *Tenant) markCopied(keyID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.state
	s.Copied = maps.Clone(s.Copied)
	if s.Copied == nil {
		s.Copied = map[string]time.Time{}
	}
	s.Copied[keyID] = time.Now().UTC()
	if err := t.save(s); err != nil {
		log.Printf("cannot record the copy time: %v", err)
	}
}
