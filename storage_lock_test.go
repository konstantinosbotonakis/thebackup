package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLockWindows(t *testing.T) {
	for _, test := range []struct {
		p       Retention
		minimum int
	}{
		{Retention{Last: 2, Daily: 7}, 9}, {Retention{Last: 2, Weekly: 3}, 26}, {Retention{Last: 2, Monthly: 1}, 38}, {Retention{Last: 2, Monthly: 2, Daily: 90}, 108},
	} {
		if test.p.validLock(test.minimum-1) || !test.p.validLock(test.minimum) || !test.p.validLock(0) {
			t.Fatal(test)
		}
	}
	if (Retention{}).validLock(-1) || (Retention{}).validLock(36501) {
		t.Fatal("invalid lock duration")
	}
	p := storagePolicy{Name: "cold", Mode: storageActive, LockDays: 7}
	if !p.valid("s3") || p.valid("sftp") || p.valid("local") {
		t.Fatal("wrong backend")
	}
	l := effectiveLimits([]storageRule{{storagePolicy: p}, {storagePolicy: storagePolicy{LockDays: 15}}})
	if l.LockDays != 15 {
		t.Fatal("parent protection weakened")
	}
	plan := BackupPlan{Name: "Locked", LockDays: 12, Scope: CaptureScope{Parts: []string{"account"}}}
	state, err := (State{}).changePlan(Request{Plan: &plan}, false)
	must(t, err)
	plan = state.Plans[0]
	plan.LockDays = 0
	if _, err = state.changePlan(Request{Plan: &plan, PlanID: plan.ID}, false); err != lockWindow {
		t.Fatal("downgrade accepted")
	}
	state.LockDays = 12
	if portable(state).LockDays != 12 || portable(state).Plans[0].LockDays != 12 {
		t.Fatal("lock policy lost")
	}
	for _, tag := range []string{"0", "-1", "36501", "13.5", "", "003", "abc"} {
		var pt Point
		if pt.readTags([]string{"account", "tb-lock:" + tag}) == nil {
			t.Fatal("invalid tag", tag)
		}
	}
	var pt Point
	must(t, pt.readTags([]string{"account", "tb-lock:19"}))
	if pt.LockDays != 19 || pt.readTags([]string{"tb-lock:19"}) == nil {
		t.Fatal("invalid tag handling")
	}
	if (Repository{}).requireProtection(t.Context()) != lockRequired {
		t.Fatal("unlocked destination accepted")
	}
}

func TestProtectedSetIntegrity(t *testing.T) {
	r := ftpTestRepo(t)
	r.Key = filepath.Join(r.Work, r.ID+".key")
	r.Repo = "s3:https://example.invalid/bucket/alice"
	r.RepositoryIDs = map[string]string{r.ID: token()}
	must(t, os.WriteFile(r.Key, []byte(token()+"\n"), 0600))
	id := token()
	now := time.Now().UTC()
	set := protectedSet{Schema: 1, Created: now, Until: now.Add(time.Hour), Points: []Point{{ID: id, Tree: token()}}, Bytes: 6, Entries: []lockEntry{
		{"config", "config-v", 1}, {"keys/" + token(), "keys-v", 2}, {"snapshots/" + id, "snapshot-v", 3},
	}}
	name := protectedPrefix + token()
	data, err := r.sealSet(name, &set)
	must(t, err)
	if bytes.Contains(data, []byte(id)) || bytes.Contains(data, []byte("config-v")) {
		t.Fatal("plaintext manifest")
	}
	opened, err := r.openSet(name, data)
	must(t, err)
	if reviewDigest(opened) != reviewDigest(set) {
		t.Fatal("set changed")
	}
	other := r
	other.Repo += "-b"
	if _, err = other.openSet(name, data); err != lockInvalid {
		t.Fatal("replayed to other prefix")
	}
	if _, err = r.openSet(name+"x", data); err != lockInvalid {
		t.Fatal("substituted set")
	}
	other = r
	other.RepositoryIDs = map[string]string{other.ID: token()}
	if _, err = other.openSet(name, data); err != lockInvalid {
		t.Fatal("replaced repository")
	}
	data[len(data)-1] ^= 1
	if _, err = r.openSet(name, data); err != lockInvalid {
		t.Fatal("modified manifest")
	}
	for _, path := range []string{"../config", "locks/" + token(), "data/zz/" + token(), "keys/" + id + "/hidden", protectedPrefix + id, "/etc/passwd"} {
		if repositoryObject(path) {
			t.Fatal(path)
		}
	}
	set.Entries[0].Version = "null"
	if set.valid() {
		t.Fatal("accepted unversioned data")
	}
	set.Entries[0].Version = "v1"
	set.Points[0].ID = token()
	if set.valid() {
		t.Fatal("accepted missing snapshot")
	}
}

func TestLockedVersionRefusal(t *testing.T) {
	var writes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "HEAD" && r.Method != "GET" {
			writes.Add(1)
		}
		w.Header().Set("X-Amz-Version-Id", "wrong")
		w.Header().Set("X-Amz-Object-Lock-Mode", "COMPLIANCE")
		w.Header().Set("X-Amz-Object-Lock-Retain-Until-Date", time.Now().Add(24*time.Hour).UTC().Format(time.RFC3339))
		w.Header().Set("Content-Length", "1")
		w.Write([]byte("x"))
	}))
	defer server.Close()
	repo := Repository{Account: Account{Repo: "s3:" + server.URL + "/bucket/test"}, Env: []string{"AWS_ACCESS_KEY_ID=" + token(), "AWS_SECRET_ACCESS_KEY=" + token()}}
	s, err := repo.openObjects()
	must(t, err)
	defer s.client.CloseIdleConnections()
	e := lockEntry{"config", "expected", 1}
	if _, err = s.pinned(t.Context(), e); err != lockInvalid {
		t.Fatal("provider ignored requested version")
	}
	if err = s.protect(t.Context(), &e, time.Now().Add(48*time.Hour)); err != lockUnverified || writes.Load() != 0 {
		t.Fatal("changed the wrong version")
	}
}

func TestLockIsolation(t *testing.T) {
	s := Service{}
	for _, uid := range []uint32{22, 33} {
		_, err := s.dispatch(t.Context(), Request{Action: "lockedSets", Account: "alice"}, uid)
		if err != denied {
			t.Fatal("non-admin lock access")
		}
	}
	j := Job{Action: "downloadArchive", Point: token(), LockSet: token(), State: "Queued"}
	other := j
	other.LockSet = ""
	if j.sameWork(other) {
		t.Fatal("live download and protected download conflated")
	}
	data, err := json.Marshal(setReference{ID: token(), entry: lockEntry{Key: "hidden-key", Version: "hidden-version"}})
	must(t, err)
	if strings.Contains(string(data), "hidden") {
		t.Fatal("raw S3 identifier leaked")
	}
	j = Job{Action: "backup", Stage: "replicate"}
	j.outcome(time.Now(), nil, errors.Join(incompleteCopy, lockUnverified))
	if j.State != "Partial" || !j.Unconfirmed {
		t.Fatal("unverified protection reported as success")
	}
	var ran atomic.Int32
	err = processEntries(t.Context(), make([]lockEntry, 128), 1, func(_ context.Context, _ *lockEntry) error {
		ran.Add(1)
		return lockInvalid
	})
	if err != lockInvalid || ran.Load() != 1 {
		t.Fatal("continued after failed version")
	}
}

func TestBucketLifecycle(t *testing.T) {
	for _, tc := range []struct {
		status           int
		reply            string
		checked, allowed bool
	}{
		{200, "<LifecycleConfiguration><Rule><Status>Disabled</Status></Rule></LifecycleConfiguration>", true, true},
		{200, "<LifecycleConfiguration><Rule><Status>Disabled</Status></Rule><Rule><Status>Enabled</Status></Rule></LifecycleConfiguration>", false, false},
		{200, "<Other/>", false, false},
		{404, "<Error><Code>NoSuchLifecycleConfiguration</Code></Error>", true, true},
		{404, "<Error><Code>NoSuchBucket</Code></Error>", false, false},
		{403, "<Error><Code>AccessDenied</Code></Error>", false, false},
		{501, "<Error><Code>NotImplemented</Code></Error>", false, true},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || !r.URL.Query().Has("lifecycle") || r.URL.Path != "/bucket" {
				t.Error("wrong request")
			}
			w.WriteHeader(tc.status)
			w.Write([]byte(tc.reply))
		}))
		repo := Repository{Account: Account{Repo: "s3:" + server.URL + "/bucket/test"}, Env: []string{"AWS_ACCESS_KEY_ID=" + token(), "AWS_SECRET_ACCESS_KEY=" + token()}}
		store, err := repo.openObjects()
		must(t, err)
		checked, err := store.lifecycle(t.Context())
		store.client.CloseIdleConnections()
		server.Close()
		if checked != tc.checked || (err == nil) != tc.allowed {
			t.Fatal(tc.status, checked, err)
		}
	}
}

func TestLockInventoryScale(t *testing.T) {
	if os.Getenv("TEST_PERFORMANCE") != "1" {
		t.Skip("set TEST_PERFORMANCE=1")
	}
	r := ftpTestRepo(t)
	r.Key = filepath.Join(r.Work, r.ID+".key")
	r.Repo = "s3:https://example.invalid/bucket/alice"
	r.RepositoryIDs = map[string]string{r.ID: token()}
	must(t, os.WriteFile(r.Key, []byte(token()+"\n"), 0600))
	id := token()
	now := time.Now().UTC()
	set := protectedSet{Schema: 1, Created: now, Until: now.Add(time.Hour), Points: []Point{{ID: id, Tree: token()}}, Bytes: 6, Entries: []lockEntry{{"config", "config-v", 1}}}
	for i := range 10000 {
		set.Entries = append(set.Entries, lockEntry{fmt.Sprintf("data/00/%064x", i), token(), 1 << 20})
		set.Bytes += 1 << 20
	}
	set.Entries = append(set.Entries, lockEntry{"keys/" + token(), "keys-v", 2}, lockEntry{"snapshots/" + id, "snapshot-v", 3})
	key := protectedPrefix + token()
	start := time.Now()
	data, err := r.sealSet(key, &set)
	must(t, err)
	elapsed := time.Since(start)
	index, err := r.openSet(key, data)
	must(t, err)
	if index.Bytes != set.Bytes || len(index.Entries) != 10003 {
		t.Fatal("incomplete set")
	}
	t.Logf("protected index for %d files: %d bytes, seal %v, open and verify %v", len(index.Entries), len(data), elapsed, time.Since(start)-elapsed)
}
