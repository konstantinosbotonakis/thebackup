package main

import (
	"testing"
)

func TestReplicaValidation(t *testing.T) {
	a := Account{ID: token(), Directory: "/srv/reports", Repo: "/backup/primary"}
	primary := Replica{Label: "second", Repo: "/backup/second", KeyID: token()}
	a.Copies = []Replica{primary}
	must(t, a.validateCopies())
	for _, other := range []Replica{
		{Label: "second", Repo: "/backup/third", KeyID: token()}, {Label: "third", Repo: primary.Repo, KeyID: token()},
		{Label: "third", Repo: "/backup/third", KeyID: primary.KeyID}, {Label: "third", Repo: a.Repo, KeyID: token()},
		{Label: "third", Repo: "/srv/reports/sub", KeyID: token()}, {Label: "third", Repo: "/backup/third", KeyID: a.ID},
		{Label: "third", Repo: "/backup/third", KeyID: "../../key"}, {Label: "../bad", Repo: "/backup/third", KeyID: token()},
	} {
		a.Copies = []Replica{primary, other}
		if a.validateCopies() == nil {
			t.Fatalf("invalid secondary accepted: %s", other.Label)
		}
	}
}
