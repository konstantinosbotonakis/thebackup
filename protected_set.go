package main

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// A set binds every required restic file to a specific S3 version. Keep it
// inside the repository prefix so the configuration vault and bucket alone
// suffice on a replacement host. It contains neither passwords nor keys.
const protectedPrefix = "thebackup/sets/"
const maxSetSize = 64 << 20
const maxSetObjects = 250000

type protectedSet struct {
	Schema         int
	Created, Until time.Time
	Points         []Point
	Entries        []lockEntry
	Bytes          int64
}

func repositoryObject(key string) bool {
	if key == "config" {
		return true
	}
	kind, name, ok := strings.Cut(key, "/")
	if !ok {
		return false
	}
	switch kind {
	case "index", "snapshots", "keys":
		return digest.MatchString(name)
	case "data":
		dir, pack, ok := strings.Cut(name, "/")
		return ok && digest.MatchString(pack) && dir == pack[:2]
	}
	return false
}

func (set *protectedSet) valid() bool {
	if set.Schema != 1 || len(set.Entries) == 0 || len(set.Entries) > maxSetObjects || len(set.Points) == 0 || set.Created.IsZero() || !set.Until.After(set.Created) {
		return false
	}
	var size int64
	var config, keys bool
	snapshots := map[string]bool{}
	last := ""
	for _, e := range set.Entries {
		if !repositoryObject(e.Key) || e.Key <= last || !hasVersion(e.Version) || e.Bytes <= 0 || size > math.MaxInt64-e.Bytes {
			return false
		}
		size += e.Bytes
		last = e.Key
		config = config || e.Key == "config"
		keys = keys || strings.HasPrefix(e.Key, "keys/")
		if id, ok := strings.CutPrefix(e.Key, "snapshots/"); ok {
			snapshots[id] = true
		}
	}
	for _, p := range set.Points {
		if !snapshots[p.ID] || !digest.MatchString(p.Tree) {
			return false
		}
		delete(snapshots, p.ID)
		if p.Archive != nil {
			if !snapshots[p.Archive.Snapshot] || !digest.MatchString(p.Archive.Tree) {
				return false
			}
			delete(snapshots, p.Archive.Snapshot)
		}
	}
	return config && keys && size == set.Bytes
}

func (r Repository) setBinding(key string) []byte {
	return []byte(reviewDigest([]string{r.ID, r.expectedID(), r.Repo, key}))
}
func (r Repository) sealSet(key string, set *protectedSet) ([]byte, error) {
	if !set.valid() {
		return nil, lockUnverified
	}
	aead, err := r.privateCipher("s3-set")
	if err != nil {
		return nil, lockUnverified
	}
	raw, err := json.Marshal(set)
	if err != nil {
		return nil, lockUnverified
	}
	defer clear(raw)
	if len(raw)+aead.Overhead() > maxSetSize {
		return nil, lockUnverified
	}
	return aead.Seal(nil, nil, raw, r.setBinding(key)), nil
}
func (r Repository) openSet(key string, data []byte) (protectedSet, error) {
	aead, err := r.privateCipher("s3-set")
	if err != nil || len(data) > maxSetSize {
		return protectedSet{}, lockInvalid
	}
	raw, err := aead.Open(nil, nil, data, r.setBinding(key))
	if err != nil {
		return protectedSet{}, lockInvalid
	}
	defer clear(raw)
	var set protectedSet
	if readJSON(bytes.NewReader(raw), &set) != nil || !set.valid() {
		return protectedSet{}, lockInvalid
	}
	return set, nil
}

func (r Repository) objectLimits() (storageLimits, error) {
	if backend(r.Repo) != "s3" || filepath.Dir(r.Key) != configDir {
		return storageLimits{}, nil
	}
	rules, err := configuredStorage(configDir)
	if err != nil {
		return storageLimits{}, storageUnknown
	}
	return effectiveLimits(matchesStorage(rules, r.Repo)), nil
}

// Limit the number of simultaneous version requests and stop all workers
// after the first error. Every worker owns a disjoint range of entries.
func processEntries(ctx context.Context, entries []lockEntry, connections int, apply func(context.Context, *lockEntry) error) error {
	workers := min(4, len(entries))
	if connections > 0 {
		workers = min(workers, connections)
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var wg sync.WaitGroup
	for start := range workers {
		wg.Go(func() {
			for i := start; i < len(entries) && ctx.Err() == nil; i += workers {
				if err := apply(ctx, &entries[i]); err != nil {
					stop(err)
					return
				}
			}
		})
	}
	wg.Wait()
	return context.Cause(ctx)
}

func (r Repository) requireProtection(ctx context.Context) error {
	stores := []Repository{r}
	for _, copy := range r.Copies {
		stores = append(stores, r.secondary(copy))
	}
	for _, dst := range stores {
		l, err := dst.objectLimits()
		if err != nil {
			return err
		}
		if l.LockDays == 0 || l.Disabled || l.ReadOnly || dst.expectedID() == "" {
			continue
		}
		if _, err = dst.checkCompliance(ctx); err == nil {
			return nil
		}
	}
	return lockRequired
}

func (r Repository) protectCurrent(ctx context.Context, capture *Job) error {
	policy, err := r.objectLimits()
	if err != nil {
		return err
	}
	if policy.LockDays == 0 || policy.ReadOnly {
		return nil
	}
	if policy.Disabled {
		return storagePaused
	}
	if r.expectedID() == "" || private(r.Key, false) != nil {
		return lockUnverified
	}
	s, err := r.openObjects()
	if err != nil {
		return lockUnverified
	}
	defer s.client.CloseIdleConnections()
	if _, err = s.compliance(ctx); err != nil {
		return lockUnverified
	}
	if r.verifyIdentity(ctx) != nil {
		return lockUnverified
	}
	points, err := r.readPoints(ctx, true)
	if err != nil {
		return lockUnverified
	}
	// A previous set cannot stand in for the run that just completed.
	if capture != nil && !published(points, *capture) {
		return lockUnverified
	}
	if len(points) == 0 {
		return nil
	}
	// Re-used data packs, keys and indexes can predate today's snapshot.
	// A default on new uploads alone cannot cover them.
	now := time.Now().UTC().Truncate(time.Second)
	set := protectedSet{Schema: 1, Created: now, Until: now.AddDate(0, 0, policy.LockDays), Points: points}
	// A later sync must honour each point's original promise, even after
	// a job has been removed. Shared packs get the longest remaining term.
	for _, p := range points {
		if p.LockDays == 0 {
			continue
		}
		if p.Time.IsZero() || p.Time.After(now.Add(5*time.Minute)) {
			return lockUnverified
		}
		until := p.Time.UTC().AddDate(0, 0, p.LockDays).Truncate(time.Second).Add(time.Second)
		if until.After(set.Until) {
			set.Until = until
		}
	}
	err = s.walk(ctx, func(key string, n uint64) error {
		if !repositoryObject(key) {
			return nil
		}
		if n == 0 || n > uint64(math.MaxInt64-set.Bytes) || len(set.Entries) >= maxSetObjects {
			return lockUnverified
		}
		set.Entries = append(set.Entries, lockEntry{Key: key, Bytes: int64(n)})
		set.Bytes += int64(n)
		return nil
	})
	if err != nil {
		return lockUnverified
	}
	if err = processEntries(ctx, set.Entries, policy.Connections, func(ctx context.Context, e *lockEntry) error { return s.protect(ctx, e, set.Until) }); err != nil {
		return lockUnverified
	}
	if r.run(ctx, r.Work, nil, "check", "--no-lock", "--no-cache") != nil {
		return lockUnverified
	}
	// Publish only after every version has been confirmed.
	key := protectedPrefix + token()
	data, err := r.sealSet(key, &set)
	if err != nil {
		return err
	}
	resp, err := s.fetch(ctx, http.MethodPut, key, nil, data, http.Header{"Content-Type": {"application/octet-stream"}, "If-None-Match": {"*"}})
	if err != nil {
		return lockUnverified
	}
	resp.Body.Close()
	entry := lockEntry{key, resp.Header.Get("X-Amz-Version-Id"), int64(len(data))}
	if !hasVersion(entry.Version) || s.protect(ctx, &entry, set.Until) != nil {
		return lockUnverified
	}
	return nil
}
