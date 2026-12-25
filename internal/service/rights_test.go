package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// A long look into a backup must not outlive the right to it. Runs with the
// Linux users of the answer lab.
func TestRightsDuringRequest(t *testing.T) {
	if os.Getenv("TEST_ANSWERS") == "" {
		t.Skip("requires a disposable container")
	}
	if _, err := os.Stat("/.dockerenv"); err != nil || os.Geteuid() != 0 {
		t.Fatal("not a disposable container")
	}
	lab := newAnswerLab(t)
	s := lab.server
	entry := entryOf(t, s)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uid := lab.ids[r.Header.Get("X-Test-User")].UID
		entry.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), peerKey{}, uid)))
	}))
	defer server.Close()
	ask := func(user, request, session string) (int, string) {
		req, err := message(t.Context(), []byte(request), "")
		testkit.Must(t, err)
		req.URL.Host = strings.TrimPrefix(server.URL, "http://")
		req.Header.Set("X-Test-User", user)
		if session != "" {
			req.Header.Set(sessionHeader, session)
		}
		resp, err := http.DefaultClient.Do(req)
		testkit.Must(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		testkit.Must(t, err)
		return resp.StatusCode, string(body)
	}
	browse := `{"Action":"browse","Account":"alice","ID":"` + label("point") + `","Path":"homedir"}`
	alice := func() *Tenant { return s.registry()["alice"] }
	changed := func(edit func(*account.Account)) {
		a := alice().storageRepo().Account
		edit(&a)
		alice().storage.Store(&a)
	}
	owner := func(text string) {
		testkit.Must(t, os.WriteFile("/var/cpanel/users/alice", []byte(text), 0600))
	}
	const usual = "STARTDATE=123\nOWNER=partner\nDNS=example.test\n"
	for _, c := range []struct {
		what, user, mode string
		during           func()
		want             int
	}{
		{"nothing changes", "partner", "open", func() {}, 200},
		{"nothing changes", "alice", "open", func() {}, 200},
		{"permission taken away", "partner", "open", func() {
			changed(func(a *account.Account) {
				a.ResellerRules, a.ResellerVersion = account.ResellerRules{"browse": "deny"}, system.Token()
			})
		}, 403},
		{"reseller removed", "partner", "open", func() { changed(func(a *account.Account) { a.Reseller = nil }) }, 403},
		{"defaults changed", "partner", "open", func() {
			p := s.resellers.snapshot()
			p.Revision = system.Token()
			s.resellers.current.Store(&p)
		}, 403},
		{"moved to another reseller", "partner", "open", func() { owner(strings.Replace(usual, "partner", "bob", 1)) }, 403},
		{"account created again", "alice", "open", func() { owner(strings.Replace(usual, "123", "456", 1)) }, 403},
		{"account removed", "alice", "open", func() {
			s.registryMu.Lock()
			defer s.registryMu.Unlock()
			s.tenants = map[string]*Tenant{"bob": s.tenants["bob"]}
		}, 403},
		{"account replaced", "alice", "open", func() {
			s.registryMu.Lock()
			defer s.registryMu.Unlock()
			s.tenants = map[string]*Tenant{"alice": {repo: s.tenants["alice"].repo, browsing: make(chan struct{}, 1)}}
		}, 403},
		{"session closed", "alice", "two-step", func() { s.factors.mu.Lock(); s.factors.revoke("alice"); s.factors.mu.Unlock() }, 403},
	} {
		owner(usual)
		lab.prepare(t, c.mode)
		session := ""
		if c.mode == "two-step" {
			s.factors.mu.Lock()
			session, _ = s.factors.issueSession(lab.ids["alice"], "cli", time.Now())
			s.factors.mu.Unlock()
		}
		os.Remove("/tmp/reading")
		testkit.Must(t, os.WriteFile("/tmp/hold", nil, 0600))
		var status int
		var body string
		var wg sync.WaitGroup
		wg.Go(func() { status, body = ask(c.user, browse, session) })
		for range 500 {
			if _, err := os.Stat("/tmp/reading"); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		reads := s.reads
		c.during()
		testkit.Must(t, os.Remove("/tmp/hold"))
		wg.Wait()
		if status != c.want || status != 200 && strings.Contains(body, "homedir") || status == 200 && !strings.Contains(body, `"/homedir/site"`) {
			t.Errorf("%s for %s: %d %s", c.what, c.user, status, body)
		}
		if len(reads) != 0 || len(s.readers.guests) != 0 {
			t.Errorf("%s for %s: a place is still taken", c.what, c.user)
		}
	}
	owner(usual)

	// Many requests at once: one look per account, the others hear that it is
	// busy, and nobody sees another account.
	lab.prepare(t, "open")
	var mu sync.Mutex
	answers := map[string]int{}
	var wg sync.WaitGroup
	for i := range 120 {
		wg.Go(func() {
			user := []string{"alice", "partner", "bob", "root"}[i%4]
			status, body := ask(user, browse, "")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case user == "bob" && status != 403, status == 200 && !strings.Contains(body, `"/homedir/site"`), status != 200 && status != 403 && status != 409:
				t.Errorf("%s: %d %s", user, status, body)
			}
			answers[http.StatusText(status)]++
		})
	}
	wg.Wait()
	if answers["OK"] == 0 || answers["Forbidden"] != 30 || len(s.reads) != 0 || len(alice().browsing) != 0 || len(s.readers.guests) != 0 {
		t.Error("parallel requests", answers)
	}
}
