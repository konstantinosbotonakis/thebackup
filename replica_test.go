package main

import (
	"testing"
)

func TestReplicaValidation(t *testing.T) {
	a := Account{ID: token(), Directory: "/srv/reports", Repo: "/backup/primary"}
	primary := Replica{"second", "/backup/second", token()}
	a.Copies = []Replica{primary}
	must(t, a.validateCopies())
	for _, other := range []Replica{
		{"second", "/backup/third", token()}, {"third", primary.Repo, token()},
		{"third", "/backup/third", primary.KeyID}, {"third", a.Repo, token()},
		{"third", "/srv/reports/sub", token()}, {"third", "/backup/third", a.ID},
		{"third", "/backup/third", "../../key"}, {"../bad", "/backup/third", token()},
	} {
		a.Copies = []Replica{primary, other}
		if a.validateCopies() == nil {
			t.Fatalf("invalid secondary accepted: %s", other.Label)
		}
	}
}
