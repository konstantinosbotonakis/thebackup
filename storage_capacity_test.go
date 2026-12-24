package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRemoteCapacityRules(t *testing.T) {
	p := storagePolicy{Name: "mirror", Mode: storageActive, DiskLimit: 80}
	if !p.valid("sftp") || p.valid("s3") {
		t.Fatal("percentage on wrong backend")
	}
	p.DiskLimit = 0
	p.BudgetMiB = 2048
	if !p.valid("s3") || p.valid("sftp") || p.valid("local") {
		t.Fatal("object budget on wrong backend")
	}
	for _, size := range []int64{-1, 1 << 44} {
		p.BudgetMiB = size
		if p.valid("s3") {
			t.Fatal("unsafe size")
		}
	}
	parent := storageRule{storagePolicy: storagePolicy{Name: "base", Mode: storageActive, DiskLimit: 75, Connections: 2}}
	child := storageRule{storagePolicy: storagePolicy{Name: "mirror", Mode: storageActive, DiskLimit: 85, Connections: 1}}
	cfg := effectiveLimits([]storageRule{child, parent})
	if cfg.DiskLimit != 75 || cfg.Connections != 1 {
		t.Fatal("lost ancestor limits")
	}
	child.Mode = storageDisabled
	if _, err := accessRules([]storageRule{parent, child}, "backup"); !errors.Is(err, storagePaused) {
		t.Fatal("disabled path reached capacity check")
	}
	if _, err := accessRules([]storageRule{parent, child}, "ls"); err != storagePaused {
		t.Fatal("disabled path exposed")
	}
	if !cfg.blocked(capacityReport{Total: 100, Available: 25}) || cfg.blocked(capacityReport{Total: 100, Available: 26}) {
		t.Fatal("wrong threshold")
	}
	cfg = storageLimits{BudgetMiB: 1}
	if cfg.blocked(capacityReport{Used: (1 << 20) - 1}) || !cfg.blocked(capacityReport{Used: 1 << 20}) {
		t.Fatal("budget boundary")
	}
}
func TestSFTPAddress(t *testing.T) {
	for raw, want := range map[string]sftpAddress{
		"sftp:lab:/vault":                          {host: "lab", dir: "/vault"},
		"sftp:user@lab:team files":                 {host: "lab", user: "user", dir: "team files"},
		"sftp:alice@example.test@lab:root/path":    {host: "lab", user: "alice@example.test", dir: "root/path"},
		"sftp://alice@backup.test:2210//vault/new": {host: "backup.test", user: "alice", port: "2210", dir: "/vault/new"},
		"sftp://[::1]:22/data":                     {host: "::1", port: "22", dir: "data"},
	} {
		got, err := parseSFTP(raw)
		if err != nil || got != want {
			t.Fatal(raw, got, err)
		}
	}
	for _, raw := range []string{"s3:lab:/vault", "sftp:-config:/vault", "sftp:lab:/vault/../other", "sftp:user@@@host:root", "sftp:lab:~/vault", "sftp://user:pass@lab/root", "sftp:lab:bad\npath", "sftp://lab:65536/vault", "sftp://lab/path?options=1", "sftp:lab:", "sftp:bad host:/vault"} {
		if _, err := parseSFTP(raw); err == nil {
			t.Fatal("accepted", raw)
		}
	}
}
func TestRemoteParentBoundaries(t *testing.T) {
	root := "sftp:lab:/approved/thebackup-main"
	child := root + "/thebackup-daily"
	rules := map[string]storageRule{
		"base":  {storagePolicy{Name: "base", Mode: storageActive}, "sftp", storageBinding(root)},
		"daily": {storagePolicy{Name: "daily", Root: "base", Mode: storageActive}, "sftp", storageBinding(child)},
	}
	for name, want := range map[string]int{root: 0, root + "/user": 1, child: 1, child + "/user": 2, root + "-other/user": 0} {
		if n := initParents(name, matchesStorage(rules, name)); n != want {
			t.Fatal(name, n)
		}
	}
}

func TestVolumeNumbers(t *testing.T) {
	if usage, err := blockUsage(200, 40, 4096); err != nil || usage.Total != 819200 || usage.Available != 163840 {
		t.Fatal(usage, err)
	}
	for _, v := range [][3]uint64{{0, 0, 1}, {5, 6, 1}, {4, 2, 0}, {math.MaxUint64, 0, 512}} {
		if _, err := blockUsage(v[0], v[1], v[2]); err == nil {
			t.Fatal(v)
		}
	}
}
func TestCapacityScale(t *testing.T) {
	if os.Getenv("TEST_PERFORMANCE") != "1" {
		t.Skip("set TEST_PERFORMANCE=1")
	}
	s := Service{tenants: map[string]*Tenant{}}
	book := storageBook{profiles: map[string]storageProfile{}, rules: map[string]storageRule{}}
	for n := range 50 {
		name := fmt.Sprintf("store%02d", n)
		base := "sftp:private-alias:/backup/" + name
		p := storagePolicy{Name: name, Mode: storageActive, DiskLimit: 80}
		book.profiles[name] = storageProfile{storagePolicy: p, base: base, Type: "sftp", Available: true}
		book.rules[name] = storageRule{p, "sftp", storageBinding(base)}
	}
	for n := range 2000 {
		account := fmt.Sprintf("site%04d", n)
		name := fmt.Sprintf("store%02d", n%50)
		s.tenants[account] = &Tenant{repo: Repository{Account: Account{Identity: Identity{Name: account}, ID: token(), Repo: book.profiles[name].base + "/" + account}}}
	}
	start := time.Now()
	view := s.storageView(book)
	data, err := json.Marshal(view)
	must(t, err)
	if len(view.Repositories) != 2000 || len(view.Profiles) != 50 || strings.Contains(string(data), "private-alias") {
		t.Fatal("incorrect storage response")
	}
	for _, p := range view.Profiles {
		if p.Accounts != 40 || p.Usage != nil {
			t.Fatal("unexpected usage or wrong account count")
		}
	}
	for _, r := range view.Repositories {
		if r.Limits.DiskLimit != 80 || !digest.MatchString(r.Version) {
			t.Fatal("lost budget or selection")
		}
	}
	t.Logf("loaded and encoded %d repositories across %d remote destinations (%d bytes) in %v", len(view.Repositories), len(view.Profiles), len(data), time.Since(start))
}

func TestBlockedCopyMessage(t *testing.T) {
	for _, cause := range []error{storageFull, storageBudget, capacityUnavailable} {
		err := errors.Join(incompleteCopy, cause)
		for _, j := range []Job{{Action: "backup", Stage: "replicate"}, {Action: "scheduled", Stage: "replicate"}, {Action: "sync", Stage: "replicate"}, {Action: "backup", Stage: "capture"}} {
			if strings.Contains(problem(j, err), "Primary backup saved") != (j.capture() && j.Stage == "replicate") {
				t.Fatal(j.Action, j.Stage)
			}
		}
	}
}

func TestCapacityScope(t *testing.T) {
	s := Service{}
	for _, uid := range []uint32{1, 123, 456} {
		if _, err := s.dispatch(context.Background(), Request{Action: "storageCapacity", Destination: "lab", Target: "../path", Approval: strings.Repeat("a", 64)}, uid); err != denied {
			t.Fatal(uid, err)
		}
	}
}
