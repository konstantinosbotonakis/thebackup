package account

import (
	"testing"

	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestReplicaValidation(t *testing.T) {
	a := Account{ID: system.Token(), Directory: "/srv/reports", Repo: "/backup/primary"}
	primary := Replica{Label: "second", Repo: "/backup/second", KeyID: system.Token()}
	a.Copies = []Replica{primary}
	testkit.Must(t, a.ValidateCopies())
	for _, other := range []Replica{
		{Label: "second", Repo: "/backup/third", KeyID: system.Token()}, {Label: "third", Repo: primary.Repo, KeyID: system.Token()},
		{Label: "third", Repo: "/backup/third", KeyID: primary.KeyID}, {Label: "third", Repo: a.Repo, KeyID: system.Token()},
		{Label: "third", Repo: "/srv/reports/sub", KeyID: system.Token()}, {Label: "third", Repo: "/backup/third", KeyID: a.ID},
		{Label: "third", Repo: "/backup/third", KeyID: "../../key"}, {Label: "../bad", Repo: "/backup/third", KeyID: system.Token()},
	} {
		a.Copies = []Replica{primary, other}
		if a.ValidateCopies() == nil {
			t.Fatalf("invalid secondary accepted: %s", other.Label)
		}
	}
}
