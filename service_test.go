package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPolicyQueueAndRestart(t *testing.T) {
	r := Repository{Work: t.TempDir()}
	tenant, err := openTenant(r)
	must(t, err)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	req := func(q Request, uid uint32) error { return tenant.request(q, uid, "Account", now) }
	for _, q := range []Request{{Action: "policy"}, {Action: "scheduled"}, {Action: "compact"}, {Action: "check"}, {Action: "index"}, {Action: "annotate"}, {Action: "backup"}, {Action: "unknown"}, {Action: "copy", Path: "homedir", ID: token()}} {
		if req(q, 22) == nil {
			t.Fatalf("allowed %s", q.Action)
		}
	}
	for _, q := range []Request{{Action: "policy", Schedule: "24:01"}, {Action: "policy", Retention: Retention{Last: 1}}, {Action: "policy", Retention: Retention{Last: 2, Monthly: -1}}} {
		if req(q, 0) == nil {
			t.Fatal("invalid policy")
		}
	}
	must(t, req(Request{Action: "policy", Schedule: "01:30", OnDemand: true}, 0))
	tick := Request{Action: "scheduled"}
	must(t, req(tick, 0))
	if tenant.view().active() {
		t.Fatal("early backup")
	}
	now = now.Add(90 * time.Minute)
	must(t, req(tick, 0))
	first := tenant.view().Jobs[0]
	if first.State != "Queued" {
		t.Fatal("missed backup")
	}
	if req(Request{Action: "backup"}, 0) != busy {
		t.Fatal("duplicate job")
	}
	if req(Request{Action: "cancel", ID: first.ID}, 11) != denied {
		t.Fatal("foreign cancellation")
	}
	must(t, req(Request{Action: "cancel", ID: first.ID}, 0))
	must(t, req(tick, 0))
	if tenant.view().active() {
		t.Fatal("duplicate scheduled backup")
	}
	must(t, req(Request{Action: "backup"}, 22))
	state := tenant.view()
	state.Jobs[0].State = "Running"
	must(t, tenant.save(state))
	tenant, err = openTenant(r)
	must(t, err)
	if tenant.view().Jobs[0].State != "Interrupted" {
		t.Fatal("interrupted job replayed")
	}
	if req(Request{Action: "backup"}, 22) != rateLimit {
		t.Fatal("rate limit lost on restart")
	}
	now = now.Add(24 * time.Hour)
	must(t, req(tick, 0))
	if !tenant.view().active() {
		t.Fatal("next day not scheduled")
	}
}

func TestQueueRace(t *testing.T) {
	tenant, err := openTenant(Repository{Work: t.TempDir()})
	must(t, err)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Go(func() { tenant.request(Request{Action: "backup"}, 0, "Administrator", time.Now()); _ = tenant.view() })
	}
	wg.Wait()
	if len(tenant.view().Jobs) != 1 {
		t.Fatal("multiple jobs accepted")
	}
}

func TestRetentionWindows(t *testing.T) {
	var points []Point
	for _, date := range []string{"2026-01-03", "2026-01-03", "2026-01-02", "2026-01-01", "2025-12-31", "2025-12-28", "2025-12-27"} {
		ts, err := time.Parse(time.DateOnly, date)
		must(t, err)
		points = append(points, Point{ID: token(), Time: ts})
	}
	p := Retention{Last: 2, Daily: 2, Weekly: 2, Monthly: 2}
	ids := p.expired(points, map[string]Annotation{points[6].ID: {Pinned: true}})
	if len(ids) != 1 || ids[0] != points[3].ID {
		t.Fatal("wrong daily, ISO week or monthly boundary", ids)
	}
	if len((Retention{}).expired(points, nil)) != 0 {
		t.Fatal("zero policy deleted data")
	}
}

func TestDownloadExpiry(t *testing.T) {
	r := Repository{Work: t.TempDir()}
	tenant, err := openTenant(r)
	must(t, err)
	now := time.Now()
	id := token()
	tenant.state.Jobs = []Job{{ID: id, Action: "download", UID: 22, Finished: now, State: "Completed"}}
	file := filepath.Join(r.Work, "download-"+id)
	must(t, os.WriteFile(file, []byte("sample"), 0600))
	if _, _, err := tenant.download(id, 23, now); err == nil {
		t.Fatal("another user fetched file")
	}
	if _, _, err := tenant.download(id, 22, now.Add(lifetime)); err == nil {
		t.Fatal("expired file accessible")
	}
	tenant.expire(now.Add(lifetime + time.Minute))
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("expired file remains")
	}
}

func TestPanelBoundary(t *testing.T) {
	for _, origin := range []string{"", "null", "http://panel", "https://other", "https://panel.example", "https://wrong@panel"} {
		r := httptest.NewRequest("POST", "https://panel/", strings.NewReader("{}"))
		r.Header.Set("Origin", origin)
		rr := httptest.NewRecorder()
		panel(rr, r)
		if rr.Code != 403 {
			t.Fatalf("allowed %q", origin)
		}
	}
	w := httptest.NewRecorder()
	panel(w, httptest.NewRequest("GET", "https://panel/", nil))
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'nonce-") || strings.Contains(w.Body.String(), "@nonce") {
		t.Fatal("missing CSP")
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("page could be cached")
	}
	s := Service{}
	for _, payload := range []string{`{"Action":"list","UID":0}`, `{"Action":"list"}{}`, strings.Repeat("x", 17000)} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(payload))
		r = r.WithContext(context.WithValue(r.Context(), peerKey{}, uint32(0)))
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("invalid input accepted: %d", w.Code)
		}
	}
}

func TestOverviewRedaction(t *testing.T) {
	r := Repository{Account: Account{Identity: Identity{Name: "sample"}, Repo: "sftp:private-endpoint:/private", ID: token()}, Key: "private.key"}
	s := Service{tenants: map[string]*Tenant{"sample": {repo: r}}}
	v, err := s.dispatch(t.Context(), Request{Action: "list"}, 0)
	must(t, err)
	b, err := json.Marshal(v)
	must(t, err)
	if strings.Contains(string(b), "private") || strings.Contains(string(b), r.ID) {
		t.Fatal("configuration leaked")
	}
}

func TestDiskReserveAndOutputLimit(t *testing.T) {
	if fits(1<<29, 3<<30, 0) || fits(3<<30, 100<<30, 1) || fits(2<<30, 3<<30, 2<<30) || !fits(3<<30, 8<<30, 1<<30) {
		t.Fatal("unsafe staging reserve")
	}
	var b bounded
	if _, err := b.ReadFrom(strings.NewReader(strings.Repeat("x", 33<<20))); err != tooLarge {
		t.Fatal("unbounded output")
	}
}

func BenchmarkCatalogue(b *testing.B) {
	svc := Service{tenants: map[string]*Tenant{}}
	for i := range 100 {
		name := fmt.Sprintf("user%d", i)
		svc.tenants[name] = &Tenant{repo: Repository{Account: Account{Identity: Identity{Name: name}, Repo: "sftp:mock:/repo"}}, state: State{Points: make([]Point, 50)}}
	}
	b.ReportAllocs()
	for b.Loop() {
		result, err := svc.dispatch(b.Context(), Request{Action: "list"}, 0)
		if err != nil || len(result.Accounts) != 100 {
			b.Fatal("incomplete catalogue")
		}
		if _, err = json.Marshal(result); err != nil {
			b.Fatal(err)
		}
	}
}

func TestInterruptedWorkspace(t *testing.T) {
	r := Repository{Work: t.TempDir()}
	for _, name := range []string{"capture-1726", "export-298", "recovery-1234", "capture-custom", "download-" + token()} {
		must(t, os.Mkdir(filepath.Join(r.Work, name), 0700))
	}
	_, err := openTenant(r)
	must(t, err)
	files, err := os.ReadDir(r.Work)
	must(t, err)
	if len(files) != 3 {
		t.Fatal("unexpected cleanup scope")
	}
	for _, f := range files {
		if transient.MatchString(f.Name()) {
			t.Fatal("leftover transient data")
		}
	}
}

func TestBatchAccess(t *testing.T) {
	s := Service{tenants: map[string]*Tenant{}, wake: make(chan struct{}, 1)}
	for _, name := range []string{"alice", "bob"} {
		tenant, err := openTenant(Repository{Work: t.TempDir()})
		must(t, err)
		s.tenants[name] = tenant
	}
	for _, targets := range [][]string{{}, {"alice", "bob", "missing"}, {"alice", "alice"}} {
		_, err := s.dispatch(t.Context(), Request{Action: "batchBackup", Targets: targets}, 0)
		if err != invalid || s.tenants["alice"].view().active() {
			t.Fatal("partially admitted malformed batch")
		}
	}
	q := Request{Action: "batchCheck", Targets: []string{"alice", "bob"}}
	if _, err := s.dispatch(t.Context(), q, 12); err != denied {
		t.Fatal("unprivileged batch")
	}
	must(t, s.tenants["bob"].request(Request{Action: "backup"}, 0, "Administrator", time.Now()))
	res, err := s.dispatch(t.Context(), q, 0)
	must(t, err)
	if len(res.Batch) != 2 || !res.Batch[0].Queued || res.Batch[1].Queued || s.tenants["alice"].view().Jobs[0].Action != "check" {
		t.Fatal(res.Batch)
	}
}

func TestNotificationRecipients(t *testing.T) {
	for _, to := range []string{"bad", "ops@example.invalid\r\nBcc: other@example.invalid", "-option@example.invalid", "a@example.invalid,b@example.invalid", "An Example <ops@example.invalid>"} {
		if validRecipient(to) {
			t.Errorf("accepted %q", to)
		}
	}
	if !validRecipient("") || !validRecipient("ops+backup@example.invalid") {
		t.Fatal("valid alert setting rejected")
	}
}
