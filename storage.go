package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

type storageBindingView struct {
	Account, Label, Type, Destination string
	Pinned, Open                      bool
	Limits                            storageLimits
	Version                           string
	Held                              bool
	Address                           string
}

type storageView struct {
	Profiles     []storageProfile
	Repositories []storageBindingView
}
type storageCheck struct {
	Pinned     bool
	Points     int
	Latest     time.Time
	Referenced int64
}

// Enrolment changes to replicas and reseller grants share one lock.
// Publish each complete immutable configuration to concurrent readers.
func (t *Tenant) storageRepo() Repository {
	r := t.repo
	if a := t.storage.Load(); a != nil {
		r.Account = *a
	}
	return r
}

func (r Repository) expectedID() string {
	return r.RepositoryIDs[strings.TrimSuffix(filepath.Base(r.Key), ".key")]
}
func (r Repository) readIdentity(ctx context.Context) (string, error) {
	var out bounded
	if err := r.run(ctx, r.Work, &out, "cat", "config", "--no-lock", "--no-cache"); err != nil {
		return "", err
	}
	var info struct{ ID string }
	if json.Unmarshal(out.Bytes(), &info) != nil || !digest.MatchString(info.ID) {
		return "", storageUnknown
	}
	return info.ID, nil
}
func (r Repository) verifyIdentity(ctx context.Context) error {
	id, err := r.readIdentity(ctx)
	if err != nil {
		return err
	}
	if expected := r.expectedID(); expected != "" && expected != id {
		return storageMismatch
	}
	return nil
}
func (r Repository) checkWrite(ctx context.Context, command string) error {
	if _, err := r.storageArgs(ctx, []string{command}); err != nil {
		return err
	}
	if r.expectedID() == "" {
		return nil
	}
	return r.verifyIdentity(ctx)
}

func (r Repository) initStorage(ctx context.Context, copyParams bool) (string, error) {
	var out bounded
	args := []string{"init", "--json"}
	if copyParams {
		args = append(args, "--copy-chunker-params")
	}
	if err := r.run(ctx, r.Work, &out, args...); err != nil {
		return "", err
	}
	var info struct{ ID string }
	if json.Unmarshal(out.Bytes(), &info) != nil || !digest.MatchString(info.ID) {
		return "", storageUnknown
	}
	return info.ID, nil
}
func (r Repository) inspectStorage(ctx context.Context) (storageCheck, error) {
	var result storageCheck
	if err := r.verifyIdentity(ctx); err != nil {
		return result, err
	}
	pts, err := r.readPoints(ctx, true)
	if err != nil {
		return result, err
	}
	for _, pt := range pts {
		if pt.Archive != nil && pt.Archive.Snapshot == "" {
			return result, archiveIncomplete
		}
	}
	var out bounded
	if err = r.run(ctx, r.Work, &out, "stats", "--mode", "raw-data", "--json", "--no-lock", "--no-cache"); err != nil {
		return result, err
	}
	var stats struct {
		Size *int64 `json:"total_size"`
	}
	if json.Unmarshal(out.Bytes(), &stats) != nil || stats.Size == nil || *stats.Size < 0 {
		return result, storageUnknown
	}
	result = storageCheck{Pinned: r.expectedID() != "", Points: len(pts), Referenced: *stats.Size}
	if len(pts) > 0 {
		result.Latest = pts[0].Time
	}
	return result, nil
}

func (s *Service) storageView(book storageBook) storageView {
	var v storageView
	for _, g := range s.groups.snapshot() {
		if p, ok := book.profiles[g.Enrol]; ok {
			p.Groups++
			book.profiles[g.Enrol] = p
		}
	}
	location := func(repo string) string {
		destination := ""
		longest := 0
		for name, p := range book.profiles {
			if p.base != "" && inside(p.base, repo) {
				p.Accounts++
				book.profiles[name] = p
				if len(p.base) > longest {
					destination = name
					longest = len(p.base)
				}
			}
		}
		return destination
	}
	add := func(r Repository, label string) {
		row := storageBindingView{Account: r.Name, Label: label, Type: backend(r.Repo), Pinned: r.expectedID() != "", Open: r.Open, Held: r.Held != nil, Destination: location(r.Repo), Address: shownAddress(r.Repo)}
		row.Limits = effectiveLimits(matchesStorage(book.rules, r.Repo))
		row.Version = r.capacityVersion(row.Limits)
		v.Repositories = append(v.Repositories, row)
	}
	tenants := s.registry()
	for _, name := range slices.Sorted(maps.Keys(tenants)) {
		r := tenants[name].storageRepo()
		// Retired repositories still use their storage profile. Never detach
		// its limits just because it has no active account.
		for _, old := range r.History {
			location(old.Repo)
			for _, cp := range old.Copies {
				location(cp.Repo)
			}
		}
		add(r, "")
		for _, cp := range r.Copies {
			add(r.secondary(cp), cp.Label)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(book.profiles)) {
		p := book.profiles[name]
		p.Address = shownAddress(p.base)
		if p.Type == "local" && !p.Changed && !p.Limits.Disabled {
			if usage, err := volumeUsage(p.base); err == nil {
				p.Usage = &usage
			}
		}
		v.Profiles = append(v.Profiles, p)
	}
	return v
}

func (s *Service) editStorage(book storageBook, q Request) error {
	if q.Profile == nil {
		return invalid
	}
	p := *q.Profile
	current, exists := book.profiles[p.Name]
	if q.Action == "removeStorage" {
		if !exists || current.Root == "" {
			return invalid
		}
		if current.LockDays != 0 {
			return lockReview
		}
		if current.Changed || q.Approval != current.Version {
			return storageChanged
		}
		for _, entry := range s.storageView(book).Profiles {
			if entry.Name == p.Name && (entry.Groups != 0 || entry.Accounts != 0) {
				return storageInUse
			}
		}
		delete(book.rules, p.Name)
	} else {
		var base string
		if exists {
			if current.Changed || q.Approval != current.Version || p.Root != current.Root {
				return storageChanged
			}
			base = current.base
		} else {
			parent, ok := book.profiles[p.Root]
			if !ok || parent.Root != "" || !book.available(parent) || q.Approval != parent.Version {
				return storageChanged
			}
			base = storageChild(parent.base, p.Name)
		}
		if !validRepo(base) || !p.valid(backend(base)) {
			return invalid
		}
		if p.DiskLimit > 0 && backend(base) == "sftp" {
			if _, err := parseSFTP(base); err != nil {
				return invalid
			}
		}
		if p.LockDays < current.LockDays || p.LockDays > current.LockDays && q.Confirmation != lockConfirmation(p) {
			return lockReview
		}
		if p.BudgetMiB > 0 || p.LockDays > 0 {
			if _, _, err := objectLocation(base); err != nil {
				return invalid
			}
		}
		for name, other := range book.profiles {
			if name != p.Name && other.base == base {
				return invalid
			}
		}
		// Workers read policy at each repository operation. Do not
		// split a running backup, replica or retention across modes.
		for _, t := range s.registry() {
			r := t.storageRepo()
			uses := inside(base, r.Repo) || slices.ContainsFunc(r.Copies, func(cp Replica) bool { return inside(base, cp.Repo) })
			if uses && slices.ContainsFunc(t.view().Jobs, func(j Job) bool { return j.State == "Running" }) {
				return busy
			}
		}
		book.rules[p.Name] = storageRule{p, backend(base), storageBinding(base)}
	}
	return writeJSON(filepath.Join(configDir, storageFile), book.rules)
}

// No arbitrary paths, hosts or backend options come from the panel.
func prepareStorage(base string) error {
	if !filepath.IsAbs(base) {
		return nil
	}
	if !inside(filepath.Join(dataDir, "repositories"), base) {
		for _, reserved := range []string{configDir, dataDir, "/proc", "/sys", "/dev", "/run"} {
			if inside(reserved, base) || inside(base, reserved) {
				return invalid
			}
		}
	}
	for p := base; p != "/"; p = filepath.Dir(p) {
		st, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !st.IsDir() || st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != 0 {
			return storageUnknown
		}
	}
	if err := os.MkdirAll(base, 0700); err != nil {
		return storageUnknown
	}
	return nil
}

// currentAccount reloads the configuration before a change to its storage.
func (t *Tenant) currentAccount(name string) (Account, error) {
	a, err := loadAccount(name)
	if err != nil || a.Held != nil || a.ID != t.repo.ID || a.Identity != t.repo.Identity {
		return a, denied
	}
	if a.Directory != "" {
		if checkDirectory(a.Directory, a.Repo) != nil {
			return a, denied
		}
	} else if who, _, err := identify(a.Name); err != nil || who != a.Identity {
		return a, denied
	}
	return a, nil
}

func (s *Service) attachStorage(ctx context.Context, t *Tenant, book storageBook, q Request) error {
	p, ok := book.profiles[q.Destination]
	if !ok || p.Version != q.Approval || !book.available(p) {
		return storageChanged
	}
	if !username.MatchString(q.Target) {
		return invalid
	}
	a, err := t.currentAccount(q.Account)
	if err != nil {
		return err
	}
	if inside(p.base, a.Repo) {
		return storageInUse
	}
	for _, cp := range a.Copies {
		if cp.Label == q.Target || inside(p.base, cp.Repo) {
			return storageInUse
		}
	}
	dest := p.base + "/" + a.Name + "-" + token()
	if a.Directory != "" && validDirectory(a.Directory, dest) != nil {
		return invalid
	}
	if err = prepareStorage(p.base); err != nil {
		return err
	}
	next, err := initialiseCopy(ctx, a, q.Target, dest, q.Encrypted)
	if err != nil {
		return err
	}
	t.storage.Store(&next)
	return nil
}

func (s *Service) storageAction(ctx context.Context, q Request, uid uint32) (Result, error) {
	var result Result
	if uid != 0 {
		return result, denied
	}
	write := q.Action == "saveStorage" || q.Action == "removeStorage" || q.Action == "attachStorage" || q.Action == "encryptStorage" || q.Action == "bringBack" || q.Action == "probeLocation" || q.Action == "saveLocation" || q.Action == "removeLocation"
	if write {
		lock, err := acquire("enrol.lock")
		// Accounts come back one after another. Wait for the previous one.
		for q.Action == "bringBack" && errors.Is(err, busy) && pause(ctx) {
			lock, err = acquire("enrol.lock")
		}
		if err != nil {
			return result, err
		}
		defer lock.Close()
	}
	book, err := storageAt(configDir)
	if err != nil {
		return result, storageUnknown
	}
	switch q.Action {
	case "storageCapacity":
		return s.measureStorage(ctx, book, q)
	case "storage":
		view := s.storageView(book)
		result.Storage = &view
		return result, nil
	case "saveStorage", "removeStorage":
		s.queueMu.Lock()
		defer s.queueMu.Unlock()
		return result, s.editStorage(book, q)
	case "probeLocation":
		if q.Location == nil {
			return result, invalid
		}
		result.LocationCheck, err = q.Location.probe(ctx)
		return result, err
	case "saveLocation":
		if q.Location == nil {
			return result, invalid
		}
		return result, s.saveLocation(ctx, book, *q.Location)
	case "removeLocation":
		s.queueMu.Lock()
		defer s.queueMu.Unlock()
		return result, s.removeLocation(book, q)
	case "findAccounts", "readFound", "bringBack":
		p, ok := book.profiles[q.Destination]
		if !ok || p.Changed || p.base == "" {
			return result, storageChanged
		}
		command := "snapshots"
		if q.Action == "bringBack" {
			command = "key"
		}
		if err = p.Limits.allow(command); err != nil {
			return result, err
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		switch q.Action {
		case "findAccounts":
			result.Found, err = s.findAccounts(ctx, p.base)
		case "bringBack":
			err = s.bringBack(ctx, p.base, q)
		default:
			// The panel reads several accounts at once. Let them take turns.
			select {
			case s.reads <- struct{}{}:
			case <-ctx.Done():
				return result, busy
			}
			defer func() { <-s.reads }()
			var one *foundAccount
			if one, err = readFound(ctx, p.base, q); err == nil {
				result.Found = []foundAccount{*one}
			}
		}
		return result, err
	case "checkStorage", "attachStorage", "encryptStorage", "copyPoints", "lockedSets":
		t := s.registry()[q.Account]
		if t == nil || t.repo.Held != nil {
			return result, denied
		}
		t.mu.Lock()
		if t.retired || t.managing || t.cancel != nil || write && t.state.active() {
			t.mu.Unlock()
			return result, busy
		}
		t.managing = true
		t.mu.Unlock()
		defer func() { t.mu.Lock(); t.managing = false; t.mu.Unlock(); s.signal() }()
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		if q.Action == "attachStorage" {
			return result, s.attachStorage(ctx, t, book, q)
		}
		if q.Action == "encryptStorage" {
			return result, s.encryptStorage(ctx, t, q)
		}
		r := t.storageRepo()
		if q.Target != "" || q.Action == "copyPoints" {
			r, err = r.namedCopy(q.Target)
			if err != nil {
				return result, err
			}
		}
		if err := private(r.Key, false); err != nil {
			return result, storageUnknown
		}
		select {
		case s.reads <- struct{}{}:
			defer func() { <-s.reads }()
		default:
			return result, busy
		}
		if q.Action == "lockedSets" {
			limits := effectiveLimits(matchesStorage(book.rules, r.Repo))
			if q.Approval != r.capacityVersion(limits) {
				return result, storageChanged
			}
			report, err := r.protectedHistory(ctx, q.ID)
			if err != nil {
				return result, err
			}
			current, err := r.objectLimits()
			if err != nil || current != limits {
				return result, storageChanged
			}
			result.Protected = &report
			return result, nil
		}
		if q.Action == "copyPoints" {
			if err = r.verifyIdentity(ctx); err != nil {
				return result, err
			}
			result.CopyPoints, err = r.readPoints(ctx, true)
			return result, err
		}
		report, err := r.inspectStorage(ctx)
		if err != nil {
			if errors.Is(err, storageMismatch) || errors.Is(err, storagePaused) || errors.Is(err, archiveIncomplete) {
				return result, err
			}
			return result, storageUnknown
		}
		result.StorageCheck = &report
		return result, nil
	}
	return result, invalid
}
