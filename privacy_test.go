package main

import (
	"strings"
	"testing"
)

func TestNoticeValidity(t *testing.T) {
	p := providerNotices{Revision: token()}
	if !p.valid() || p.active() {
		t.Fatal("empty notices must disable the gate")
	}
	for _, v := range []string{"plain text\nΔεδομένα", strings.Repeat("α", 3000)} {
		p.Policy = v
		if !p.active() || !p.valid() {
			t.Fatal("valid notice rejected")
		}
	}
	for _, v := range []string{"\u200B", "a\x00b", "a\rb", " a", strings.Repeat("α", 3001), "\xff"} {
		p.Policy = v
		if p.valid() {
			t.Fatal("unexpected notice accepted")
		}
	}
	if (providerNotices{Policy: "Unversioned"}).valid() {
		t.Fatal("unversioned policy")
	}
}

func TestPrivacyApprovals(t *testing.T) {
	id := Identity{"alice", 42, 42, "/home/alice", "123"}
	for _, policy := range []providerNotices{{token(), "Terms", "Policy"}, {token(), "Terms", ""}, {token(), "", "Policy"}} {
		initial := policy.review(id)
		q := Request{Action: "acceptPrivacy", Approval: initial.Approval, Agree: policy.Agreement != "", AcknowledgePolicy: policy.Policy != ""}
		if !initial.accepts(q) {
			t.Fatal("valid approval refused")
		}
		missing := q
		missing.Agree, missing.AcknowledgePolicy = false, false
		if initial.accepts(missing) {
			t.Fatal("unchecked terms")
		}
		changed := id
		changed.Created = "124"
		if policy.review(changed).accepts(q) {
			t.Fatal("reused UID")
		}
		updated := policy
		updated.Revision = token()
		if updated.review(id).accepts(q) {
			t.Fatal("reissued terms")
		}
		updated = policy
		updated.Policy += "!"
		if updated.review(id).accepts(q) {
			t.Fatal("policy changed")
		}
	}
}
