package service

import (
	"context"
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

type noticeChange struct{ Notices *access.ProviderNotices }

func (s *noticeStore) save(q noticeChange) (Result, error) {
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

// noticeReview is what one reader has to know, and when they accepted it.
func (s *Service) noticeReview(uid uint32) (access.NoticeReview, error) {
	p := s.notices.snapshot()
	if !p.Active() {
		return access.NoticeReview{}, refuse.Denied
	}
	id, err := s.readerIdentity(uid)
	if err != nil {
		return access.NoticeReview{}, err
	}
	v := p.Review(id)
	// The fingerprint changes on account recreation even if the UID is reused.
	var receipt access.NoticeReceipt
	path := noticeReceipt(uid)
	if err = system.Private(path, false); errors.Is(err, os.ErrNotExist) {
		return v, nil
	} else if err != nil {
		return v, err
	}
	f, err := os.Open(path)
	if err != nil {
		return v, err
	}
	defer f.Close()
	if system.ReadJSON(f, &receipt) != nil || receipt.At.IsZero() || !system.Digest.MatchString(receipt.Approval) {
		return v, refuse.Invalid
	}
	if receipt.Approval == v.Approval {
		v.AcceptedAt = &receipt.At
	}
	return v, nil
}

// One small receipt per Unix UID, outside the configuration vault.
func noticeReceipt(uid uint32) string {
	return filepath.Join(system.DataDir, "privacy-"+strconv.FormatUint(uint64(uid), 10))
}

func (s *Service) readNotices(_ context.Context, c *call, _ noInput) (Result, error) {
	if c.uid == 0 {
		return result(s.notices.snapshot()), nil
	}
	v, err := s.noticeReview(c.uid)
	return Result{Privacy: &v}, err
}

type noticeAcceptance struct {
	Approval                 string
	Agree, AcknowledgePolicy bool
}

func (in noticeAcceptance) covers(v access.NoticeReview) bool {
	return v.Active() && in.Approval == v.Approval && in.Agree == (v.Agreement != "") && in.AcknowledgePolicy == (v.Policy != "")
}

func (s *Service) acceptNotices(_ context.Context, c *call, in noticeAcceptance) (Result, error) {
	if c.uid == 0 {
		return Result{}, refuse.Denied
	}
	v, err := s.noticeReview(c.uid)
	if err != nil {
		return Result{}, err
	}
	if !in.covers(v) || s.notices.snapshot().Revision != v.Revision {
		return Result{}, access.StalePrivacy
	}
	if v.AcceptedAt == nil {
		now := time.Now().UTC()
		if err = system.WriteJSON(noticeReceipt(c.uid), access.NoticeReceipt{Approval: v.Approval, At: now}); err != nil {
			return Result{}, err
		}
		v.AcceptedAt = &now
	}
	return Result{Privacy: &v}, nil
}

func (s *Service) saveNotices(_ context.Context, _ *call, in noticeChange) (Result, error) {
	return s.notices.save(in)
}
