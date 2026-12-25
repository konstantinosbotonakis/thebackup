package job

import (
	"context"
	"math"
	"net/http"
	"time"

	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func ProtectCurrent(ctx context.Context, r storage.Repository, capture *Job) error {
	policy, err := r.ObjectLimits()
	if err != nil {
		return err
	}
	if policy.LockDays == 0 || policy.ReadOnly {
		return nil
	}
	if policy.Disabled {
		return storage.Paused
	}
	if r.ExpectedID() == "" || system.Private(r.Key, false) != nil {
		return storage.LockUnverified
	}
	s, err := r.OpenObjects()
	if err != nil {
		return storage.LockUnverified
	}
	defer s.Client.CloseIdleConnections()
	if _, err = s.Compliance(ctx); err != nil {
		return storage.LockUnverified
	}
	if r.VerifyIdentity(ctx) != nil {
		return storage.LockUnverified
	}
	points, err := r.ReadPoints(ctx, true)
	if err != nil {
		return storage.LockUnverified
	}
	// A previous set cannot stand in for the run that just completed.
	if capture != nil && !Published(points, *capture) {
		return storage.LockUnverified
	}
	if len(points) == 0 {
		return nil
	}
	// Re-used data packs, keys and indexes can predate today's snapshot.
	// A default on new uploads alone cannot cover them.
	now := time.Now().UTC().Truncate(time.Second)
	set := storage.ProtectedSet{Schema: 1, Created: now, Until: now.AddDate(0, 0, policy.LockDays), Points: points}
	// A later sync must honour each point's original promise, even after
	// a job has been removed. Shared packs get the longest remaining term.
	for _, p := range points {
		if p.LockDays == 0 {
			continue
		}
		if p.Time.IsZero() || p.Time.After(now.Add(5*time.Minute)) {
			return storage.LockUnverified
		}
		until := p.Time.UTC().AddDate(0, 0, p.LockDays).Truncate(time.Second).Add(time.Second)
		if until.After(set.Until) {
			set.Until = until
		}
	}
	err = s.Walk(ctx, func(key string, n uint64) error {
		if !storage.RepositoryObject(key) {
			return nil
		}
		if n == 0 || n > uint64(math.MaxInt64-set.Bytes) || len(set.Entries) >= storage.MaxSetObjects {
			return storage.LockUnverified
		}
		set.Entries = append(set.Entries, storage.LockEntry{Key: key, Bytes: int64(n)})
		set.Bytes += int64(n)
		return nil
	})
	if err != nil {
		return storage.LockUnverified
	}
	if err = storage.ProcessEntries(ctx, set.Entries, policy.Connections, func(ctx context.Context, e *storage.LockEntry) error { return s.Protect(ctx, e, set.Until) }); err != nil {
		return storage.LockUnverified
	}
	if r.Run(ctx, r.Work, nil, "check", "--no-lock", "--no-cache") != nil {
		return storage.LockUnverified
	}
	// Publish only after every version has been confirmed.
	key := storage.ProtectedPrefix + system.Token()
	data, err := r.SealSet(key, &set)
	if err != nil {
		return err
	}
	resp, err := s.Fetch(ctx, http.MethodPut, key, nil, data, http.Header{"Content-Type": {"application/octet-stream"}, "If-None-Match": {"*"}})
	if err != nil {
		return storage.LockUnverified
	}
	resp.Body.Close()
	entry := storage.LockEntry{Key: key, Version: resp.Header.Get("X-Amz-Version-Id"), Bytes: int64(len(data))}
	if !storage.HasVersion(entry.Version) || s.Protect(ctx, &entry, set.Until) != nil {
		return storage.LockUnverified
	}
	return nil
}
