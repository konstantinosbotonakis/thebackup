package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

// A set binds every required restic file to a specific S3 version. Keep it
// inside the repository prefix so the configuration vault and bucket alone
// suffice on a replacement host. It contains neither passwords nor keys.
const ProtectedPrefix = "thebackup/sets/"
const maxSetSize = 64 << 20
const MaxSetObjects = 250000

type ProtectedSet struct {
	Schema         int
	Created, Until time.Time
	Points         []Point
	Entries        []LockEntry
	Bytes          int64
}

func RepositoryObject(key string) bool {
	if key == "config" {
		return true
	}
	kind, name, ok := strings.Cut(key, "/")
	if !ok {
		return false
	}
	switch kind {
	case "index", "snapshots", "keys":
		return system.Digest.MatchString(name)
	case "data":
		dir, pack, ok := strings.Cut(name, "/")
		return ok && system.Digest.MatchString(pack) && dir == pack[:2]
	}
	return false
}

func (set *ProtectedSet) Valid() bool {
	if set.Schema != 1 || len(set.Entries) == 0 || len(set.Entries) > MaxSetObjects || len(set.Points) == 0 || set.Created.IsZero() || !set.Until.After(set.Created) {
		return false
	}
	var size int64
	var config, keys bool
	snapshots := map[string]bool{}
	last := ""
	for _, e := range set.Entries {
		if !RepositoryObject(e.Key) || e.Key <= last || !HasVersion(e.Version) || e.Bytes <= 0 || size > math.MaxInt64-e.Bytes {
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
		if !snapshots[p.ID] || !system.Digest.MatchString(p.Tree) {
			return false
		}
		delete(snapshots, p.ID)
		if p.Archive != nil {
			if !snapshots[p.Archive.Snapshot] || !system.Digest.MatchString(p.Archive.Tree) {
				return false
			}
			delete(snapshots, p.Archive.Snapshot)
		}
	}
	return config && keys && size == set.Bytes
}

func (r Repository) setBinding(key string) []byte {
	return []byte(system.ReviewDigest([]string{r.ID, r.ExpectedID(), r.Repo, key}))
}
func (r Repository) SealSet(key string, set *ProtectedSet) ([]byte, error) {
	if !set.Valid() {
		return nil, LockUnverified
	}
	aead, err := r.privateCipher("s3-set")
	if err != nil {
		return nil, LockUnverified
	}
	raw, err := json.Marshal(set)
	if err != nil {
		return nil, LockUnverified
	}
	defer clear(raw)
	if len(raw)+aead.Overhead() > maxSetSize {
		return nil, LockUnverified
	}
	return aead.Seal(nil, nil, raw, r.setBinding(key)), nil
}
func (r Repository) OpenSet(key string, data []byte) (ProtectedSet, error) {
	aead, err := r.privateCipher("s3-set")
	if err != nil || len(data) > maxSetSize {
		return ProtectedSet{}, LockInvalid
	}
	raw, err := aead.Open(nil, nil, data, r.setBinding(key))
	if err != nil {
		return ProtectedSet{}, LockInvalid
	}
	defer clear(raw)
	var set ProtectedSet
	if system.ReadJSON(bytes.NewReader(raw), &set) != nil || !set.Valid() {
		return ProtectedSet{}, LockInvalid
	}
	return set, nil
}

func (r Repository) ObjectLimits() (Limits, error) {
	if Backend(r.Repo) != "s3" || filepath.Dir(r.Key) != system.ConfigDir {
		return Limits{}, nil
	}
	rules, err := ConfiguredStorage(system.ConfigDir)
	if err != nil {
		return Limits{}, refuse.StorageUnknown
	}
	return EffectiveLimits(MatchesStorage(rules, r.Repo)), nil
}

// Limit the number of simultaneous version requests and stop all workers
// after the first error. Every worker owns a disjoint range of entries.
func ProcessEntries(ctx context.Context, entries []LockEntry, connections int, apply func(context.Context, *LockEntry) error) error {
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

func (r Repository) RequireProtection(ctx context.Context) error {
	stores := []Repository{r}
	for _, copy := range r.Copies {
		stores = append(stores, r.Secondary(copy))
	}
	for _, dst := range stores {
		l, err := dst.ObjectLimits()
		if err != nil {
			return err
		}
		if l.LockDays == 0 || l.Disabled || l.ReadOnly || dst.ExpectedID() == "" {
			continue
		}
		if _, err = dst.checkCompliance(ctx); err == nil {
			return nil
		}
	}
	return LockRequired
}
