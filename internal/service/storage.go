package service

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// Enrolment changes to replicas and reseller grants share one lock.
// Publish each complete immutable configuration to concurrent readers.
func (t *Tenant) storageRepo() storage.Repository {
	r := t.repo
	if a := t.storage.Load(); a != nil {
		r.Account = *a
	}
	return r
}

func (s *Service) storageView(book storage.Book) storage.View {
	var v storage.View
	for _, g := range s.groups.snapshot() {
		if p, ok := book.Profiles[g.Enrol]; ok {
			p.Groups++
			book.Profiles[g.Enrol] = p
		}
	}
	location := func(repo string) string {
		destination := ""
		longest := 0
		for name, p := range book.Profiles {
			if p.Base != "" && system.Inside(p.Base, repo) {
				p.Accounts++
				book.Profiles[name] = p
				if len(p.Base) > longest {
					destination = name
					longest = len(p.Base)
				}
			}
		}
		return destination
	}
	add := func(r storage.Repository, label string) {
		row := storage.BindingView{Account: r.Name, Label: label, Type: storage.Backend(r.Repo), Pinned: r.ExpectedID() != "", Open: r.Open, Held: r.Held != nil, Destination: location(r.Repo), Address: storage.ShownAddress(r.Repo)}
		row.Limits = storage.EffectiveLimits(storage.MatchesStorage(book.Rules, r.Repo))
		row.Version = r.CapacityVersion(row.Limits)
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
			add(r.Secondary(cp), cp.Label)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(book.Profiles)) {
		p := book.Profiles[name]
		p.Address = storage.ShownAddress(p.Base)
		v.Profiles = append(v.Profiles, p)
	}
	return v
}

// measureLocal asks each disk for its space. A network mount whose server is
// gone never answers, so nothing else may wait for this.
func measureLocal(v *storage.View) {
	for i := range v.Profiles {
		p := &v.Profiles[i]
		if p.Type != "local" || p.Changed || p.Limits.Disabled {
			continue
		}
		if usage, err := storage.VolumeUsage(p.Base); err == nil {
			p.Usage = &usage
		}
	}
}

func (s *Service) editStorage(book storage.Book, q Request) error {
	if q.Profile == nil {
		return refuse.Invalid
	}
	p := *q.Profile
	current, exists := book.Profiles[p.Name]
	if q.Action == "removeStorage" {
		if !exists || current.Root == "" {
			return refuse.Invalid
		}
		if len(s.damaged) > 0 {
			return damagedMayUseThis
		}
		if current.LockDays != 0 {
			return storage.LockReview
		}
		if current.Changed || q.Approval != current.Version {
			return refuse.StorageChanged
		}
		for _, entry := range s.storageView(book).Profiles {
			if entry.Name == p.Name && (entry.Groups != 0 || entry.Accounts != 0) {
				return storage.InUse
			}
		}
		delete(book.Rules, p.Name)
	} else {
		var base string
		if exists {
			if current.Changed || q.Approval != current.Version || p.Root != current.Root {
				return refuse.StorageChanged
			}
			base = current.Base
		} else {
			parent, ok := book.Profiles[p.Root]
			if !ok || parent.Root != "" || !book.Available(parent) || q.Approval != parent.Version {
				return refuse.StorageChanged
			}
			base = storage.Child(parent.Base, p.Name)
		}
		if !system.ValidRepo(base) || !p.Valid(storage.Backend(base)) {
			return refuse.Invalid
		}
		if p.DiskLimit > 0 && storage.Backend(base) == "sftp" {
			if _, err := storage.ParseSFTP(base); err != nil {
				return refuse.Invalid
			}
		}
		if p.LockDays < current.LockDays || p.LockDays > current.LockDays && q.Confirmation != storage.LockConfirmation(p) {
			return storage.LockReview
		}
		if p.BudgetMiB > 0 || p.LockDays > 0 {
			if _, _, err := storage.ObjectLocation(base); err != nil {
				return refuse.Invalid
			}
		}
		for name, other := range book.Profiles {
			if name != p.Name && other.Base == base {
				return refuse.Invalid
			}
		}
		// Workers read policy at each repository operation. Do not
		// split a running backup, replica or retention across modes.
		for _, t := range s.registry() {
			r := t.storageRepo()
			uses := system.Inside(base, r.Repo) || slices.ContainsFunc(r.Copies, func(cp account.Replica) bool { return system.Inside(base, cp.Repo) })
			if uses && slices.ContainsFunc(t.view().Jobs, func(j job.Job) bool { return j.State == "Running" }) {
				return refuse.Busy
			}
		}
		book.Rules[p.Name] = storage.Rule{Policy: p, Backend: storage.Backend(base), Binding: storage.Binding(base)}
	}
	return system.WriteJSON(filepath.Join(system.ConfigDir, storage.File), book.Rules)
}

// currentAccount reloads the configuration before a change to its storage.
func (t *Tenant) currentAccount(name string) (account.Account, error) {
	a, err := account.LoadAccount(name)
	if err != nil || a.Held != nil || a.ID != t.repo.ID || a.Identity != t.repo.Identity {
		return a, refuse.Denied
	}
	if a.Directory != "" {
		if system.CheckDirectory(a.Directory, a.Repo) != nil {
			return a, refuse.Denied
		}
	} else if who, _, err := account.Identify(a.Name); err != nil || who != a.Identity {
		return a, refuse.Denied
	}
	return a, nil
}

func (s *Service) attachStorage(ctx context.Context, t *Tenant, book storage.Book, q Request) error {
	p, ok := book.Profiles[q.Destination]
	if !ok || p.Version != q.Approval || !book.Available(p) {
		return refuse.StorageChanged
	}
	if !system.Username.MatchString(q.Target) {
		return refuse.Invalid
	}
	a, err := t.currentAccount(q.Account)
	if err != nil {
		return err
	}
	if system.Inside(p.Base, a.Repo) {
		return storage.InUse
	}
	for _, cp := range a.Copies {
		if cp.Label == q.Target || system.Inside(p.Base, cp.Repo) {
			return storage.InUse
		}
	}
	dest := p.Base + "/" + a.Name + "-" + system.Token()
	if a.Directory != "" && system.ValidDirectory(a.Directory, dest) != nil {
		return refuse.Invalid
	}
	if err = storage.PrepareStorage(p.Base); err != nil {
		return err
	}
	next, err := storage.InitialiseCopy(ctx, a, q.Target, dest, q.Encrypted)
	if err != nil {
		return err
	}
	t.storage.Store(&next)
	return nil
}

func (s *Service) storageAction(ctx context.Context, q Request, uid uint32) (Result, error) {
	var result Result
	if uid != 0 {
		return result, refuse.Denied
	}
	write := q.Action == "saveStorage" || q.Action == "removeStorage" || q.Action == "attachStorage" || q.Action == "encryptStorage" || q.Action == "bringBack" || q.Action == "probeLocation" || q.Action == "saveLocation" || q.Action == "removeLocation"
	if write {
		lock, err := system.Acquire("enrol.lock")
		// Accounts come back one after another. Wait for the previous one.
		for q.Action == "bringBack" && errors.Is(err, refuse.Busy) && system.Pause(ctx) {
			lock, err = system.Acquire("enrol.lock")
		}
		if err != nil {
			return result, err
		}
		defer lock.Close()
	}
	book, err := storage.At(system.ConfigDir)
	if err != nil {
		return result, refuse.StorageUnknown
	}
	switch q.Action {
	case "storageCapacity":
		return s.measureStorage(ctx, book, q)
	case "storage":
		view := s.storageView(book)
		measureLocal(&view)
		result.Storage = &view
		return result, nil
	case "saveStorage", "removeStorage":
		s.queueMu.Lock()
		defer s.queueMu.Unlock()
		return result, s.editStorage(book, q)
	case "probeLocation":
		if q.Location == nil {
			return result, refuse.Invalid
		}
		result.LocationCheck, err = q.Location.Probe(ctx)
		return result, err
	case "saveLocation":
		if q.Location == nil {
			return result, refuse.Invalid
		}
		return result, s.saveLocation(ctx, book, *q.Location)
	case "removeLocation":
		s.queueMu.Lock()
		defer s.queueMu.Unlock()
		return result, s.removeLocation(book, q)
	case "findAccounts", "readFound", "bringBack":
		p, ok := book.Profiles[q.Destination]
		if !ok || p.Changed || p.Base == "" {
			return result, refuse.StorageChanged
		}
		command := "snapshots"
		if q.Action == "bringBack" {
			command = "key"
		}
		if err = p.Limits.Allow(command); err != nil {
			return result, err
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		switch q.Action {
		case "findAccounts":
			result.Found, err = s.findAccounts(ctx, p.Base)
		case "bringBack":
			err = s.bringBack(ctx, p.Base, q)
		default:
			// The panel reads several accounts at once. Let them take turns.
			select {
			case s.reads <- struct{}{}:
			case <-ctx.Done():
				return result, refuse.Busy
			}
			defer func() { <-s.reads }()
			var one *foundAccount
			if one, err = readFound(ctx, p.Base, q); err == nil {
				result.Found = []foundAccount{*one}
			}
		}
		return result, err
	case "checkStorage", "attachStorage", "encryptStorage", "copyPoints", "lockedSets":
		t := s.registry()[q.Account]
		if t == nil || t.repo.Held != nil {
			return result, refuse.Denied
		}
		t.mu.Lock()
		if t.retired || t.managing || t.cancel != nil || write && active(t.state) {
			t.mu.Unlock()
			return result, refuse.Busy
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
			r, err = r.NamedCopy(q.Target)
			if err != nil {
				return result, err
			}
		}
		if err := system.Private(r.Key, false); err != nil {
			return result, refuse.StorageUnknown
		}
		select {
		case s.reads <- struct{}{}:
			defer func() { <-s.reads }()
		default:
			return result, refuse.Busy
		}
		if q.Action == "lockedSets" {
			limits := storage.EffectiveLimits(storage.MatchesStorage(book.Rules, r.Repo))
			if q.Approval != r.CapacityVersion(limits) {
				return result, refuse.StorageChanged
			}
			report, err := r.ProtectedHistory(ctx, q.ID)
			if err != nil {
				return result, err
			}
			current, err := r.ObjectLimits()
			if err != nil || current != limits {
				return result, refuse.StorageChanged
			}
			result.Protected = &report
			return result, nil
		}
		if q.Action == "copyPoints" {
			if err = r.VerifyIdentity(ctx); err != nil {
				return result, err
			}
			result.CopyPoints, err = r.ReadPoints(ctx, true)
			return result, err
		}
		report, err := r.InspectStorage(ctx)
		if err != nil {
			if errors.Is(err, storage.Mismatch) || errors.Is(err, storage.Paused) || errors.Is(err, storage.ArchiveIncomplete) {
				return result, err
			}
			return result, refuse.StorageUnknown
		}
		result.StorageCheck = &report
		return result, nil
	}
	return result, refuse.Invalid
}
