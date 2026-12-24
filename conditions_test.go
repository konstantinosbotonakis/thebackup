package main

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
)

func testConditions(t *testing.T) conditionPolicy {
	t.Helper()
	var p conditionPolicy
	for i, text := range []string{"I checked the destination.", "Unpublished text", "Επιβεβαιώνω την επιλογή μου."} {
		var err error
		p, err = p.change(Request{Action: "saveCondition", Approval: p.Revision, Condition: &restoreCondition{Text: text, Disabled: i == 1}})
		must(t, err)
	}
	return p
}

func TestConditionsEditor(t *testing.T) {
	p := testConditions(t)
	item := p.Items[0]
	item.Text = " Revised\r\ntext. "
	q := Request{Action: "saveCondition", Approval: p.Revision, Condition: &item}
	next, err := p.change(q)
	must(t, err)
	if next.Revision == p.Revision || next.Items[0].ID != item.ID || next.Items[0].Text != "Revised\ntext." || p.Items[0].Text == next.Items[0].Text {
		t.Fatal("invalid edit")
	}
	if _, err = next.change(q); err != staleConditions {
		t.Fatal("accepted stale edit")
	}
	for _, bad := range []string{"", "  ", "\t", "a\x00b", "a\rb", "a\u202eb", strings.Repeat("x", 1001), strings.ToUpper(p.Items[1].Text)} {
		item.Text = bad
		if _, err = p.change(q); err != invalidCondition {
			t.Fatal("accepted invalid condition")
		}
	}
	item.ID = token()
	if _, err = p.change(q); err != missing {
		t.Fatal("edited unknown id")
	}
	for len(p.Items) > 0 {
		prior := len(p.Items)
		p, err = p.change(Request{Action: "removeCondition", Approval: p.Revision, Condition: &p.Items[0]})
		must(t, err)
		if !p.valid() || len(p.Items) != prior-1 {
			t.Fatal("invalid delete")
		}
	}
	for _, action := range []string{"restoreConditions", "saveCondition", "removeCondition"} {
		if _, err := new(Service).dispatch(t.Context(), Request{Action: action}, 901); err != denied {
			t.Fatal(action)
		}
	}
}

func TestConditionsCoverRestores(t *testing.T) {
	tenant := &Tenant{conditions: &conditionStore{policy: testConditions(t)}}
	now := time.Now()
	for _, action := range []string{"copy", "applyFiles", "undoFiles", "restoreDatabase", "restoreDatabaseInPlace", "undoDatabase", "restoreMail", "restoreForwarders", "undoForwarders", "restoreMailRules", "undoMailRules", "restoreMailbox", "undoMailbox", "restoreDNS", "undoDNS", "restoreCron", "undoCron", "restoreSSL", "undoSSL", "restoreFTP", "undoFTP"} {
		j := Job{Action: action}
		q := Request{Action: action, Account: "alice", ID: token(), Enqueue: true}
		var review *conditionReview
		if err := tenant.acceptConditions(&j, q, "Administrator", now); !errors.As(err, &review) || len(review.Items) != 2 || !review.Expires.Equal(now.Add(conditionLifetime)) {
			t.Fatalf("missing review for %s", action)
		}
		q.Acceptance = &conditionAcceptance{review.Ticket, []string{review.Items[0].ID, review.Items[1].ID}}
		must(t, tenant.acceptConditions(&j, q, "Administrator", now))
		must(t, tenant.checkConditions(j))
		if j.Conditions.Count != 2 || j.Conditions.Role != "Administrator" {
			t.Fatal("no receipt")
		}
		if tenant.acceptConditions(&j, q, "Administrator", now) != conditionsChanged {
			t.Fatal("replayed review")
		}
	}
	for _, action := range []string{"download", "downloadArchive", "downloadDatabase", "prepareMail", "previewFiles", "backup", "scheduled", "check", "sync", "index", "compact"} {
		j := Job{Action: action}
		must(t, tenant.acceptConditions(&j, Request{Action: action}, "Account", now))
		must(t, tenant.checkConditions(j))
		if j.Conditions != nil {
			t.Fatal(action)
		}
	}
}

func TestConditionsRequestBinding(t *testing.T) {
	now := time.Now()
	p := testConditions(t)
	tenant := &Tenant{conditions: &conditionStore{policy: p}}
	j := Job{Action: "copy", UID: 1001}
	q := Request{Account: "alice", Action: j.Action, ID: token(), Path: "homedir/index.php"}
	var review *conditionReview
	if err := tenant.acceptConditions(&j, q, "Account", now); !errors.As(err, &review) {
		t.Fatal(err)
	}
	first, second := review.Items[0].ID, review.Items[1].ID
	q.Acceptance = &conditionAcceptance{review.Ticket, []string{first, second}}
	for _, change := range []func(*Request){
		func(q *Request) { q.Action = "applyFiles" },
		func(q *Request) { q.Account = "bob" },
		func(q *Request) { q.Path = "homedir/other" },
		func(q *Request) { q.ID = token() },
		func(q *Request) { q.Overwrite = true },
		func(q *Request) { q.Acceptance = &conditionAcceptance{review.Ticket, []string{first}} },
		func(q *Request) { q.Acceptance = &conditionAcceptance{review.Ticket, []string{first, first}} },
		func(q *Request) { q.Acceptance = &conditionAcceptance{review.Ticket, []string{second, first}} },
	} {
		other := q
		change(&other)
		if tenant.acceptConditions(&j, other, "Account", now) != conditionsChanged {
			t.Fatal("accepted unrelated request")
		}
	}
	if tenant.acceptConditions(&j, q, "Administrator", now) != conditionsChanged || tenant.acceptConditions(&Job{Action: q.Action, UID: 1002}, q, "Account", now) != conditionsChanged {
		t.Fatal("wrong actor")
	}
	if tenant.acceptConditions(&j, q, "Account", review.Expires) != conditionsChanged {
		t.Fatal("expiry inclusive")
	}
	for range 40 {
		_ = tenant.acceptConditions(&j, Request{Action: "copy"}, "Account", now.Add(time.Minute))
	}
	if len(tenant.tickets) != 16 {
		t.Fatal("reviews not bounded")
	}
	if tenant.acceptConditions(&j, q, "Account", now.Add(2*time.Minute)) != conditionsChanged {
		t.Fatal("evicted ticket accepted")
	}
}

func TestConditionsQueueAndRestart(t *testing.T) {
	r := Repository{Work: t.TempDir(), Account: Account{ID: token(), Identity: Identity{Name: "alice", UID: 1001}}}
	tenant, err := openTenant(r)
	must(t, err)
	store := &conditionStore{policy: testConditions(t)}
	tenant.conditions = store
	q := Request{Account: "alice", Action: "copy", ID: token(), Path: "homedir", Enqueue: true}
	tenant.state.Points = []Point{{ID: q.ID}}
	svc := &Service{tenants: map[string]*Tenant{"alice": tenant}, wake: make(chan struct{}, 1)}
	send := func(q Request) *httptest.ResponseRecorder {
		data, err := json.Marshal(q)
		must(t, err)
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(data)))
		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, req.WithContext(context.WithValue(req.Context(), peerKey{}, uint32(0))))
		return rec
	}
	result := send(q)
	if result.Code != 428 || strings.Contains(result.Body.String(), "Unpublished") || tenant.view().active() || len(svc.wake) != 0 {
		t.Fatal("unapproved request queued or hidden term exposed", result.Code)
	}
	var review conditionReview
	must(t, json.Unmarshal(result.Body.Bytes(), &review))
	q.Acceptance = &conditionAcceptance{review.Ticket, []string{review.Items[0].ID, review.Items[1].ID}}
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
	if receipt := tenant.view().Jobs[0].Conditions; receipt == nil || receipt.Version != store.policy.view().Conditions.ActiveVersion {
		t.Fatal("receipt did not identify displayed terms")
	}
	if successes != 1 || len(tenant.view().Jobs) != 1 {
		t.Fatal("duplicate approval")
	}
	data, err := os.ReadFile(filepath.Join(r.Work, "state.json"))
	must(t, err)
	if strings.Contains(string(data), review.Ticket) || strings.Contains(string(data), review.Items[0].Text) {
		t.Fatal("review leaked into history")
	}
	tenant, err = openTenant(r)
	must(t, err)
	tenant.conditions = store
	j := tenant.view().Jobs[0]
	must(t, tenant.checkConditions(j))
	store.policy.Items[1].Text = "Another draft"
	must(t, tenant.checkConditions(j))
	store.policy.Items[0].Text = "New condition"
	if _, err = tenant.execute(t.Context(), &j); err != conditionsChanged {
		t.Fatal("queued stale restore", err)
	}
	j.outcome(time.Now(), nil, err)
	if j.State != "Conflict" || j.Unconfirmed {
		t.Fatal("wrong outcome")
	}
	store.policy = conditionPolicy{}
	if tenant.checkConditions(j) != conditionsChanged {
		t.Fatal("removed conditions accepted")
	}
	j.Conditions = nil
	must(t, tenant.checkConditions(j))
	store.policy = testConditions(t)
	if tenant.checkConditions(j) != conditionsChanged {
		t.Fatal("grandfathered queued restore")
	}
}
