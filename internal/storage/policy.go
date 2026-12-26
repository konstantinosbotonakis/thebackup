package storage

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

	"thebackup/internal/account"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

const File = "storage-policies"

type storageMode string

const (
	Active   storageMode = "active"
	ReadOnly storageMode = "readonly"
	Disabled storageMode = "disabled"
)

var (
	InUse               = refuse.New(http.StatusConflict, "this destination is in use by an account or a shared job")
	Paused              = refuse.New(http.StatusBadRequest, "destination is disabled")
	Protected           = refuse.New(http.StatusBadRequest, "destination is read-only")
	Full                = refuse.New(http.StatusBadRequest, "destination reached its disk limit")
	Budget              = refuse.New(http.StatusBadRequest, "repository reached its object storage budget")
	CapacityUnavailable = refuse.New(http.StatusBadRequest, "Could not verify storage usage. Check the destination, credentials and provider support.")
	Mismatch            = refuse.New(http.StatusBadRequest, "repository identity does not match the enrolled repository")
)

type Policy struct {
	Name, Root             string
	Mode                   storageMode
	DiskLimit, Connections int
	LockDays               int   `json:",omitempty"`
	BudgetMiB              int64 `json:",omitempty"`
}

// Endpoints and credentials remain root-owned. The panel may select a
// configured root and create an isolated namespace underneath it.
type Rule struct {
	Policy
	Backend, Binding string
}
type storageUsage struct{ Total, Available uint64 }
type Profile struct {
	Policy
	Available        bool
	Type, Version    string
	Changed          bool
	Usage            *storageUsage `json:",omitempty"`
	Limits           Limits
	Accounts, Groups int
	Address          string `json:",omitempty"`
	Region           string `json:",omitempty"`
	Base             string `json:"-"`
}

type Book struct {
	Rules    map[string]Rule
	Profiles map[string]Profile
}

func Backend(repo string) string {
	if filepath.IsAbs(repo) {
		return "local"
	}
	kind, _, _ := strings.Cut(repo, ":")
	return kind
}
func (p Policy) Valid(kind string) bool {
	return system.Username.MatchString(p.Name) && (p.Root == "" || system.Username.MatchString(p.Root) && p.Name != p.Root && p.Name != "local") &&
		(p.Mode == Active || p.Mode == Disabled || p.Mode == ReadOnly) &&
		p.Connections >= 0 && p.Connections <= 64 && p.DiskLimit >= 0 && p.DiskLimit <= 100 && (p.DiskLimit == 0 || kind == "local" || kind == "sftp") &&
		p.LockDays >= 0 && p.LockDays <= 36500 && (p.LockDays == 0 || kind == "s3") &&
		p.BudgetMiB >= 0 && p.BudgetMiB <= 1<<32 && (p.BudgetMiB == 0 || kind == "s3")
}

func Binding(path string) string { return system.ReviewDigest(strings.TrimSuffix(path, "/")) }
func ConfiguredStorage(dir string) (map[string]Rule, error) {
	rules := map[string]Rule{}
	file := filepath.Join(dir, File)
	if err := system.Private(file, false); errors.Is(err, os.ErrNotExist) {
		return rules, nil
	} else if err != nil {
		return nil, err
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if system.ReadJSON(f, &rules) != nil || rules == nil {
		return nil, refuse.Invalid
	}
	seen := map[string]bool{}
	for name, p := range rules {
		if !slices.Contains([]string{"local", "sftp", "s3", "b2", "azure", "gs"}, p.Backend) || name != p.Name || !p.Valid(p.Backend) || !system.Digest.MatchString(p.Binding) || seen[p.Binding] {
			return nil, refuse.Invalid
		}
		seen[p.Binding] = true
	}
	return rules, nil
}

func At(dir string) (Book, error) {
	var book Book
	roots, err := account.StorageRoots(dir)
	if err != nil {
		return book, err
	}
	book.Rules, err = ConfiguredStorage(dir)
	if err != nil {
		return book, err
	}
	book.Profiles = map[string]Profile{}
	for name, base := range roots {
		p := Policy{Name: name, Mode: Active}
		book.Profiles[name] = Profile{Policy: p, Type: Backend(base), Base: strings.TrimSuffix(base, "/")}
	}
	for name, r := range book.Rules {
		base := strings.TrimSuffix(roots[name], "/")
		if r.Root != "" {
			if _, conflict := roots[name]; conflict {
				return book, refuse.Invalid
			}
			base = Child(roots[r.Root], name)
		}
		changed := base == "" || r.Binding != Binding(base) || r.Backend != Backend(base)
		book.Profiles[name] = Profile{Policy: r.Policy, Type: r.Backend, Base: base, Changed: changed}
	}
	for name, p := range book.Profiles {
		if p.Root != "" && book.Profiles[p.Root].Changed {
			p.Changed = true
		}
		p.Limits = EffectiveLimits(MatchesStorage(book.Rules, p.Base))
		p.Available = book.Available(p)
		p.Version = system.ReviewDigest([]any{p.Policy, p.Base, p.Changed, p.Limits})
		book.Profiles[name] = p
	}
	return book, nil
}

func Child(base, name string) string {
	if base == "" {
		return ""
	}
	return strings.TrimSuffix(base, "/") + "/thebackup-" + name
}
func (b Book) Available(p Profile) bool {
	return !p.Changed && !p.Limits.Disabled && !p.Limits.ReadOnly && p.Mode == Active && (p.Root == "" || b.Profiles[p.Root].Mode == Active)
}
func ProfilesAt(dir string) (map[string]string, error) {
	book, err := At(dir)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for label, p := range book.Profiles {
		if book.Available(p) {
			out[label] = p.Base
		}
	}
	return out, nil
}

func VolumeUsage(base string) (storageUsage, error) {
	if !filepath.IsAbs(base) {
		return storageUsage{}, refuse.Invalid
	}
	for {
		st, err := os.Lstat(base)
		if errors.Is(err, os.ErrNotExist) && base != "/" {
			base = filepath.Dir(base)
			continue
		}
		if err != nil || !st.IsDir() {
			return storageUsage{}, refuse.StorageUnknown
		}
		var fs syscall.Statfs_t
		if syscall.Statfs(base, &fs) != nil || fs.Blocks == 0 || fs.Bsize <= 0 || uint64(fs.Bavail) > uint64(fs.Blocks) {
			return storageUsage{}, refuse.StorageUnknown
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

func (p Limits) Allow(command string) error {
	if p.Disabled {
		return Paused
	}
	if p.ReadOnly {
		switch command {
		case "snapshots", "cat", "stats", "ls", "diff", "dump", "restore", "check":
			return nil
		default:
			return Protected
		}
	}
	return nil
}

// Match configured paths by component, including ancestor limits on
// nested profiles. The opaque binding survives removal of a root alias.
func MatchesStorage(rules map[string]Rule, repo string) []Rule {
	if len(rules) == 0 {
		return nil
	}
	var result []Rule
	for base := strings.TrimSuffix(repo, "/"); base != ""; {
		stamp := Binding(base)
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

func (r Repository) StorageArgs(ctx context.Context, args []string) ([]string, error) {
	if r.HistoryOnly {
		if len(args) == 0 || !slices.Contains([]string{"cat", "snapshots", "ls", "dump"}, args[0]) {
			return nil, Protected
		}
		if !slices.Contains(args, "--no-lock") {
			args = slices.Insert(args, 1, "--no-lock")
		}
	}
	if filepath.Dir(r.Key) != system.ConfigDir || r.ID == "thebackup-config" {
		return args, nil
	}
	rules, err := ConfiguredStorage(system.ConfigDir)
	if err != nil {
		return nil, refuse.StorageUnknown
	}
	if len(rules) == 0 {
		return args, nil
	}
	var options []string
	target := MatchesStorage(rules, r.Repo)
	limits, err := AccessRules(target, args[0])
	if err != nil {
		return nil, err
	}
	readonly := limits.ReadOnly
	if args[0] == "copy" || args[0] == "init" {
		for _, kv := range r.Env {
			if source, ok := strings.CutPrefix(kv, "RESTIC_FROM_REPOSITORY="); ok {
				for _, p := range MatchesStorage(rules, source) {
					if p.Mode == Disabled {
						return nil, Paused
					}
					if p.Mode == ReadOnly {
						// Only the offline, held-account rebuild copies from a
						// read-only source into a brand new local repository.
						if r.Held == nil || !filepath.IsAbs(r.Repo) {
							return nil, Protected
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
		options = append(options, "-o", Backend(r.Repo)+".connections="+strconv.Itoa(connections))
	}
	if len(options) == 0 {
		return args, nil
	}
	return slices.Insert(args, 1, options...), nil
}
