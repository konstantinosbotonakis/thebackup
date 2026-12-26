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

func storageBook() (storage.Book, error) {
	book, err := storage.At(system.ConfigDir)
	if err != nil {
		return book, refuse.StorageUnknown
	}
	return book, nil
}

// lockedBook reads the storage settings for a change. Call done afterwards.
func lockedBook() (book storage.Book, done func(), err error) {
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return book, nil, err
	}
	if book, err = storageBook(); err != nil {
		lock.Close()
		return book, nil, err
	}
	return book, func() { lock.Close() }, nil
}

func saveRules(book storage.Book) error {
	return system.WriteJSON(filepath.Join(system.ConfigDir, storage.File), book.Rules)
}

func (s *Service) showStorage(context.Context, *call, noInput) (Result, error) {
	book, err := storageBook()
	if err != nil {
		return Result{}, err
	}
	view := s.storageView(book)
	measureLocal(&view)
	// New keys for a bucket start from its region. A file that cannot be read
	// is reported by the work that needs its keys.
	if keys, err := storage.Credentials(system.ConfigDir); err == nil {
		for i := range view.Profiles {
			view.Profiles[i].Region = keys[view.Profiles[i].Name].Region
		}
	}
	return Result{Storage: &view}, nil
}

type profileChange struct {
	Profile                *storage.Policy
	Approval, Confirmation string
}

// changeStorage edits the limits of a storage place while no worker starts.
func (s *Service) changeStorage(edit func(storage.Book, storage.Policy, profileChange) error) func(context.Context, *call, profileChange) (Result, error) {
	return func(_ context.Context, _ *call, in profileChange) (Result, error) {
		book, done, err := lockedBook()
		if err != nil {
			return Result{}, err
		}
		defer done()
		s.queueMu.Lock()
		defer s.queueMu.Unlock()
		if in.Profile == nil {
			return Result{}, refuse.Invalid
		}
		if err = edit(book, *in.Profile, in); err != nil {
			return Result{}, err
		}
		return Result{}, saveRules(book)
	}
}

func (s *Service) removeProfile(book storage.Book, p storage.Policy, in profileChange) error {
	current, exists := book.Profiles[p.Name]
	if !exists || current.Root == "" {
		return refuse.Invalid
	}
	if len(s.damaged) > 0 {
		return damagedMayUseThis
	}
	if current.LockDays != 0 {
		return storage.LockReview
	}
	if current.Changed || in.Approval != current.Version {
		return refuse.StorageChanged
	}
	for _, entry := range s.storageView(book).Profiles {
		if entry.Name == p.Name && (entry.Groups != 0 || entry.Accounts != 0) {
			return storage.InUse
		}
	}
	if s.newAccounts.startsIn(p.Name) {
		return newAccountsHere
	}
	delete(book.Rules, p.Name)
	return nil
}

func (s *Service) saveProfile(book storage.Book, p storage.Policy, in profileChange) error {
	current, exists := book.Profiles[p.Name]
	base := current.Base
	if exists {
		if current.Changed || in.Approval != current.Version || p.Root != current.Root {
			return refuse.StorageChanged
		}
	} else {
		parent, ok := book.Profiles[p.Root]
		if !ok || parent.Root != "" || !book.Available(parent) || in.Approval != parent.Version {
			return refuse.StorageChanged
		}
		base = storage.Child(parent.Base, p.Name)
	}
	kind := storage.Backend(base)
	if !system.ValidRepo(base) || !p.Valid(kind) {
		return refuse.Invalid
	}
	if p.DiskLimit > 0 && kind == "sftp" {
		if _, err := storage.ParseSFTP(base); err != nil {
			return refuse.Invalid
		}
	}
	if p.LockDays < current.LockDays || p.LockDays > current.LockDays && in.Confirmation != storage.LockConfirmation(p) {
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
	book.Rules[p.Name] = storage.Rule{Policy: p, Backend: kind, Binding: storage.Binding(base)}
	return nil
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

// withStorage keeps every job of an account away from its storage during the
// work. A change also waits until no job is left.
func (s *Service) withStorage(ctx context.Context, name string, change bool, work func(context.Context, *Tenant) error) error {
	t := s.registry()[name]
	if t == nil || t.repo.Held != nil {
		return refuse.Denied
	}
	t.mu.Lock()
	if t.retired || t.managing || t.cancel != nil || change && active(t.state) {
		t.mu.Unlock()
		return refuse.Busy
	}
	t.managing = true
	t.mu.Unlock()
	defer func() { t.mu.Lock(); t.managing = false; t.mu.Unlock(); s.signal() }()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return work(ctx, t)
}

// withCopy opens the repository of an account, or one of its copies, to read it.
func (s *Service) withCopy(ctx context.Context, name, label string, read func(context.Context, storage.Repository) error) error {
	return s.withStorage(ctx, name, false, func(ctx context.Context, t *Tenant) error {
		r := t.storageRepo()
		if label != "" {
			var err error
			if r, err = r.NamedCopy(label); err != nil {
				return err
			}
		}
		if system.Private(r.Key, false) != nil {
			return refuse.StorageUnknown
		}
		select {
		case s.reads <- struct{}{}:
			defer func() { <-s.reads }()
		default:
			return refuse.Busy
		}
		return read(ctx, r)
	})
}

func (s *Service) checkStorage(ctx context.Context, c *call, in copyLabel) (Result, error) {
	var report storage.Check
	err := s.withCopy(ctx, c.account, in.Target, func(ctx context.Context, r storage.Repository) error {
		var err error
		report, err = r.InspectStorage(ctx)
		if err != nil && !errors.Is(err, storage.Mismatch) && !errors.Is(err, storage.Paused) && !errors.Is(err, storage.ArchiveIncomplete) {
			return refuse.StorageUnknown
		}
		return err
	})
	return Result{StorageCheck: &report}, err
}

func (s *Service) copyPoints(ctx context.Context, c *call, in copyLabel) (Result, error) {
	var points []storage.Point
	err := s.withCopy(ctx, c.account, in.Target, func(ctx context.Context, r storage.Repository) error {
		// The backups of the primary are in the status of the account.
		if _, err := r.NamedCopy(in.Target); in.Target == "" {
			return err
		}
		if err := r.VerifyIdentity(ctx); err != nil {
			return err
		}
		var err error
		points, err = r.ReadPoints(ctx, true)
		return err
	})
	return Result{CopyPoints: points}, err
}

type lockQuery struct{ Target, Approval, ID string }

func (s *Service) showLockedSets(ctx context.Context, c *call, in lockQuery) (Result, error) {
	report, err := s.lockedSets(ctx, c.account, in)
	return Result{Protected: &report}, err
}

// lockedSets reads the versions that nobody can delete yet.
func (s *Service) lockedSets(ctx context.Context, name string, in lockQuery) (storage.LockReport, error) {
	var report storage.LockReport
	book, err := storageBook()
	if err != nil {
		return report, err
	}
	return report, s.withCopy(ctx, name, in.Target, func(ctx context.Context, r storage.Repository) error {
		limits := storage.EffectiveLimits(storage.MatchesStorage(book.Rules, r.Repo))
		if in.Approval != r.CapacityVersion(limits) {
			return refuse.StorageChanged
		}
		if report, err = r.ProtectedHistory(ctx, in.ID); err != nil {
			return err
		}
		if current, err := r.ObjectLimits(); err != nil || current != limits {
			return refuse.StorageChanged
		}
		return nil
	})
}

type copyRequest struct {
	Destination, Target, Approval string
	Encrypted                     bool
}

// attachStorage gives an account a second copy in another storage place.
func (s *Service) attachStorage(ctx context.Context, c *call, in copyRequest) (Result, error) {
	book, done, err := lockedBook()
	if err != nil {
		return Result{}, err
	}
	defer done()
	return Result{}, s.withStorage(ctx, c.account, true, func(ctx context.Context, t *Tenant) error {
		p, ok := book.Profiles[in.Destination]
		if !ok || p.Version != in.Approval || !book.Available(p) {
			return refuse.StorageChanged
		}
		if !system.Username.MatchString(in.Target) {
			return refuse.Invalid
		}
		a, err := t.currentAccount(c.account)
		if err != nil {
			return err
		}
		if system.Inside(p.Base, a.Repo) || slices.ContainsFunc(a.Copies, func(cp account.Replica) bool { return cp.Label == in.Target || system.Inside(p.Base, cp.Repo) }) {
			return storage.InUse
		}
		dest := p.Base + "/" + a.Name + "-" + system.Token()
		if a.Directory != "" && system.ValidDirectory(a.Directory, dest) != nil {
			return refuse.Invalid
		}
		if err = storage.PrepareStorage(p.Base); err != nil {
			return err
		}
		next, err := storage.InitialiseCopy(ctx, a, in.Target, dest, in.Encrypted)
		if err != nil {
			return err
		}
		t.storage.Store(&next)
		return nil
	})
}

type encryptionChange struct {
	Target    string
	Encrypted bool
}

func (s *Service) changeEncryption(ctx context.Context, c *call, in encryptionChange) (Result, error) {
	_, done, err := lockedBook()
	if err != nil {
		return Result{}, err
	}
	defer done()
	return Result{}, s.withStorage(ctx, c.account, true, func(ctx context.Context, t *Tenant) error { return s.encryptStorage(ctx, t, in) })
}
