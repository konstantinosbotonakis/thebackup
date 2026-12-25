package service

import (
	"context"
	"time"

	"thebackup/internal/refuse"
	"thebackup/internal/storage"
)

type measurement struct{ Destination, Target, Approval string }

// Destinations are measured through their configured SSH alias. Object
// listings always use one enrolled repository's prefix and credentials.
func (s *Service) measurementTarget(book storage.Book, name string, q measurement) (storage.Repository, storage.Limits, int, error) {
	var r storage.Repository
	var l storage.Limits
	if q.Destination != "" {
		p, ok := book.Profiles[q.Destination]
		if !ok || q.Target != "" || p.Changed || p.Version != q.Approval || p.Type != "sftp" {
			return r, l, 0, refuse.StorageChanged
		}
		r.Repo = p.Base
		l = p.Limits
		parents := 0
		if p.Root != "" {
			parents = 1
		}
		return r, l, parents, l.Allow("ls")
	}
	t := s.registry()[name]
	if t == nil || t.repo.Held != nil {
		return r, l, 0, refuse.Denied
	}
	r = t.storageRepo()
	if q.Target != "" {
		var err error
		r, err = r.NamedCopy(q.Target)
		if err != nil {
			return r, l, 0, refuse.Missing
		}
	}
	l = storage.EffectiveLimits(storage.MatchesStorage(book.Rules, r.Repo))
	kind := storage.Backend(r.Repo)
	if kind != "s3" && kind != "sftp" || q.Approval != r.CapacityVersion(l) {
		return r, l, 0, refuse.StorageChanged
	}
	return r, l, 0, l.Allow("ls")
}

func (s *Service) measureStorage(ctx context.Context, c *call, q measurement) (Result, error) {
	book, err := storageBook()
	if err != nil {
		return Result{}, err
	}
	r, l, parents, err := s.measurementTarget(book, c.account, q)
	if err != nil {
		return Result{}, err
	}
	select {
	case s.reads <- struct{}{}:
		defer func() { <-s.reads }()
	default:
		return Result{}, refuse.Busy
	}
	m, err := r.Measure(ctx, parents)
	if err != nil || storage.Backend(r.Repo) == "s3" && m.Objects == 0 {
		return Result{}, storage.CapacityUnavailable
	}
	current, err := storageBook()
	if err != nil {
		return Result{}, err
	}
	if _, _, _, err = s.measurementTarget(current, c.account, q); err != nil {
		return Result{}, err
	}
	m.Checked = time.Now()
	m.AtLimit = l.Blocked(m)
	return Result{Capacity: &m}, nil
}
