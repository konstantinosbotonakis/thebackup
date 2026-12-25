package storage

import (
	"context"
	"math"
	"strings"
	"time"

	"thebackup/internal/system"
)

// A child may tighten its parent policy. Zero means no limit at this level.
type Limits struct {
	DiskLimit, Connections int
	BudgetMiB              int64
	LockDays               int `json:",omitempty"`
	Disabled, ReadOnly     bool
}

func lowerLimit[T int | int64](current, next T) T {
	if current == 0 || next != 0 && next < current {
		return next
	}
	return current
}
func EffectiveLimits(rules []Rule) Limits {
	var l Limits
	for _, p := range rules {
		l.Disabled = l.Disabled || p.Mode == Disabled
		l.ReadOnly = l.ReadOnly || p.Mode == ReadOnly
		l.DiskLimit = lowerLimit(l.DiskLimit, p.DiskLimit)
		l.BudgetMiB = lowerLimit(l.BudgetMiB, p.BudgetMiB)
		l.LockDays = max(l.LockDays, p.LockDays)
		l.Connections = lowerLimit(l.Connections, p.Connections)
	}
	return l
}
func AccessRules(rules []Rule, command string) (Limits, error) {
	l := EffectiveLimits(rules)
	return l, l.Allow(command)
}

type CapacityReport struct {
	Total, Available, Used, Objects uint64
	Parent, AtLimit                 bool
	Checked                         time.Time
}

func blockUsage(blocks, available, size uint64) (storageUsage, error) {
	if blocks == 0 || size == 0 || available > blocks || blocks > math.MaxUint64/size {
		return storageUsage{}, CapacityUnavailable
	}
	return storageUsage{blocks * size, available * size}, nil
}

func (l Limits) needsUsage(command string) bool {
	return (l.DiskLimit != 0 || l.BudgetMiB != 0) && (command == "init" || command == "backup" || command == "copy")
}
func (l Limits) Blocked(m CapacityReport) bool {
	if l.BudgetMiB > 0 && m.Used >= uint64(l.BudgetMiB)<<20 {
		return true
	}
	return (storageUsage{m.Total, m.Available}).reached(l.DiskLimit)
}
func (l Limits) check(ctx context.Context, r Repository, command string, rules []Rule) error {
	if !l.needsUsage(command) {
		return nil
	}
	parents := 0
	if command == "init" && Backend(r.Repo) == "sftp" {
		parents = initParents(r.Repo, rules)
	}
	m, err := r.Measure(ctx, parents)
	if err != nil {
		return CapacityUnavailable
	}
	if l.BudgetMiB > 0 && command != "init" && m.Objects == 0 {
		return CapacityUnavailable
	}
	if l.Blocked(m) {
		if l.BudgetMiB > 0 {
			return Budget
		}
		return Full
	}
	return nil
}

// Only fall back within the configured location. A child profile's
// generated folder can also be absent until its first enrolment.
func initParents(repo string, rules []Rule) int {
	if len(rules) == 0 {
		return 0
	}
	p := rules[0]
	base := strings.TrimSuffix(repo, "/")
	for i := 0; i <= 2; i++ {
		if Binding(base) == p.Binding {
			if p.Root != "" && strings.HasSuffix(base, "/thebackup-"+p.Name) {
				return i + 1
			}
			return i
		}
		j := strings.LastIndexByte(base, '/')
		if j < 0 {
			return 0
		}
		base = base[:j]
	}
	return 0
}

func (r Repository) Measure(ctx context.Context, parents int) (CapacityReport, error) {
	switch Backend(r.Repo) {
	case "sftp":
		return sftpUsage(ctx, r.Repo, parents)
	case "s3":
		return r.objectUsage(ctx)
	case "local":
		u, err := VolumeUsage(r.Repo)
		return CapacityReport{Total: u.Total, Available: u.Available, Used: u.Total - u.Available}, err
	}
	return CapacityReport{}, CapacityUnavailable
}
func (r Repository) CapacityVersion(limits Limits) string {
	return system.ReviewDigest([]any{r.ID, r.Identity, r.Repo, r.ExpectedID(), limits})
}
