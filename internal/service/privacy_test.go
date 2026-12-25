package service

import (
	"testing"

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/system"
)

func TestPrivacyApprovals(t *testing.T) {
	id := account.Identity{Name: "alice", UID: 42, GID: 42, Home: "/home/alice", Created: "123"}
	for _, policy := range []access.ProviderNotices{{Revision: system.Token(), Agreement: "Terms", Policy: "Policy"}, {Revision: system.Token(), Agreement: "Terms", Policy: ""}, {Revision: system.Token(), Agreement: "", Policy: "Policy"}} {
		initial := policy.Review(id)
		q := noticeAcceptance{Approval: initial.Approval, Agree: policy.Agreement != "", AcknowledgePolicy: policy.Policy != ""}
		if !q.covers(initial) {
			t.Fatal("valid approval refused")
		}
		missing := q
		missing.Agree, missing.AcknowledgePolicy = false, false
		if missing.covers(initial) {
			t.Fatal("unchecked terms")
		}
		changed := id
		changed.Created = "124"
		if q.covers(policy.Review(changed)) {
			t.Fatal("reused UID")
		}
		updated := policy
		updated.Revision = system.Token()
		if q.covers(updated.Review(id)) {
			t.Fatal("reissued terms")
		}
		updated = policy
		updated.Policy += "!"
		if q.covers(updated.Review(id)) {
			t.Fatal("policy changed")
		}
	}
}
