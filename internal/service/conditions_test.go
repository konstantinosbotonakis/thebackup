package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func testConditions(t *testing.T) access.ConditionPolicy {
	t.Helper()
	var p access.ConditionPolicy
	for i, text := range []string{"I checked the destination.", "Unpublished text", "Επιβεβαιώνω την επιλογή μου."} {
		var err error
		p, err = change(p, Request{Action: "saveCondition", Approval: p.Revision, Condition: &access.RestoreCondition{Text: text, Disabled: i == 1}})
		testkit.Must(t, err)
	}
	return p
}

func TestConditionsEditor(t *testing.T) {
	p := testConditions(t)
	item := p.Items[0]
	item.Text = " Revised\r\ntext. "
	q := Request{Action: "saveCondition", Approval: p.Revision, Condition: &item}
	next, err := change(p, q)
	testkit.Must(t, err)
	if next.Revision == p.Revision || next.Items[0].ID != item.ID || next.Items[0].Text != "Revised\ntext." || p.Items[0].Text == next.Items[0].Text {
		t.Fatal("invalid edit")
	}
	if _, err = change(next, q); err != access.StaleConditions {
		t.Fatal("accepted stale edit")
	}
	for _, bad := range []string{"", "  ", "\t", "a\x00b", "a\rb", "a\u202eb", strings.Repeat("x", 1001), strings.ToUpper(p.Items[1].Text)} {
		item.Text = bad
		if _, err = change(p, q); err != access.InvalidCondition {
			t.Fatal("accepted invalid condition")
		}
	}
	item.ID = system.Token()
	if _, err = change(p, q); err != refuse.Missing {
		t.Fatal("edited unknown id")
	}
	for len(p.Items) > 0 {
		prior := len(p.Items)
		p, err = change(p, Request{Action: "removeCondition", Approval: p.Revision, Condition: &p.Items[0]})
		testkit.Must(t, err)
		if !p.Valid() || len(p.Items) != prior-1 {
			t.Fatal("invalid delete")
		}
	}
	for _, action := range []string{"restoreConditions", "saveCondition", "removeCondition"} {
		if _, err := new(Service).dispatch(t.Context(), Request{Action: action}, 901); err != refuse.Denied {
			t.Fatal(action)
		}
	}
}

func TestConditionsCoverRestores(t *testing.T) {
	tenant := &Tenant{conditions: &conditionStore{policy: testConditions(t)}}
	now := time.Now()
	for _, action := range []string{"copy", "applyFiles", "undoFiles", "restoreDatabase", "restoreDatabaseInPlace", "undoDatabase", "restoreMail", "restoreForwarders", "undoForwarders", "restoreMailRules", "undoMailRules", "restoreMailbox", "undoMailbox", "restoreDNS", "undoDNS", "restoreCron", "undoCron", "restoreSSL", "undoSSL", "restoreFTP", "undoFTP"} {
		j := job.Job{Action: action}
		q := Request{Action: action, Account: "alice", ID: system.Token(), Enqueue: true}
		var review *access.ConditionReview
		if err := tenant.acceptConditions(&j, q, "Administrator", now); !errors.As(err, &review) || len(review.Items) != 2 || !review.Expires.Equal(now.Add(access.ConditionLifetime)) {
			t.Fatalf("missing review for %s", action)
		}
		q.Acceptance = &access.ConditionAcceptance{Ticket: review.Ticket, Accepted: []string{review.Items[0].ID, review.Items[1].ID}}
		testkit.Must(t, tenant.acceptConditions(&j, q, "Administrator", now))
		testkit.Must(t, tenant.checkConditions(j))
		if j.Conditions.Count != 2 || j.Conditions.Role != "Administrator" {
			t.Fatal("no receipt")
		}
		if tenant.acceptConditions(&j, q, "Administrator", now) != access.ConditionsChanged {
			t.Fatal("replayed review")
		}
	}
	for _, action := range []string{"download", "downloadArchive", "downloadDatabase", "prepareMail", "previewFiles", "backup", "scheduled", "check", "sync", "index", "compact"} {
		j := job.Job{Action: action}
		testkit.Must(t, tenant.acceptConditions(&j, Request{Action: action}, "Account", now))
		testkit.Must(t, tenant.checkConditions(j))
		if j.Conditions != nil {
			t.Fatal(action)
		}
	}
}

func TestConditionsRequestBinding(t *testing.T) {
	now := time.Now()
	p := testConditions(t)
	tenant := &Tenant{conditions: &conditionStore{policy: p}}
	j := job.Job{Action: "copy", UID: 1001}
	q := Request{Account: "alice", Action: j.Action, ID: system.Token(), Path: "homedir/index.php"}
	var review *access.ConditionReview
	if err := tenant.acceptConditions(&j, q, "Account", now); !errors.As(err, &review) {
		t.Fatal(err)
	}
	first, second := review.Items[0].ID, review.Items[1].ID
	q.Acceptance = &access.ConditionAcceptance{Ticket: review.Ticket, Accepted: []string{first, second}}
	for _, change := range []func(*Request){
		func(q *Request) { q.Action = "applyFiles" },
		func(q *Request) { q.Account = "bob" },
		func(q *Request) { q.Path = "homedir/other" },
		func(q *Request) { q.ID = system.Token() },
		func(q *Request) { q.Overwrite = true },
		func(q *Request) {
			q.Acceptance = &access.ConditionAcceptance{Ticket: review.Ticket, Accepted: []string{first}}
		},
		func(q *Request) {
			q.Acceptance = &access.ConditionAcceptance{Ticket: review.Ticket, Accepted: []string{first, first}}
		},
		func(q *Request) {
			q.Acceptance = &access.ConditionAcceptance{Ticket: review.Ticket, Accepted: []string{second, first}}
		},
	} {
		other := q
		change(&other)
		if tenant.acceptConditions(&j, other, "Account", now) != access.ConditionsChanged {
			t.Fatal("accepted unrelated request")
		}
	}
	if tenant.acceptConditions(&j, q, "Administrator", now) != access.ConditionsChanged || tenant.acceptConditions(&job.Job{Action: q.Action, UID: 1002}, q, "Account", now) != access.ConditionsChanged {
		t.Fatal("wrong actor")
	}
	if tenant.acceptConditions(&j, q, "Account", review.Expires) != access.ConditionsChanged {
		t.Fatal("expiry inclusive")
	}
	for range 40 {
		_ = tenant.acceptConditions(&j, Request{Action: "copy"}, "Account", now.Add(time.Minute))
	}
	if len(tenant.tickets) != 16 {
		t.Fatal("reviews not bounded")
	}
	if tenant.acceptConditions(&j, q, "Account", now.Add(2*time.Minute)) != access.ConditionsChanged {
		t.Fatal("evicted ticket accepted")
	}
}

func TestConditionsQueueAndRestart(t *testing.T) {
	r := storage.Repository{Work: t.TempDir(), Account: account.Account{ID: system.Token(), Identity: account.Identity{Name: "alice", UID: 1001}}}
	tenant, err := openTenant(r)
	testkit.Must(t, err)
	store := &conditionStore{policy: testConditions(t)}
	tenant.conditions = store
	q := Request{Account: "alice", Action: "copy", ID: system.Token(), Path: "homedir", Enqueue: true}
	tenant.state.Points = []storage.Point{{ID: q.ID}}
	svc := &Service{tenants: map[string]*Tenant{"alice": tenant}, wake: make(chan struct{}, 1)}
	send := func(q Request) *httptest.ResponseRecorder {
		data, err := json.Marshal(q)
		testkit.Must(t, err)
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(data)))
		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, req.WithContext(context.WithValue(req.Context(), peerKey{}, uint32(0))))
		return rec
	}
	result := send(q)
	if result.Code != 428 || strings.Contains(result.Body.String(), "Unpublished") || active(tenant.view()) || len(svc.wake) != 0 {
		t.Fatal("unapproved request queued or hidden term exposed", result.Code)
	}
	var review access.ConditionReview
	testkit.Must(t, json.Unmarshal(result.Body.Bytes(), &review))
	q.Acceptance = &access.ConditionAcceptance{Ticket: review.Ticket, Accepted: []string{review.Items[0].ID, review.Items[1].ID}}
	var wg sync.WaitGroup
	statuses := make(chan int, 8)
	for range 8 {
		wg.Go(func() { statuses <- send(q).Code })
	}
	wg.Wait()
	close(statuses)
	successes := 0
	for status := range statuses {
		if status == 200 {
			successes++
		} else if status != 409 {
			t.Fatal(status)
		}
	}
	if receipt := tenant.view().Jobs[0].Conditions; receipt == nil || receipt.Version != view(store.policy).Conditions.ActiveVersion {
		t.Fatal("receipt did not identify displayed terms")
	}
	if successes != 1 || len(tenant.view().Jobs) != 1 {
		t.Fatal("duplicate approval")
	}
	data, err := os.ReadFile(filepath.Join(r.Work, "state.json"))
	testkit.Must(t, err)
	if strings.Contains(string(data), review.Ticket) || strings.Contains(string(data), review.Items[0].Text) {
		t.Fatal("review leaked into history")
	}
	tenant, err = openTenant(r)
	testkit.Must(t, err)
	tenant.conditions = store
	j := tenant.view().Jobs[0]
	testkit.Must(t, tenant.checkConditions(j))
	store.policy.Items[1].Text = "Another draft"
	testkit.Must(t, tenant.checkConditions(j))
	store.policy.Items[0].Text = "New condition"
	if _, err = tenant.execute(t.Context(), &j); err != access.ConditionsChanged {
		t.Fatal("queued stale restore", err)
	}
	outcome(&j, time.Now(), nil, err)
	if j.State != "Conflict" || j.Unconfirmed {
		t.Fatal("wrong outcome")
	}
	store.policy = access.ConditionPolicy{}
	if tenant.checkConditions(j) != access.ConditionsChanged {
		t.Fatal("removed conditions accepted")
	}
	j.Conditions = nil
	testkit.Must(t, tenant.checkConditions(j))
	store.policy = testConditions(t)
	if tenant.checkConditions(j) != access.ConditionsChanged {
		t.Fatal("grandfathered queued restore")
	}
}
