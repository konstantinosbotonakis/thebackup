package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestHistoryBatchBoundaries(t *testing.T) {
	s := Service{}
	for _, action := range []string{"historyCandidates", "historyDates", "holdHistories", "activateHistories"} {
		for _, uid := range []uint32{1001, 1002} {
			res, err := s.dispatch(t.Context(), Request{Action: action}, uid)
			if err != denied || len(res.HistoryRows) != 0 {
				t.Fatal(action, "permitted non-root access")
			}
		}
	}
	lease := &factorSession{issued: time.Now().Add(-time.Hour), expires: time.Now().Add(time.Hour), done: make(chan struct{})}
	close(lease.done)
	if _, err := s.dispatch(t.Context(), Request{Action: "historyCandidates", Targets: []string{"alice"}, lease: lease}, 0); err != denied {
		t.Fatal("revoked session")
	}
	c := historyChoice{Account: "alice", ID: token(), Approval: token()}
	for _, q := range []Request{
		{Action: "historyCandidates", Targets: []string{"alice", "alice"}},
		{Action: "historyCandidates", Targets: []string{"alice", "../bob"}},
		{Action: "historyCandidates", Targets: make([]string, maxReassign+1)},
		{Action: "holdHistories", Choices: []historyChoice{c, c}, Confirmation: "HOLD 2"},
		{Action: "holdHistories", Choices: []historyChoice{c}, Confirmation: "ACTIVATE 1"},
		{Action: "holdHistories", Choices: []historyChoice{c}, Confirmation: "HOLD 2"},
		{Action: "activateHistories", Choices: []historyChoice{c}, Confirmation: "HOLD 1"},
		{Action: "activateHistories", Choices: []historyChoice{c}, Confirmation: "ACTIVATE 0"},
		{Action: "activateHistories", Choices: make([]historyChoice, maxReassign+1), Confirmation: "ACTIVATE 65"},
	} {
		r, err := s.dispatch(t.Context(), q, 0)
		if err != invalid || len(r.HistoryRows) > 0 {
			t.Fatal(q.Action, err)
		}
	}
	// Keep the largest update inside the shared CGI and daemon body limits.
	choices := make([]historyChoice, maxReassign)
	for i := range choices {
		choices[i] = historyChoice{Account: fmt.Sprintf("user%012d", i), ID: token(), Approval: token(), Latest: true}
	}
	wire, err := json.Marshal(map[string]any{"Action": "holdHistories", "Account": "example", "Choices": choices, "Confirmation": "HOLD 64", "Session": token()})
	must(t, err)
	if len(wire) > 16384 {
		t.Fatal("request exceeds panel limit", len(wire))
	}
}

func TestHistoryBatchRecency(t *testing.T) {
	now := time.Now()
	old := historyIdentity{ID: "first", Count: 10, Latest: now.Add(-time.Hour), Select: "allowed"}
	latest := historyIdentity{ID: "last", Count: 1, Latest: now, Select: "allowed"}
	active := historyIdentity{ID: "current", Count: 1, Latest: now, Current: true}
	for _, tc := range []struct {
		records []historyIdentity
		want    string
	}{
		{[]historyIdentity{latest, old}, latest.ID},
		{[]historyIdentity{old, {Count: 0}}, old.ID},
		{[]historyIdentity{old, {Count: -1}}, ""},
		{[]historyIdentity{old, {Count: 1}}, ""},
		{[]historyIdentity{old, active}, ""},
		{[]historyIdentity{latest, active}, ""},
		{[]historyIdentity{old, old, latest}, latest.ID},
		{nil, ""},
	} {
		if newestHistory(tc.records) != tc.want {
			t.Fatal(tc.records)
		}
		slices.Reverse(tc.records)
		if newestHistory(tc.records) != tc.want {
			t.Fatal("ordering affected winner")
		}
	}
}

func TestHistoryBatchConfirmation(t *testing.T) {
	for _, r := range []recoverySummary{{IdentityChanged: true}, {Origin: &historyOrigin{}}, {PreviousDomain: "old.test", Domain: "new.test"}} {
		if !r.needsOwnerCheck() {
			t.Fatal("missed ownership change")
		}
	}
	if (recoverySummary{PreviousDomain: "same.test", Domain: "same.test"}).needsOwnerCheck() {
		t.Fatal("invented ownership change")
	}
}
