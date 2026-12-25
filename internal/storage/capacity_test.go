package storage

import (
	"errors"
	"math"
	"testing"
)

func TestRemoteCapacityRules(t *testing.T) {
	p := Policy{Name: "mirror", Mode: Active, DiskLimit: 80}
	if !p.Valid("sftp") || p.Valid("s3") {
		t.Fatal("percentage on wrong backend")
	}
	p.DiskLimit = 0
	p.BudgetMiB = 2048
	if !p.Valid("s3") || p.Valid("sftp") || p.Valid("local") {
		t.Fatal("object budget on wrong backend")
	}
	for _, size := range []int64{-1, 1 << 44} {
		p.BudgetMiB = size
		if p.Valid("s3") {
			t.Fatal("unsafe size")
		}
	}
	parent := Rule{Policy: Policy{Name: "base", Mode: Active, DiskLimit: 75, Connections: 2}}
	child := Rule{Policy: Policy{Name: "mirror", Mode: Active, DiskLimit: 85, Connections: 1}}
	cfg := EffectiveLimits([]Rule{child, parent})
	if cfg.DiskLimit != 75 || cfg.Connections != 1 {
		t.Fatal("lost ancestor limits")
	}
	child.Mode = Disabled
	if _, err := AccessRules([]Rule{parent, child}, "backup"); !errors.Is(err, Paused) {
		t.Fatal("disabled path reached capacity check")
	}
	if _, err := AccessRules([]Rule{parent, child}, "ls"); err != Paused {
		t.Fatal("disabled path exposed")
	}
	if !cfg.Blocked(CapacityReport{Total: 100, Available: 25}) || cfg.Blocked(CapacityReport{Total: 100, Available: 26}) {
		t.Fatal("wrong threshold")
	}
	cfg = Limits{BudgetMiB: 1}
	if cfg.Blocked(CapacityReport{Used: (1 << 20) - 1}) || !cfg.Blocked(CapacityReport{Used: 1 << 20}) {
		t.Fatal("budget boundary")
	}
}
func TestSFTPAddress(t *testing.T) {
	for raw, want := range map[string]sftpAddress{
		"sftp:lab:/vault":                          {host: "lab", Dir: "/vault"},
		"sftp:user@lab:team files":                 {host: "lab", user: "user", Dir: "team files"},
		"sftp:alice@example.test@lab:root/path":    {host: "lab", user: "alice@example.test", Dir: "root/path"},
		"sftp://alice@backup.test:2210//vault/new": {host: "backup.test", user: "alice", port: "2210", Dir: "/vault/new"},
		"sftp://[::1]:22/data":                     {host: "::1", port: "22", Dir: "data"},
	} {
		got, err := ParseSFTP(raw)
		if err != nil || got != want {
			t.Fatal(raw, got, err)
		}
	}
	for _, raw := range []string{"s3:lab:/vault", "sftp:-config:/vault", "sftp:lab:/vault/../other", "sftp:user@@@host:root", "sftp:lab:~/vault", "sftp://user:pass@lab/root", "sftp:lab:bad\npath", "sftp://lab:65536/vault", "sftp://lab/path?options=1", "sftp:lab:", "sftp:bad host:/vault"} {
		if _, err := ParseSFTP(raw); err == nil {
			t.Fatal("accepted", raw)
		}
	}
}
func TestRemoteParentBoundaries(t *testing.T) {
	root := "sftp:lab:/approved/thebackup-main"
	child := root + "/thebackup-daily"
	rules := map[string]Rule{
		"base":  {Policy{Name: "base", Mode: Active}, "sftp", Binding(root)},
		"daily": {Policy{Name: "daily", Root: "base", Mode: Active}, "sftp", Binding(child)},
	}
	for name, want := range map[string]int{root: 0, root + "/user": 1, child: 1, child + "/user": 2, root + "-other/user": 0} {
		if n := initParents(name, MatchesStorage(rules, name)); n != want {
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
