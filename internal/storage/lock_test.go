package storage

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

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
	repo := Repository{Account: account.Account{Repo: "s3:" + server.URL + "/bucket/test"}, Env: []string{"AWS_ACCESS_KEY_ID=" + system.Token(), "AWS_SECRET_ACCESS_KEY=" + system.Token()}}
	s, err := repo.OpenObjects()
	testkit.Must(t, err)
	defer s.Client.CloseIdleConnections()
	e := LockEntry{"config", "expected", 1}
	if _, err = s.pinned(t.Context(), e); err != LockInvalid {
		t.Fatal("provider ignored requested version")
	}
	if err = s.Protect(t.Context(), &e, time.Now().Add(48*time.Hour)); err != LockUnverified || writes.Load() != 0 {
		t.Fatal("changed the wrong version")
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
		repo := Repository{Account: account.Account{Repo: "s3:" + server.URL + "/bucket/test"}, Env: []string{"AWS_ACCESS_KEY_ID=" + system.Token(), "AWS_SECRET_ACCESS_KEY=" + system.Token()}}
		store, err := repo.OpenObjects()
		testkit.Must(t, err)
		checked, err := store.lifecycle(t.Context())
		store.Client.CloseIdleConnections()
		server.Close()
		if checked != tc.checked || (err == nil) != tc.allowed {
			t.Fatal(tc.status, checked, err)
		}
	}
}
