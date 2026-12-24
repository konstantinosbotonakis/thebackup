package main

import (
	"context"
	"math"
	"strings"
	"time"
)

// A child may tighten its parent policy. Zero means no limit at this level.
type storageLimits struct {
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
func effectiveLimits(rules []storageRule) storageLimits {
	var l storageLimits
	for _, p := range rules {
		l.Disabled = l.Disabled || p.Mode == storageDisabled
		l.ReadOnly = l.ReadOnly || p.Mode == storageReadOnly
		l.DiskLimit = lowerLimit(l.DiskLimit, p.DiskLimit)
		l.BudgetMiB = lowerLimit(l.BudgetMiB, p.BudgetMiB)
		l.LockDays = max(l.LockDays, p.LockDays)
		l.Connections = lowerLimit(l.Connections, p.Connections)
	}
	return l
}
func accessRules(rules []storageRule, command string) (storageLimits, error) {
	l := effectiveLimits(rules)
	return l, l.allow(command)
}

type capacityReport struct {
	Total, Available, Used, Objects uint64
	Parent, AtLimit                 bool
	Checked                         time.Time
}

func blockUsage(blocks, available, size uint64) (storageUsage, error) {
	if blocks == 0 || size == 0 || available > blocks || blocks > math.MaxUint64/size {
		return storageUsage{}, capacityUnavailable
	}
	return storageUsage{blocks * size, available * size}, nil
}

func (l storageLimits) needsUsage(command string) bool {
	return (l.DiskLimit != 0 || l.BudgetMiB != 0) && (command == "init" || command == "backup" || command == "copy")
}
func (l storageLimits) blocked(m capacityReport) bool {
	if l.BudgetMiB > 0 && m.Used >= uint64(l.BudgetMiB)<<20 {
		return true
	}
	return (storageUsage{m.Total, m.Available}).reached(l.DiskLimit)
}
func (l storageLimits) check(ctx context.Context, r Repository, command string, rules []storageRule) error {
	if !l.needsUsage(command) {
		return nil
	}
	parents := 0
	if command == "init" && backend(r.Repo) == "sftp" {
		parents = initParents(r.Repo, rules)
	}
	m, err := r.measure(ctx, parents)
	if err != nil {
		return capacityUnavailable
	}
	if l.BudgetMiB > 0 && command != "init" && m.Objects == 0 {
		return capacityUnavailable
	}
	if l.blocked(m) {
		if l.BudgetMiB > 0 {
			return storageBudget
		}
		return storageFull
	}
	return nil
}

// Only fall back within the configured location. A child profile's
// generated folder can also be absent until its first enrolment.
func initParents(repo string, rules []storageRule) int {
	if len(rules) == 0 {
		return 0
	}
	p := rules[0]
	base := strings.TrimSuffix(repo, "/")
	for i := 0; i <= 2; i++ {
		if storageBinding(base) == p.Binding {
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

func (r Repository) measure(ctx context.Context, parents int) (capacityReport, error) {
	switch backend(r.Repo) {
	case "sftp":
		return sftpUsage(ctx, r.Repo, parents)
	case "s3":
		return r.objectUsage(ctx)
	case "local":
		u, err := volumeUsage(r.Repo)
		return capacityReport{Total: u.Total, Available: u.Available, Used: u.Total - u.Available}, err
	}
	return capacityReport{}, capacityUnavailable
}
func (r Repository) capacityVersion(limits storageLimits) string {
	return reviewDigest([]any{r.ID, r.Identity, r.Repo, r.expectedID(), limits})
}

// Destinations are measured through their configured SSH alias. Object
// listings always use one enrolled repository's prefix and credentials.
func (s *Service) measurementTarget(book storageBook, q Request) (Repository, storageLimits, int, error) {
	var r Repository
	var l storageLimits
	if q.Destination != "" {
		p, ok := book.profiles[q.Destination]
		if !ok || q.Target != "" || p.Changed || p.Version != q.Approval || p.Type != "sftp" {
			return r, l, 0, storageChanged
		}
		r.Repo = p.base
		l = p.Limits
		parents := 0
		if p.Root != "" {
			parents = 1
		}
		return r, l, parents, l.allow("ls")
	}
	t := s.registry()[q.Account]
	if t == nil || t.repo.Held != nil {
		return r, l, 0, denied
	}
	r = t.storageRepo()
	if q.Target != "" {
		var err error
		r, err = r.namedCopy(q.Target)
		if err != nil {
			return r, l, 0, missing
		}
	}
	l = effectiveLimits(matchesStorage(book.rules, r.Repo))
	kind := backend(r.Repo)
	if kind != "s3" && kind != "sftp" || q.Approval != r.capacityVersion(l) {
		return r, l, 0, storageChanged
	}
	return r, l, 0, l.allow("ls")
}
func (s *Service) measureStorage(ctx context.Context, book storageBook, q Request) (Result, error) {
	r, l, parents, err := s.measurementTarget(book, q)
	if err != nil {
		return Result{}, err
	}
	select {
	case s.reads <- struct{}{}:
		defer func() { <-s.reads }()
	default:
		return Result{}, busy
	}
	m, err := r.measure(ctx, parents)
	if err != nil || backend(r.Repo) == "s3" && m.Objects == 0 {
		return Result{}, capacityUnavailable
	}
	current, err := storageAt(configDir)
	if err != nil {
		return Result{}, storageUnknown
	}
	if _, _, _, err = s.measurementTarget(current, q); err != nil {
		return Result{}, err
	}
	m.Checked = time.Now()
	m.AtLimit = l.blocked(m)
	return Result{Capacity: &m}, nil
}
