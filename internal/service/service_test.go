package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

// Two open pages must not undo each other's settings.
func TestSettingsOfAnotherPage(t *testing.T) {
	tenant, err := openTenant(storage.Repository{Work: t.TempDir()})
	testkit.Must(t, err)
	c := tenant.systemCall("policy", time.Time{})
	seen := policyOf(tenant.view()).Version
	first := accountPolicy{Schedule: "01:30", AlertEmail: "ops@example.test", Version: seen}
	testkit.Must(t, c.savePolicy(first))
	if err = c.savePolicy(accountPolicy{Schedule: "02:30", Version: seen}); err != settingsChanged || tenant.view().Schedule != "01:30" {
		t.Fatal(err, tenant.view().Schedule)
	}
	// Tags are not on this page, so they do not change its version.
	testkit.Must(t, c.change(func(s *job.State, _ time.Time) error { s.Tags = []string{"shop"}; return nil }))
	testkit.Must(t, c.savePolicy(accountPolicy{Schedule: "02:30", Version: policyOf(tenant.view()).Version}))
	// The command line sends no version.
	testkit.Must(t, c.savePolicy(accountPolicy{Schedule: "03:30"}))
	// Every setting counts, also one that somebody adds later.
	var full job.State
	for _, field := range reflect.VisibleFields(reflect.TypeFor[accountPolicy]()) {
		if field.Name != "Version" {
			fill(reflect.ValueOf(&full).Elem().FieldByName(field.Name))
			if reflect.ValueOf(policyOf(full)).FieldByName(field.Name).IsZero() {
				t.Error("missing in policyOf:", field.Name)
			}
		}
	}
}

func fill(v reflect.Value) {
	switch v.Kind() {
	case reflect.Struct:
		fill(v.Field(0))
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int:
		v.SetInt(3)
	default:
		v.SetString("x")
	}
}

func TestPolicyQueueAndRestart(t *testing.T) {
	r := storage.Repository{Work: t.TempDir()}
	tenant, err := openTenant(r)
	testkit.Must(t, err)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	req := func(q Request, uid uint32) error { return tenant.request(q, uid, "Account", now) }
	for _, q := range []Request{{Action: "policy"}, {Action: "scheduled"}, {Action: "compact"}, {Action: "check"}, {Action: "index"}, {Action: "annotate"}, {Action: "backup"}, {Action: "unknown"}, {Action: "copy", Path: "homedir", ID: system.Token()}} {
		if req(q, 22) == nil {
			t.Fatalf("allowed %s", q.Action)
		}
	}
	for _, q := range []Request{{Action: "policy", Schedule: "24:01"}, {Action: "policy", Retention: plan.Retention{Last: 1}}, {Action: "policy", Retention: plan.Retention{Last: 2, Monthly: -1}}} {
		if req(q, 0) == nil {
			t.Fatal("invalid policy")
		}
	}
	testkit.Must(t, req(Request{Action: "policy", Schedule: "01:30", OnDemand: true}, 0))
	tick := Request{Action: "scheduled"}
	testkit.Must(t, req(tick, 0))
	if active(tenant.view()) {
		t.Fatal("early backup")
	}
	now = now.Add(90 * time.Minute)
	testkit.Must(t, req(tick, 0))
	first := tenant.view().Jobs[0]
	if first.State != "Queued" {
		t.Fatal("missed backup")
	}
	if req(Request{Action: "backup"}, 0) != refuse.Busy {
		t.Fatal("duplicate job")
	}
	if req(Request{Action: "cancel", ID: first.ID}, 11) != refuse.Denied {
		t.Fatal("foreign cancellation")
	}
	testkit.Must(t, req(Request{Action: "cancel", ID: first.ID}, 0))
	testkit.Must(t, req(tick, 0))
	if active(tenant.view()) {
		t.Fatal("duplicate scheduled backup")
	}
	testkit.Must(t, req(Request{Action: "backup"}, 22))
	state := tenant.view()
	state.Jobs[0].State = "Running"
	testkit.Must(t, tenant.save(state))
	tenant, err = openTenant(r)
	testkit.Must(t, err)
	if tenant.view().Jobs[0].State != "Interrupted" {
		t.Fatal("interrupted job replayed")
	}
	if req(Request{Action: "backup"}, 22) != rateLimit {
		t.Fatal("rate limit lost on restart")
	}
	now = now.Add(24 * time.Hour)
	testkit.Must(t, req(tick, 0))
	if !active(tenant.view()) {
		t.Fatal("next day not scheduled")
	}
}

func TestQueueRace(t *testing.T) {
	tenant, err := openTenant(storage.Repository{Work: t.TempDir()})
	testkit.Must(t, err)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Go(func() { tenant.request(Request{Action: "backup"}, 0, "Administrator", time.Now()); _ = tenant.view() })
	}
	wg.Wait()
	if len(tenant.view().Jobs) != 1 {
		t.Fatal("multiple jobs accepted")
	}
}

func TestDownloadExpiry(t *testing.T) {
	r := storage.Repository{Work: t.TempDir()}
	tenant, err := openTenant(r)
	testkit.Must(t, err)
	now := time.Now()
	id := system.Token()
	tenant.state.Jobs = []job.Job{{ID: id, Action: "download", UID: 22, Finished: now, State: "Completed"}}
	file := filepath.Join(r.Work, "download-"+id)
	testkit.Must(t, os.WriteFile(file, []byte("sample"), 0600))
	if _, _, err := tenant.download(id, 23, now); err == nil {
		t.Fatal("another user fetched file")
	}
	if _, _, err := tenant.download(id, 22, now.Add(job.Lifetime)); err == nil {
		t.Fatal("expired file accessible")
	}
	tenant.expire(now.Add(job.Lifetime + time.Minute))
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("expired file remains")
	}
}

func TestPanelBoundary(t *testing.T) {
	for _, origin := range []string{"", "null", "http://panel", "https://other", "https://panel.example", "https://wrong@panel"} {
		r := httptest.NewRequest("POST", "https://panel/", strings.NewReader("{}"))
		r.Header.Set("Origin", origin)
		rr := httptest.NewRecorder()
		ServePanel(rr, r)
		if rr.Code != 403 {
			t.Fatalf("allowed %q", origin)
		}
	}
	// Hundreds of folders in one job are no reason to look for a broken service.
	long := httptest.NewRequest("POST", "https://panel/", strings.NewReader(`{"Action":"savePlan","Plan":{"Scope":{"Exclude":["`+strings.Repeat("a", maxRequest)+`"]}}}`))
	long.Header.Set("Origin", "https://panel")
	long.Header.Set("Content-Type", "application/json")
	long.Header.Set("X-TheBackup", "1")
	refused := httptest.NewRecorder()
	if ServePanel(refused, long); refused.Code != http.StatusRequestEntityTooLarge || strings.TrimSpace(refused.Body.String()) != "This is too long to send at once. Shorten the text or the lists and try again." {
		t.Fatal("wrong answer to a long request", refused.Code, refused.Body)
	}
	w := httptest.NewRecorder()
	ServePanel(w, httptest.NewRequest("GET", "https://panel/", nil))
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'nonce-") || strings.Contains(w.Body.String(), "@nonce") {
		t.Fatal("missing CSP")
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("page could be cached")
	}
	for _, payload := range []string{`{"Action":"list","UID":0}`, `{"Action":"list"}{}`} {
		if w := exchange(t, new(Service), 0, payload); w.Code != http.StatusBadRequest {
			t.Fatalf("invalid input accepted: %d", w.Code)
		}
	}
}

func TestOverviewRedaction(t *testing.T) {
	r := storage.Repository{Account: account.Account{Identity: account.Identity{Name: "sample"}, Repo: "sftp:private-endpoint:/private", ID: system.Token()}, Key: "private.key"}
	s := Service{tenants: map[string]*Tenant{"sample": {repo: r}}}
	v, err := s.dispatch(t.Context(), Request{Action: "list"}, 0)
	testkit.Must(t, err)
	b, err := json.Marshal(v)
	testkit.Must(t, err)
	if strings.Contains(string(b), "private") || strings.Contains(string(b), r.ID) {
		t.Fatal("configuration leaked")
	}
}

func BenchmarkCatalogue(b *testing.B) {
	svc := Service{tenants: map[string]*Tenant{}}
	for i := range 100 {
		name := fmt.Sprintf("user%d", i)
		svc.tenants[name] = &Tenant{repo: storage.Repository{Account: account.Account{Identity: account.Identity{Name: name}, Repo: "sftp:mock:/repo"}}, state: job.State{Points: make([]storage.Point, 50)}}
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
	r := storage.Repository{Work: t.TempDir()}
	for _, name := range []string{"capture-1726", "export-298", "recovery-1234", "capture-custom", "download-" + system.Token()} {
		testkit.Must(t, os.Mkdir(filepath.Join(r.Work, name), 0700))
	}
	_, err := openTenant(r)
	testkit.Must(t, err)
	files, err := os.ReadDir(r.Work)
	testkit.Must(t, err)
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
		tenant, err := openTenant(storage.Repository{Work: t.TempDir()})
		testkit.Must(t, err)
		s.tenants[name] = tenant
	}
	for _, targets := range [][]string{{}, {"alice", "bob", "missing"}, {"alice", "alice"}} {
		_, err := s.dispatch(t.Context(), Request{Action: "batchBackup", Targets: targets}, 0)
		if err != refuse.Invalid || active(s.tenants["alice"].view()) {
			t.Fatal("partially admitted malformed batch")
		}
	}
	q := Request{Action: "batchCheck", Targets: []string{"alice", "bob"}}
	if _, err := s.dispatch(t.Context(), q, 12); err != refuse.Denied {
		t.Fatal("unprivileged batch")
	}
	testkit.Must(t, s.tenants["bob"].request(Request{Action: "backup"}, 0, "Administrator", time.Now()))
	res, err := s.dispatch(t.Context(), q, 0)
	testkit.Must(t, err)
	if len(res.Batch) != 2 || !res.Batch[0].Queued || res.Batch[1].Queued || s.tenants["alice"].view().Jobs[0].Action != "check" {
		t.Fatal(res.Batch)
	}
}
