package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestProtectedSetIntegrity(t *testing.T) {
	r := ftpTestRepo(t)
	r.Key = filepath.Join(r.Work, r.ID+".key")
	r.Repo = "s3:https://example.invalid/bucket/alice"
	r.RepositoryIDs = map[string]string{r.ID: system.Token()}
	testkit.Must(t, os.WriteFile(r.Key, []byte(system.Token()+"\n"), 0600))
	id := system.Token()
	now := time.Now().UTC()
	set := storage.ProtectedSet{Schema: 1, Created: now, Until: now.Add(time.Hour), Points: []storage.Point{{ID: id, Tree: system.Token()}}, Bytes: 6, Entries: []storage.LockEntry{
		{Key: "config", Version: "config-v", Bytes: 1}, {Key: "keys/" + system.Token(), Version: "keys-v", Bytes: 2}, {Key: "snapshots/" + id, Version: "snapshot-v", Bytes: 3},
	}}
	name := storage.ProtectedPrefix + system.Token()
	data, err := r.SealSet(name, &set)
	testkit.Must(t, err)
	if bytes.Contains(data, []byte(id)) || bytes.Contains(data, []byte("config-v")) {
		t.Fatal("plaintext manifest")
	}
	opened, err := r.OpenSet(name, data)
	testkit.Must(t, err)
	if system.ReviewDigest(opened) != system.ReviewDigest(set) {
		t.Fatal("set changed")
	}
	other := r
	other.Repo += "-b"
	if _, err = other.OpenSet(name, data); err != storage.LockInvalid {
		t.Fatal("replayed to other prefix")
	}
	if _, err = r.OpenSet(name+"x", data); err != storage.LockInvalid {
		t.Fatal("substituted set")
	}
	other = r
	other.RepositoryIDs = map[string]string{other.ID: system.Token()}
	if _, err = other.OpenSet(name, data); err != storage.LockInvalid {
		t.Fatal("replaced repository")
	}
	data[len(data)-1] ^= 1
	if _, err = r.OpenSet(name, data); err != storage.LockInvalid {
		t.Fatal("modified manifest")
	}
	for _, path := range []string{"../config", "locks/" + system.Token(), "data/zz/" + system.Token(), "keys/" + id + "/hidden", storage.ProtectedPrefix + id, "/etc/passwd"} {
		if storage.RepositoryObject(path) {
			t.Fatal(path)
		}
	}
	set.Entries[0].Version = "null"
	if set.Valid() {
		t.Fatal("accepted unversioned data")
	}
	set.Entries[0].Version = "v1"
	set.Points[0].ID = system.Token()
	if set.Valid() {
		t.Fatal("accepted missing snapshot")
	}
}

func TestLockIsolation(t *testing.T) {
	s := Service{}
	for _, uid := range []uint32{22, 33} {
		_, err := s.dispatch(t.Context(), Request{Action: "lockedSets", Account: "alice"}, uid)
		if err != refuse.Denied {
			t.Fatal("non-admin lock access")
		}
	}
	j := job.Job{Action: "downloadArchive", Point: system.Token(), LockSet: system.Token(), State: "Queued"}
	other := j
	other.LockSet = ""
	if sameWork(j, other) {
		t.Fatal("live download and protected download conflated")
	}
	data, err := json.Marshal(storage.SetReference{ID: system.Token(), Entry: storage.LockEntry{Key: "hidden-key", Version: "hidden-version"}})
	testkit.Must(t, err)
	if strings.Contains(string(data), "hidden") {
		t.Fatal("raw S3 identifier leaked")
	}
	j = job.Job{Action: "backup", Stage: "replicate"}
	outcome(&j, time.Now(), nil, errors.Join(storage.IncompleteCopy, storage.LockUnverified))
	if j.State != "Partial" || !j.Unconfirmed {
		t.Fatal("unverified protection reported as success")
	}
	var ran atomic.Int32
	err = storage.ProcessEntries(t.Context(), make([]storage.LockEntry, 128), 1, func(_ context.Context, _ *storage.LockEntry) error {
		ran.Add(1)
		return storage.LockInvalid
	})
	if err != storage.LockInvalid || ran.Load() != 1 {
		t.Fatal("continued after failed version")
	}
}

func TestLockInventoryScale(t *testing.T) {
	if os.Getenv("TEST_PERFORMANCE") != "1" {
		t.Skip("set TEST_PERFORMANCE=1")
	}
	r := ftpTestRepo(t)
	r.Key = filepath.Join(r.Work, r.ID+".key")
	r.Repo = "s3:https://example.invalid/bucket/alice"
	r.RepositoryIDs = map[string]string{r.ID: system.Token()}
	testkit.Must(t, os.WriteFile(r.Key, []byte(system.Token()+"\n"), 0600))
	id := system.Token()
	now := time.Now().UTC()
	set := storage.ProtectedSet{Schema: 1, Created: now, Until: now.Add(time.Hour), Points: []storage.Point{{ID: id, Tree: system.Token()}}, Bytes: 6, Entries: []storage.LockEntry{{Key: "config", Version: "config-v", Bytes: 1}}}
	for i := range 10000 {
		set.Entries = append(set.Entries, storage.LockEntry{Key: fmt.Sprintf("data/00/%064x", i), Version: system.Token(), Bytes: 1 << 20})
		set.Bytes += 1 << 20
	}
	set.Entries = append(set.Entries, storage.LockEntry{Key: "keys/" + system.Token(), Version: "keys-v", Bytes: 2}, storage.LockEntry{Key: "snapshots/" + id, Version: "snapshot-v", Bytes: 3})
	key := storage.ProtectedPrefix + system.Token()
	start := time.Now()
	data, err := r.SealSet(key, &set)
	testkit.Must(t, err)
	elapsed := time.Since(start)
	index, err := r.OpenSet(key, data)
	testkit.Must(t, err)
	if index.Bytes != set.Bytes || len(index.Entries) != 10003 {
		t.Fatal("incomplete set")
	}
	t.Logf("protected index for %d files: %d bytes, seal %v, open and verify %v", len(index.Entries), len(data), elapsed, time.Since(start)-elapsed)
}
