package service

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"thebackup/internal/refuse"
)

func answerAs(s *Service, uid uint32, w http.ResponseWriter, r *http.Request) {
	s.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), peerKey{}, uid)))
}

// sendTo sends what the page or the command line would.
func sendTo(t *testing.T, url, request, transport string) (*http.Response, error) {
	if len(request) > 16384 {
		return nil, refuse.Invalid
	}
	req, err := http.NewRequestWithContext(t.Context(), "POST", url+"/", strings.NewReader(request))
	if err != nil {
		return nil, err
	}
	if transport != "" {
		req.Header.Set("X-TheBackup-Panel", label("page"))
	}
	return http.DefaultClient.Do(req)
}
