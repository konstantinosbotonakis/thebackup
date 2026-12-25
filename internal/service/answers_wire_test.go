package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"thebackup/internal/refuse"
	"thebackup/internal/testkit"
)

func entryOf(t *testing.T, s *Service) http.Handler {
	t.Helper()
	entry, err := s.handler()
	testkit.Must(t, err)
	return entry
}

// answerAs answers one request of a Linux user.
func answerAs(t *testing.T, s *Service, uid uint32, w http.ResponseWriter, r *http.Request) {
	entryOf(t, s).ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), peerKey{}, uid)))
}

// sendTo sends what the page or the command line would.
func sendTo(t *testing.T, url, request, transport string) (*http.Response, error) {
	if len(request) > maxRequest {
		return nil, refuse.Invalid
	}
	panel := ""
	if transport != "" {
		panel = label("page")
	}
	req, err := message(t.Context(), []byte(request), panel)
	if err != nil {
		return nil, err
	}
	req.URL.Host = strings.TrimPrefix(url, "http://")
	return http.DefaultClient.Do(req)
}

// exchange is one request of the command line without a connection.
func exchange(t *testing.T, s *Service, uid uint32, request string) *httptest.ResponseRecorder {
	t.Helper()
	req, err := message(t.Context(), []byte(request), "")
	testkit.Must(t, err)
	rec := httptest.NewRecorder()
	answerAs(t, s, uid, rec, req)
	return rec
}
