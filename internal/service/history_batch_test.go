package service

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/history"
	"thebackup/internal/mfa"
	"thebackup/internal/recovery"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestHistoryBatchBoundaries(t *testing.T) {
	s := Service{}
	for _, action := range []string{"historyCandidates", "historyDates", "holdHistories", "activateHistories"} {
		for _, uid := range []uint32{1001, 1002} {
			res, err := s.dispatch(t.Context(), Request{Action: action}, uid)
			if err != refuse.Denied || len(res.HistoryRows) != 0 {
				t.Fatal(action, "permitted non-root access")
			}
		}
	}
	lease := &mfa.Session{Issued: time.Now().Add(-time.Hour), Expires: time.Now().Add(time.Hour), Done: make(chan struct{})}
	close(lease.Done)
	if _, err := s.dispatch(t.Context(), Request{Action: "historyCandidates", Targets: []string{"alice"}, lease: lease}, 0); err != refuse.Denied {
		t.Fatal("revoked session")
	}
	c := historyChoice{Account: "alice", ID: system.Token(), Approval: system.Token()}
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
		if err != refuse.Invalid || len(r.HistoryRows) > 0 {
			t.Fatal(q.Action, err)
		}
	}
	// Keep the largest update inside the shared CGI and daemon body limits.
	choices := make([]historyChoice, maxReassign)
	for i := range choices {
		choices[i] = historyChoice{Account: fmt.Sprintf("user%012d", i), ID: system.Token(), Approval: system.Token(), Latest: true}
	}
	wire, err := json.Marshal(map[string]any{"Action": "holdHistories", "Account": "example", "Choices": choices, "Confirmation": "HOLD 64", "Session": system.Token()})
	testkit.Must(t, err)
	if len(wire) > 16384 {
		t.Fatal("request exceeds panel limit", len(wire))
	}
}

func TestHistoryBatchRecency(t *testing.T) {
	now := time.Now()
	old := history.Identity{ID: "first", Count: 10, Latest: now.Add(-time.Hour), Select: "allowed"}
	latest := history.Identity{ID: "last", Count: 1, Latest: now, Select: "allowed"}
	active := history.Identity{ID: "current", Count: 1, Latest: now, Current: true}
	for _, tc := range []struct {
		records []history.Identity
		want    string
	}{
		{[]history.Identity{latest, old}, latest.ID},
		{[]history.Identity{old, {Count: 0}}, old.ID},
		{[]history.Identity{old, {Count: -1}}, ""},
		{[]history.Identity{old, {Count: 1}}, ""},
		{[]history.Identity{old, active}, ""},
		{[]history.Identity{latest, active}, ""},
		{[]history.Identity{old, old, latest}, latest.ID},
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
	for _, r := range []recovery.Summary{{IdentityChanged: true}, {Origin: &account.HistoryOrigin{}}, {PreviousDomain: "old.test", Domain: "new.test"}} {
		if !needsOwnerCheck(r) {
			t.Fatal("missed ownership change")
		}
	}
	if needsOwnerCheck((recovery.Summary{PreviousDomain: "same.test", Domain: "same.test"})) {
		t.Fatal("invented ownership change")
	}
}
