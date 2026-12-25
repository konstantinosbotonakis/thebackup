package storage

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"thebackup/internal/account"
)

// The provider sends the headers and then nothing more, as after a lost route.
func TestStalledObjectBody(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Amz-Version-Id", "v1")
		w.Header().Set("Content-Length", "1000")
		w.Write([]byte("start"))
		w.(http.Flusher).Flush()
		<-release
	}))
	defer server.Close()
	defer close(release)
	r := Repository{Account: account.Account{Repo: "s3:" + server.URL + "/bucket/alice"}, Env: []string{"AWS_ACCESS_KEY_ID=a", "AWS_SECRET_ACCESS_KEY=b"}}
	s, err := r.OpenObjects()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Client.CloseIdleConnections()
	objectIdle = 200 * time.Millisecond
	defer func() { objectIdle = 30 * time.Second }()
	// A job has a limit of 12 hours. This stands in for it.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	err = s.restoreObject(ctx, t.TempDir(), LockEntry{Key: "config", Version: "v1", Bytes: 1000})
	if err == nil || ctx.Err() != nil {
		t.Fatal("only the limit of the whole job ended the transfer")
	}
}
