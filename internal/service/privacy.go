package service

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

type noticeStore struct {
	current atomic.Pointer[access.ProviderNotices]
}

func (s *noticeStore) snapshot() access.ProviderNotices {
	if p := s.current.Load(); p != nil {
		return *p
	}
	return access.ProviderNotices{}
}
func (s *noticeStore) save(q Request) (Result, error) {
	if q.Notices == nil {
		return Result{}, refuse.Invalid
	}
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return Result{}, err
	}
	defer lock.Close()
	old := s.snapshot()
	if q.Notices.Revision != old.Revision {
		return Result{}, access.StalePrivacy
	}
	tidy := func(text string) string { return strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n")) }
	next := access.ProviderNotices{Revision: system.Token(), Agreement: tidy(q.Notices.Agreement), Policy: tidy(q.Notices.Policy)}
	if !next.Valid() {
		return Result{}, access.InvalidPrivacy
	}
	if old.Agreement == next.Agreement && old.Policy == next.Policy {
		return result(old), nil
	}
	if err = system.WriteJSON(filepath.Join(system.ConfigDir, access.PrivacyFile), next); err != nil {
		return Result{}, err
	}
	s.current.Store(&next)
	return result(next), nil
}
func result(p access.ProviderNotices) Result {
	return Result{Privacy: &access.NoticeReview{ProviderNotices: p}}
}

// The Unix peer, not the selected customer, is the reader. A reseller with
// several accounts acknowledges the same server notice only once.
func (s *Service) readerIdentity(uid uint32) (account.Identity, error) {
	for _, t := range s.registry() {
		a := t.storageRepo().Account
		switch a.Role(uid) {
		case "Account":
			return a.Identity, nil
		case "Reseller":
			return *a.Reseller, nil
		}
	}
	return account.Identity{}, refuse.Denied
}
func accepts(v access.NoticeReview, q Request) bool {
	return v.Active() && q.Approval == v.Approval && q.Agree == (v.Agreement != "") && q.AcknowledgePolicy == (v.Policy != "")
}

func (s *Service) privacyAccess(q Request, uid uint32) (Result, error) {
	p := s.notices.snapshot()
	if q.Action == "savePrivacy" {
		if uid != 0 {
			return Result{}, refuse.Denied
		}
		return s.notices.save(q)
	}
	if uid == 0 {
		if q.Action == "privacy" {
			return result(p), nil
		}
		if q.Action == "acceptPrivacy" {
			return Result{}, refuse.Denied
		}
		return Result{}, nil
	}
	if !p.Active() {
		if q.Action == "acceptPrivacy" || q.Action == "privacy" {
			return Result{}, refuse.Denied
		}
		return Result{}, nil
	}
	id, err := s.readerIdentity(uid)
	if err != nil {
		return Result{}, err
	}
	v := p.Review(id)
	// One small receipt per Unix UID, outside the configuration vault. The
	// fingerprint changes on account recreation even if the UID is reused.
	path := filepath.Join(system.DataDir, "privacy-"+strconv.FormatUint(uint64(uid), 10))
	var receipt access.NoticeReceipt
	if err = system.Private(path, false); err == nil {
		f, e := os.Open(path)
		if e != nil {
			return Result{}, e
		}
		defer f.Close()
		if system.ReadJSON(f, &receipt) != nil || receipt.At.IsZero() || !system.Digest.MatchString(receipt.Approval) {
			return Result{}, refuse.Invalid
		}
		if receipt.Approval == v.Approval {
			v.AcceptedAt = &receipt.At
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Result{}, err
	}
	if q.Action == "acceptPrivacy" {
		if !accepts(v, q) || s.notices.snapshot().Revision != v.Revision {
			return Result{}, access.StalePrivacy
		}
		if v.AcceptedAt == nil {
			now := time.Now().UTC()
			if err = system.WriteJSON(path, access.NoticeReceipt{Approval: v.Approval, At: now}); err != nil {
				return Result{}, err
			}
			v.AcceptedAt = &now
		}
	}
	if q.Action == "privacy" || q.Action == "acceptPrivacy" || v.AcceptedAt == nil {
		return Result{Privacy: &v}, nil
	}
	return Result{}, nil
}
