package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

const storageFile = "storage-policies"

type storageMode string

const (
	storageActive   storageMode = "active"
	storageReadOnly storageMode = "readonly"
	storageDisabled storageMode = "disabled"
)

var (
	storageChanged      = refuse(http.StatusConflict, "destination changed. Refresh storage and check the selection")
	storageInUse        = refuse(http.StatusConflict, "this destination is in use by an account or a shared job")
	storagePaused       = refuse(http.StatusBadRequest, "destination is disabled")
	storageProtected    = refuse(http.StatusBadRequest, "destination is read-only")
	storageFull         = refuse(http.StatusBadRequest, "destination reached its disk limit")
	storageBudget       = refuse(http.StatusBadRequest, "repository reached its object storage budget")
	capacityUnavailable = refuse(http.StatusBadRequest, "Could not verify storage usage. Check the destination, credentials and provider support.")
	storageUnknown      = refuse(http.StatusBadRequest, "could not verify the destination")
	storageMismatch     = refuse(http.StatusBadRequest, "repository identity does not match the enrolled repository")
)

type storagePolicy struct {
	Name, Root             string
	Mode                   storageMode
	DiskLimit, Connections int
	LockDays               int   `json:",omitempty"`
	BudgetMiB              int64 `json:",omitempty"`
}

// Endpoints and credentials remain root-owned. The panel may select a
// configured root and create an isolated namespace underneath it.
type storageRule struct {
	storagePolicy
	Backend, Binding string
}
type storageUsage struct{ Total, Available uint64 }
type storageProfile struct {
	storagePolicy
	Available        bool
	Type, Version    string
	Changed          bool
	Usage            *storageUsage `json:",omitempty"`
	Limits           storageLimits
	Accounts, Groups int
	Address          string `json:",omitempty"`
	base             string
}

type storageBook struct {
	rules    map[string]storageRule
	profiles map[string]storageProfile
}

func backend(repo string) string {
	if filepath.IsAbs(repo) {
		return "local"
	}
	kind, _, _ := strings.Cut(repo, ":")
	return kind
}
func (p storagePolicy) valid(kind string) bool {
	return username.MatchString(p.Name) && (p.Root == "" || username.MatchString(p.Root) && p.Name != p.Root && p.Name != "local") &&
		(p.Mode == storageActive || p.Mode == storageDisabled || p.Mode == storageReadOnly) &&
		p.Connections >= 0 && p.Connections <= 64 && p.DiskLimit >= 0 && p.DiskLimit <= 100 && (p.DiskLimit == 0 || kind == "local" || kind == "sftp") &&
		p.LockDays >= 0 && p.LockDays <= 36500 && (p.LockDays == 0 || kind == "s3") &&
		p.BudgetMiB >= 0 && p.BudgetMiB <= 1<<32 && (p.BudgetMiB == 0 || kind == "s3")
}

func storageBinding(path string) string { return reviewDigest(strings.TrimSuffix(path, "/")) }
func configuredStorage(dir string) (map[string]storageRule, error) {
	rules := map[string]storageRule{}
	file := filepath.Join(dir, storageFile)
	if err := private(file, false); errors.Is(err, os.ErrNotExist) {
		return rules, nil
	} else if err != nil {
		return nil, err
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if readJSON(f, &rules) != nil || rules == nil {
		return nil, invalid
	}
	seen := map[string]bool{}
	for name, p := range rules {
		if !slices.Contains([]string{"local", "sftp", "s3", "b2", "azure", "gs"}, p.Backend) || name != p.Name || !p.valid(p.Backend) || !digest.MatchString(p.Binding) || seen[p.Binding] {
			return nil, invalid
		}
		seen[p.Binding] = true
	}
	return rules, nil
}

func storageAt(dir string) (storageBook, error) {
	var book storageBook
	roots, err := storageRoots(dir)
	if err != nil {
		return book, err
	}
	book.rules, err = configuredStorage(dir)
	if err != nil {
		return book, err
	}
	book.profiles = map[string]storageProfile{}
	for name, base := range roots {
		p := storagePolicy{Name: name, Mode: storageActive}
		book.profiles[name] = storageProfile{storagePolicy: p, Type: backend(base), base: strings.TrimSuffix(base, "/")}
	}
	for name, r := range book.rules {
		base := strings.TrimSuffix(roots[name], "/")
		if r.Root != "" {
			if _, conflict := roots[name]; conflict {
				return book, invalid
			}
			base = storageChild(roots[r.Root], name)
		}
		changed := base == "" || r.Binding != storageBinding(base) || r.Backend != backend(base)
		book.profiles[name] = storageProfile{storagePolicy: r.storagePolicy, Type: r.Backend, base: base, Changed: changed}
	}
	for name, p := range book.profiles {
		if p.Root != "" && book.profiles[p.Root].Changed {
			p.Changed = true
		}
		p.Limits = effectiveLimits(matchesStorage(book.rules, p.base))
		p.Available = book.available(p)
		p.Version = reviewDigest([]any{p.storagePolicy, p.base, p.Changed, p.Limits})
		book.profiles[name] = p
	}
	return book, nil
}

func storageChild(base, name string) string {
	if base == "" {
		return ""
	}
	return strings.TrimSuffix(base, "/") + "/thebackup-" + name
}
func (b storageBook) available(p storageProfile) bool {
	return !p.Changed && !p.Limits.Disabled && !p.Limits.ReadOnly && p.Mode == storageActive && (p.Root == "" || b.profiles[p.Root].Mode == storageActive)
}
func profilesAt(dir string) (map[string]string, error) {
	book, err := storageAt(dir)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for label, p := range book.profiles {
		if book.available(p) {
			out[label] = p.base
		}
	}
	return out, nil
}

func volumeUsage(base string) (storageUsage, error) {
	if !filepath.IsAbs(base) {
		return storageUsage{}, invalid
	}
	for {
		st, err := os.Lstat(base)
		if errors.Is(err, os.ErrNotExist) && base != "/" {
			base = filepath.Dir(base)
			continue
		}
		if err != nil || !st.IsDir() {
			return storageUsage{}, storageUnknown
		}
		var fs syscall.Statfs_t
		if syscall.Statfs(base, &fs) != nil || fs.Blocks == 0 || fs.Bsize <= 0 || uint64(fs.Bavail) > uint64(fs.Blocks) {
			return storageUsage{}, storageUnknown
		}
		return blockUsage(uint64(fs.Blocks), uint64(fs.Bavail), uint64(fs.Bsize))
	}
}

func (u storageUsage) reached(limit int) bool {
	if limit == 0 {
		return false
	}
	if u.Total == 0 || u.Available > u.Total {
		return true
	}
	// Round the threshold up without multiplying the entire volume by 100.
	threshold := u.Total/100*uint64(limit) + (u.Total%100*uint64(limit)+99)/100
	return u.Total-u.Available >= threshold
}

func (p storageLimits) allow(command string) error {
	if p.Disabled {
		return storagePaused
	}
	if p.ReadOnly {
		switch command {
		case "snapshots", "cat", "stats", "ls", "diff", "dump", "restore", "check":
			return nil
		default:
			return storageProtected
		}
	}
	return nil
}

// Match configured paths by component, including ancestor limits on
// nested profiles. The opaque binding survives removal of a root alias.
func matchesStorage(rules map[string]storageRule, repo string) []storageRule {
	if len(rules) == 0 {
		return nil
	}
	var result []storageRule
	for base := strings.TrimSuffix(repo, "/"); base != ""; {
		stamp := storageBinding(base)
		for _, p := range rules {
			if p.Binding == stamp {
				result = append(result, p)
			}
		}
		i := strings.LastIndexByte(base, '/')
		if i <= 0 {
			break
		}
		base = base[:i]
	}
	return result
}

func (r Repository) storageArgs(ctx context.Context, args []string) ([]string, error) {
	if r.historyOnly {
		if len(args) == 0 || !slices.Contains([]string{"cat", "snapshots", "ls", "dump"}, args[0]) {
			return nil, storageProtected
		}
		if !slices.Contains(args, "--no-lock") {
			args = slices.Insert(args, 1, "--no-lock")
		}
	}
	if filepath.Dir(r.Key) != configDir || r.ID == "thebackup-config" {
		return args, nil
	}
	rules, err := configuredStorage(configDir)
	if err != nil {
		return nil, storageUnknown
	}
	if len(rules) == 0 {
		return args, nil
	}
	var options []string
	target := matchesStorage(rules, r.Repo)
	limits, err := accessRules(target, args[0])
	if err != nil {
		return nil, err
	}
	readonly := limits.ReadOnly
	if args[0] == "copy" || args[0] == "init" {
		for _, kv := range r.Env {
			if source, ok := strings.CutPrefix(kv, "RESTIC_FROM_REPOSITORY="); ok {
				for _, p := range matchesStorage(rules, source) {
					if p.Mode == storageDisabled {
						return nil, storagePaused
					}
					if p.Mode == storageReadOnly {
						// Only the offline, held-account rebuild copies from a
						// read-only source into a brand new local repository.
						if r.Held == nil || !filepath.IsAbs(r.Repo) {
							return nil, storageProtected
						}
						readonly = true
					}
				}
			}
		}
	}
	if limits.LockDays > 0 {
		if _, err = r.checkCompliance(ctx); err != nil {
			return nil, err
		}
	}
	if err = limits.check(ctx, r, args[0], target); err != nil {
		return nil, err
	}
	if readonly && !slices.Contains(args, "--no-lock") {
		options = append(options, "--no-lock")
	}
	if connections := limits.Connections; connections > 0 {
		options = append(options, "-o", backend(r.Repo)+".connections="+strconv.Itoa(connections))
	}
	if len(options) == 0 {
		return args, nil
	}
	return slices.Insert(args, 1, options...), nil
}
