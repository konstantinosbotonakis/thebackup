package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
	"thebackup/internal/testkit"
)

func TestCapacityScale(t *testing.T) {
	if os.Getenv("TEST_PERFORMANCE") != "1" {
		t.Skip("set TEST_PERFORMANCE=1")
	}
	s := Service{tenants: map[string]*Tenant{}}
	book := storage.Book{Profiles: map[string]storage.Profile{}, Rules: map[string]storage.Rule{}}
	for n := range 50 {
		name := fmt.Sprintf("store%02d", n)
		base := "sftp:private-alias:/backup/" + name
		p := storage.Policy{Name: name, Mode: storage.Active, DiskLimit: 80}
		book.Profiles[name] = storage.Profile{Policy: p, Base: base, Type: "sftp", Available: true}
		book.Rules[name] = storage.Rule{Policy: p, Backend: "sftp", Binding: storage.Binding(base)}
	}
	for n := range 2000 {
		who := fmt.Sprintf("site%04d", n)
		name := fmt.Sprintf("store%02d", n%50)
		s.tenants[who] = &Tenant{repo: storage.Repository{Account: account.Account{Identity: account.Identity{Name: who}, ID: system.Token(), Repo: book.Profiles[name].Base + "/" + who}}}
	}
	start := time.Now()
	view := s.storageView(book)
	data, err := json.Marshal(view)
	testkit.Must(t, err)
	if len(view.Repositories) != 2000 || len(view.Profiles) != 50 || strings.Contains(string(data), "private-alias") {
		t.Fatal("incorrect storage response")
	}
	for _, p := range view.Profiles {
		if p.Accounts != 40 || p.Usage != nil {
			t.Fatal("unexpected usage or wrong account count")
		}
	}
	for _, r := range view.Repositories {
		if r.Limits.DiskLimit != 80 || !system.Digest.MatchString(r.Version) {
			t.Fatal("lost budget or selection")
		}
	}
	t.Logf("loaded and encoded %d repositories across %d remote destinations (%d bytes) in %v", len(view.Repositories), len(view.Profiles), len(data), time.Since(start))
}

func TestBlockedCopyMessage(t *testing.T) {
	for _, cause := range []error{storage.Full, storage.Budget, storage.CapacityUnavailable} {
		err := errors.Join(storage.IncompleteCopy, cause)
		for _, j := range []job.Job{{Action: "backup", Stage: "replicate"}, {Action: "scheduled", Stage: "replicate"}, {Action: "sync", Stage: "replicate"}, {Action: "backup", Stage: "capture"}} {
			if strings.Contains(problem(j, err), "Primary backup saved") != (j.Capture() && j.Stage == "replicate") {
				t.Fatal(j.Action, j.Stage)
			}
		}
	}
}

func TestCapacityScope(t *testing.T) {
	s := Service{}
	for _, uid := range []uint32{1, 123, 456} {
		if _, err := s.dispatch(context.Background(), Request{Action: "storageCapacity", Destination: "lab", Target: "../path", Approval: strings.Repeat("a", 64)}, uid); err != refuse.Denied {
			t.Fatal(uid, err)
		}
	}
}
