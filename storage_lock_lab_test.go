package main

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// All writes made by this fixture are confined to the synthetic loopback
// gateway started by tests/object-lock.sh. No external bucket is accepted.
func labStore(t *testing.T, bucket string) *objectStore {
	t.Helper()
	if os.Getenv("TEST_LOCK_LAB") != "1" {
		t.Skip("requires isolated S3 lock lab")
	}
	if _, err := os.Stat("/.dockerenv"); err != nil || os.Getenv("ROOT_SECRET_KEY") == "" {
		t.Fatal("missing lab")
	}
	r := Repository{Account: Account{Repo: "s3:http://127.0.0.1:19011/" + bucket + "/accounts"}, Env: []string{"AWS_ACCESS_KEY_ID=" + os.Getenv("ROOT_ACCESS_KEY"), "AWS_SECRET_ACCESS_KEY=" + os.Getenv("ROOT_SECRET_KEY")}}
	s, err := r.openObjects()
	must(t, err)
	t.Cleanup(s.client.CloseIdleConnections)
	return s
}

func labRequest(t *testing.T, s *objectStore, method, key string, q url.Values, body []byte, headers http.Header, status int) http.Header {
	t.Helper()
	resp, err := s.request(t.Context(), method, key, q, body, headers)
	must(t, err)
	defer resp.Body.Close()
	if resp.StatusCode != status {
		t.Fatalf("%s %s: got %d expected %d", method, key, resp.StatusCode, status)
	}
	return resp.Header
}

func labSetDefault(t *testing.T, s *objectStore, mode string) {
	body := []byte(`<ObjectLockConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><ObjectLockEnabled>Enabled</ObjectLockEnabled><Rule><DefaultRetention><Mode>` + mode + `</Mode><Days>1</Days></DefaultRetention></Rule></ObjectLockConfiguration>`)
	labRequest(t, s, "PUT", "", url.Values{"object-lock": {""}}, body, http.Header{"Content-Type": {"application/xml"}}, 200)
}
func TestLockedProvider(t *testing.T) {
	s := labStore(t, "protected")
	labRequest(t, s, "PUT", "", nil, nil, http.Header{"X-Amz-Bucket-Object-Lock-Enabled": {"true"}}, 200)
	if _, err := s.compliance(t.Context()); err != lockRequired {
		t.Fatal("missing default accepted")
	}
	labSetDefault(t, s, "GOVERNANCE")
	if _, err := s.compliance(t.Context()); err != lockRequired {
		t.Fatal("governance accepted")
	}
	labSetDefault(t, s, "COMPLIANCE")
	st, err := s.compliance(t.Context())
	must(t, err)
	if st.Days != 1 {
		t.Fatal(st)
	}
	data := []byte("synthetic")
	h := labRequest(t, s, "PUT", "sample", nil, data, nil, 200)
	e := lockEntry{Key: "sample", Bytes: int64(len(data))}
	version, expiry, err := s.retention(t.Context(), e)
	must(t, err)
	if expiry.Before(time.Now()) || version != h.Get("X-Amz-Version-Id") {
		t.Fatal("no default")
	}
	until := time.Now().UTC().Truncate(time.Second).Add(72 * time.Hour)
	must(t, s.protect(t.Context(), &e, until))
	if e.Version != version {
		t.Fatal("version mismatch")
	}
	must(t, s.protect(t.Context(), &e, until.Add(-24*time.Hour)))
	_, actual, err := s.retention(t.Context(), e)
	must(t, err)
	if actual.Before(until) {
		t.Fatal("retention shortened")
	}
	labRequest(t, s, "DELETE", "sample", versionQuery(version), nil, nil, 403)
	resp, err := s.fetch(context.Background(), "GET", "sample", versionQuery(version), nil, nil)
	must(t, err)
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	must(t, err)
	if string(got) != string(data) {
		t.Fatal("content changed")
	}
	t.Log("PASS: compliance enforced by gateway, extended exact version, refused permanent delete and verified payload")
}

// Hide the current repository and its set index only in this disposable
// bucket. Leave the protected versions in place for recovery.
func TestHiddenVersions(t *testing.T) {
	s := labStore(t, "protected")
	s.prefix += "alice/"
	var hidden []string
	must(t, s.walk(t.Context(), func(key string, n uint64) error {
		if strings.HasPrefix(key, protectedPrefix) || strings.HasPrefix(key, "snapshots/") {
			hidden = append(hidden, key)
		}
		if repositoryObject(key) || strings.HasPrefix(key, protectedPrefix) {
			_, until, err := s.retention(t.Context(), lockEntry{Key: key, Bytes: int64(n)})
			if err != nil || time.Until(until) < 71*time.Hour {
				t.Fatal("missing or too short", err)
			}
		}
		return nil
	}))
	if len(hidden) != 6 {
		t.Fatal("no recovery set")
	}
	labRequest(t, s, "PUT", "config", nil, []byte("synthetic replacement"), nil, 200)
	for _, key := range hidden {
		h := labRequest(t, s, "DELETE", key, nil, nil, nil, 204)
		if h.Get("X-Amz-Delete-Marker") != "true" {
			t.Fatal("no delete marker")
		}
	}
	t.Log("PASS: verified all dependency lock times, hid current set and snapshot and replaced only the latest config")
}

func TestLabGovernance(t *testing.T) { labSetDefault(t, labStore(t, "protected"), "GOVERNANCE") }
func TestLabCompliance(t *testing.T) { labSetDefault(t, labStore(t, "protected"), "COMPLIANCE") }

func TestAbsentProtectedCapture(t *testing.T) {
	if os.Getenv("TEST_LOCK_LAB") != "1" {
		t.Skip("requires isolated S3 lock lab")
	}
	if _, err := os.Stat("/.dockerenv"); err != nil {
		t.Fatal("requires container")
	}
	a, err := loadAccount("alice")
	must(t, err)
	r, err := repository(a)
	must(t, err)
	if r.Repo != "s3:http://127.0.0.1:19011/protected/accounts/alice" {
		t.Fatal("requires the disposable fixture")
	}
	if err = r.protectCurrent(t.Context(), &Job{ID: token(), Action: "backup"}); err != lockUnverified {
		t.Fatalf("missing capture: %v", err)
	}
	report, err := r.protectedHistory(t.Context(), "")
	must(t, err)
	if len(report.Sets) != 1 {
		t.Fatal("published a set for the wrong capture")
	}
	t.Log("PASS: missing run receipt prevented publication of a misleading recovery set")
}
