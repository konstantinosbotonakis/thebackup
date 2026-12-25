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
		q := Request{Action: "acceptPrivacy", Approval: initial.Approval, Agree: policy.Agreement != "", AcknowledgePolicy: policy.Policy != ""}
		if !accepts(initial, q) {
			t.Fatal("valid approval refused")
		}
		missing := q
		missing.Agree, missing.AcknowledgePolicy = false, false
		if accepts(initial, missing) {
			t.Fatal("unchecked terms")
		}
		changed := id
		changed.Created = "124"
		if accepts(policy.Review(changed), q) {
			t.Fatal("reused UID")
		}
		updated := policy
		updated.Revision = system.Token()
		if accepts(updated.Review(id), q) {
			t.Fatal("reissued terms")
		}
		updated = policy
		updated.Policy += "!"
		if accepts(updated.Review(id), q) {
			t.Fatal("policy changed")
		}
	}
}
