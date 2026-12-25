package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

const privacyFile = "privacy-notices"

var invalidPrivacy = refuse(http.StatusBadRequest, "Use plain text, up to 6,000 UTF-8 bytes per notice.")
var stalePrivacy = refuse(http.StatusConflict, "These notices have changed. Refresh and review the current version.")

type providerNotices struct {
	Revision  string
	Agreement string
	Policy    string
}
type noticeReview struct {
	providerNotices
	Approval   string     `json:",omitempty"`
	AcceptedAt *time.Time `json:",omitempty"`
}
type noticeReceipt struct {
	Approval string
	At       time.Time
}
type noticeStore struct {
	current atomic.Pointer[providerNotices]
}

func (s *noticeStore) snapshot() providerNotices {
	if p := s.current.Load(); p != nil {
		return *p
	}
	return providerNotices{}
}
func (p providerNotices) active() bool { return p.Agreement != "" || p.Policy != "" }
func (p providerNotices) valid() bool {
	if !digest.MatchString(p.Revision) {
		return false
	}
	for _, message := range []string{p.Agreement, p.Policy} {
		if len(message) > 6000 || strings.TrimSpace(message) != message || strings.IndexFunc(message, func(r rune) bool {
			return r == utf8.RuneError || r != '\n' && unicode.IsControl(r) || unicode.In(r, unicode.Cf)
		}) >= 0 {
			return false
		}
	}
	return true
}
func loadNotices(dir string) (providerNotices, error) {
	path := filepath.Join(dir, privacyFile)
	if err := private(path, false); errors.Is(err, os.ErrNotExist) {
		return providerNotices{}, nil
	} else if err != nil {
		return providerNotices{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return providerNotices{}, err
	}
	defer f.Close()
	var p providerNotices
	if readJSON(f, &p) != nil || !p.valid() {
		return providerNotices{}, invalidPrivacy
	}
	return p, nil
}
func (s *noticeStore) save(q Request) (Result, error) {
	if q.Notices == nil {
		return Result{}, invalid
	}
	lock, err := acquire("enrol.lock")
	if err != nil {
		return Result{}, err
	}
	defer lock.Close()
	old := s.snapshot()
	if q.Notices.Revision != old.Revision {
		return Result{}, stalePrivacy
	}
	tidy := func(text string) string { return strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n")) }
	next := providerNotices{token(), tidy(q.Notices.Agreement), tidy(q.Notices.Policy)}
	if !next.valid() {
		return Result{}, invalidPrivacy
	}
	if old.Agreement == next.Agreement && old.Policy == next.Policy {
		return old.result(), nil
	}
	if err = writeJSON(filepath.Join(configDir, privacyFile), next); err != nil {
		return Result{}, err
	}
	s.current.Store(&next)
	return next.result(), nil
}
func (p providerNotices) result() Result { return Result{Privacy: &noticeReview{providerNotices: p}} }

// The Unix peer, not the selected customer, is the reader. A reseller with
// several accounts acknowledges the same server notice only once.
func (s *Service) readerIdentity(uid uint32) (Identity, error) {
	for _, t := range s.registry() {
		a := t.storageRepo().Account
		switch a.role(uid) {
		case "Account":
			return a.Identity, nil
		case "Reseller":
			return *a.Reseller, nil
		}
	}
	return Identity{}, denied
}
func (p providerNotices) review(id Identity) noticeReview {
	return noticeReview{providerNotices: p, Approval: reviewDigest([]any{id, p})}
}
func (v noticeReview) accepts(q Request) bool {
	return v.active() && q.Approval == v.Approval && q.Agree == (v.Agreement != "") && q.AcknowledgePolicy == (v.Policy != "")
}

func (s *Service) privacyAccess(q Request, uid uint32) (Result, error) {
	p := s.notices.snapshot()
	if q.Action == "savePrivacy" {
		if uid != 0 {
			return Result{}, denied
		}
		return s.notices.save(q)
	}
	if uid == 0 {
		if q.Action == "privacy" {
			return p.result(), nil
		}
		if q.Action == "acceptPrivacy" {
			return Result{}, denied
		}
		return Result{}, nil
	}
	if !p.active() {
		if q.Action == "acceptPrivacy" || q.Action == "privacy" {
			return Result{}, denied
		}
		return Result{}, nil
	}
	id, err := s.readerIdentity(uid)
	if err != nil {
		return Result{}, err
	}
	v := p.review(id)
	// One small receipt per Unix UID, outside the configuration vault. The
	// fingerprint changes on account recreation even if the UID is reused.
	path := filepath.Join(dataDir, "privacy-"+strconv.FormatUint(uint64(uid), 10))
	var receipt noticeReceipt
	if err = private(path, false); err == nil {
		f, e := os.Open(path)
		if e != nil {
			return Result{}, e
		}
		defer f.Close()
		if readJSON(f, &receipt) != nil || receipt.At.IsZero() || !digest.MatchString(receipt.Approval) {
			return Result{}, invalid
		}
		if receipt.Approval == v.Approval {
			v.AcceptedAt = &receipt.At
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Result{}, err
	}
	if q.Action == "acceptPrivacy" {
		if !v.accepts(q) || s.notices.snapshot().Revision != v.Revision {
			return Result{}, stalePrivacy
		}
		if v.AcceptedAt == nil {
			now := time.Now().UTC()
			if err = writeJSON(path, noticeReceipt{v.Approval, now}); err != nil {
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
