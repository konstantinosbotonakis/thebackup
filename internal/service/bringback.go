package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/hooks"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/recovery"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// Bring accounts back from a storage place on a server that has never seen
// them. Only the backups are read. The settings of the lost server stay in
// its recovery vault.
type foundAccount struct {
	Folder, Name       string
	Encrypted, Present bool           `json:",omitempty"`
	Points             []accountPoint `json:",omitempty"`
}

var foundUnreadable = refuse.New(http.StatusBadRequest, "This folder does not hold a readable TheBackup account backup.")
var foundWrongKey = refuse.New(http.StatusBadRequest, "This key does not open the backup.")

// Repositories are named after their account. Every one except the first
// local repository also carries a random identifier.
func foundName(folder string) (string, bool) {
	name, id, marked := strings.Cut(folder, "-")
	return name, system.Username.MatchString(name) && name != "root" && (!marked || system.Digest.MatchString(id))
}

// listFolders names the folders of one storage place. Where a look inside is
// cheap, it leaves out folders that are certainly not a repository.
func listFolders(ctx context.Context, base string) ([]string, error) {
	var entries []os.FileInfo
	var stat func(string) (os.FileInfo, error)
	switch storage.Backend(base) {
	case "s3":
		store, err := (storage.Repository{Account: account.Account{Repo: base}}).OpenObjects()
		if err != nil {
			return nil, err
		}
		return store.Folders(ctx)
	case "sftp":
		client, addr, done, err := storage.OpenSFTP(ctx, base)
		if err != nil {
			return nil, err
		}
		defer done()
		stat = func(p string) (os.FileInfo, error) { return client.Stat(path.Join(addr.Dir, p)) }
		if entries, err = client.ReadDirContext(ctx, addr.Dir); err != nil {
			return nil, storage.Because(storage.LocationFolder, err)
		}
	case "local":
		stat = func(p string) (os.FileInfo, error) { return os.Stat(filepath.Join(base, p)) }
		files, err := os.ReadDir(base)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, storage.Because(storage.LocationLocal, err)
		}
		for _, f := range files {
			if info, err := f.Info(); err == nil {
				entries = append(entries, info)
			}
		}
	default:
		return nil, refuse.StorageUnknown
	}
	var names []string
	for _, e := range entries {
		if _, account := foundName(e.Name()); !e.IsDir() || !account {
			continue
		}
		if _, err := stat(e.Name() + "/config"); !errors.Is(err, os.ErrNotExist) {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// failedReturn finds an account that never reached cPanel. It stays on hold
// with its backup, and the same request may try again.
func (s *Service) failedReturn(name, repo string) *Tenant {
	t := s.registry()[name]
	if t == nil || t.repo.Held == nil || t.repo.Repo != repo || t.repo.Vacant() != nil {
		return nil
	}
	jobs := t.view().Jobs
	if len(jobs) == 0 && unfinishedReturn(t.repo.Key) {
		return t
	}
	if len(jobs) == 0 || !jobs[0].Return || jobs[0].Unconfirmed {
		return nil
	}
	switch jobs[0].State {
	case "Failed", "Cancelled", "Interrupted", "Conflict": // Conflict: the restore conditions changed.
		return t
	}
	return nil
}

func (s *Service) findAccounts(ctx context.Context, base string) ([]foundAccount, error) {
	folders, err := listFolders(ctx, base)
	if err != nil {
		return nil, err
	}
	found := []foundAccount{}
	for _, folder := range folders {
		if name, ok := foundName(folder); ok {
			found = append(found, foundAccount{Folder: folder, Name: name, Present: s.present(name, base+"/"+folder)})
		}
	}
	slices.SortFunc(found, func(a, b foundAccount) int { return strings.Compare(a.Folder, b.Folder) })
	return found, nil
}

func (s *Service) present(name, repo string) bool {
	if s.failedReturn(name, repo) != nil {
		return false
	}
	return s.registry()[name] != nil || configured(name) || (account.Account{Identity: account.Identity{Name: name, UID: 1, Home: "/home/" + name}}).Vacant() != nil
}

// foundRepository opens a backup without any saved configuration, with the
// empty password or with a key the administrator typed.
func foundRepository(repo, key string) (storage.Repository, func(), error) {
	r := storage.Repository{Account: account.Account{Repo: repo}, Restic: system.ResticBin, Work: system.DataDir, HistoryOnly: true, Keyless: key == ""}
	if r.Keyless {
		return r, func() {}, nil
	}
	f, err := os.CreateTemp(system.DataDir, ".found-key-")
	if err != nil {
		return r, nil, err
	}
	r.Key = f.Name()
	_, err = f.WriteString(strings.TrimSpace(key) + "\n")
	if err = errors.Join(err, f.Close()); err != nil {
		os.Remove(r.Key)
		return r, nil, err
	}
	return r, func() { os.Remove(r.Key) }, nil
}

// foundNames learns from the backups what cPanel called the account, because the
// folder keeps the name from the day it was made. Each backup is one more look at
// the storage place, so it searches for the day of a rename.
func foundNames(ctx context.Context, r *storage.Repository, points []storage.Point) error {
	name := func(i int) (string, error) {
		var list system.Bounded
		if err := r.Run(ctx, r.Work, &list, "ls", "--json", "--no-cache", points[i].ID, "/cp"); err != nil {
			return "", storage.Because(foundUnreadable, err)
		}
		found := ""
		for line := range bytes.Lines(list.Bytes()) {
			var n storage.Node
			if json.Unmarshal(line, &n) != nil || n.Type != "file" || path.Dir(n.Path) != "/cp" {
				continue
			}
			if found != "" || !system.Username.MatchString(n.Name) || n.Name == "root" {
				return "", refuse.AccountPackageInvalid
			}
			found = n.Name
		}
		if found == "" {
			return "", refuse.AccountPackageInvalid
		}
		return found, nil
	}
	var failed error
	for i := 0; i < len(points); {
		present, err := name(i)
		if err != nil {
			return err
		}
		if i == 0 {
			if r.Name == present {
				return nil
			}
			r.Name = present
		} else {
			r.Former = slices.Insert(r.Former, 0, account.FormerName{Name: present, Until: points[i-1].Time})
		}
		i += 1 + sort.Search(len(points)-i-1, func(n int) bool {
			other, err := name(i + 1 + n)
			failed = errors.Join(failed, err)
			return other != present
		})
	}
	return failed
}

// foundPoints also learns the account identifier that every snapshot carries.
func foundPoints(ctx context.Context, r *storage.Repository) ([]storage.Point, error) {
	var buf system.Bounded
	err := r.Run(ctx, r.Work, &buf, "snapshots", "--json", "--tag", "ready", "--no-cache")
	var failure *exec.ExitError
	if errors.As(err, &failure) && failure.ExitCode() == 12 {
		return nil, foundWrongKey
	}
	if err != nil {
		return nil, storage.Because(foundUnreadable, err)
	}
	var hosts []struct{ Hostname string }
	if json.Unmarshal(buf.Bytes(), &hosts) != nil {
		return nil, foundUnreadable
	}
	if len(hosts) == 0 {
		return nil, nil
	}
	if r.ID = hosts[0].Hostname; !system.Digest.MatchString(r.ID) {
		return nil, foundUnreadable
	}
	points, err := r.ParsePoints(buf.Bytes())
	if err != nil {
		return nil, foundUnreadable
	}
	whole := slices.DeleteFunc(points, func(p storage.Point) bool { return !fullPackage(*r, p) })
	if err = foundNames(ctx, r, whole); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(whole, func(p storage.Point) bool { return !fullPackage(*r, p) }), nil
}

type foundPlace struct{ Destination string }

// foundIn opens a storage place that may hold accounts of a lost server.
func foundIn(ctx context.Context, book storage.Book, name, command string, work func(ctx context.Context, base string) error) error {
	p, ok := book.Profiles[name]
	if !ok || p.Changed || p.Base == "" {
		return refuse.StorageChanged
	}
	if err := p.Limits.Allow(command); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return work(ctx, p.Base)
}

func (s *Service) listFound(ctx context.Context, _ *call, in foundPlace) (Result, error) {
	book, err := storageBook()
	if err != nil {
		return Result{}, err
	}
	var res Result
	return res, foundIn(ctx, book, in.Destination, "snapshots", func(ctx context.Context, base string) error {
		var err error
		res.Found, err = s.findAccounts(ctx, base)
		return err
	})
}

type foundFolder struct{ Destination, Path, Key string }

func (s *Service) showFound(ctx context.Context, _ *call, in foundFolder) (Result, error) {
	book, err := storageBook()
	if err != nil {
		return Result{}, err
	}
	var res Result
	return res, foundIn(ctx, book, in.Destination, "snapshots", func(ctx context.Context, base string) error {
		// The panel reads several accounts at once. Let them take turns.
		select {
		case s.reads <- struct{}{}:
		case <-ctx.Done():
			return refuse.Busy
		}
		defer func() { <-s.reads }()
		one, err := readFound(ctx, base, in)
		if err == nil {
			one.Present = one.Name != "" && s.present(one.Name, base+"/"+in.Path)
			res.Found = []foundAccount{*one}
		}
		return err
	})
}

type foundReturn struct {
	Destination, Path, ID, Key, Schedule string
	Calendar                             plan.Calendar
}

func (s *Service) returnAccount(ctx context.Context, c *call, in foundReturn) (Result, error) {
	book, done, err := lockedBook()
	// Accounts come back one after another. Wait for the previous one.
	for errors.Is(err, refuse.Busy) && system.Pause(ctx) {
		book, done, err = lockedBook()
	}
	if err != nil {
		return Result{}, err
	}
	defer done()
	return Result{}, foundIn(ctx, book, in.Destination, "key", func(ctx context.Context, base string) error { return s.bringBack(ctx, base, c, in) })
}

func readFound(ctx context.Context, base string, q foundFolder) (*foundAccount, error) {
	name, ok := foundName(q.Path)
	if !ok {
		return nil, refuse.Invalid
	}
	r, done, err := foundRepository(base+"/"+q.Path, q.Key)
	if err != nil {
		return nil, err
	}
	defer done()
	r.Name = name
	points, err := foundPoints(ctx, &r)
	found := &foundAccount{Folder: q.Path, Name: r.Name}
	if errors.Is(err, foundWrongKey) && q.Key == "" {
		found.Encrypted = true
		return found, nil
	}
	for _, p := range points {
		found.Points = append(found.Points, accountPoint{ID: p.ID, Time: p.Time, Bytes: p.Bytes})
	}
	return found, err
}

// foundIdentity reads the old identity from the package. cPanel packages do not
// keep the owner number, so record it as unknown. The hosting account does not
// exist yet, and activation always saves its new identity.
func foundIdentity(ctx context.Context, r storage.Repository, point string) (account.Account, error) {
	name := r.Name
	a := account.Account{Identity: account.Identity{Name: name, UID: 65534, GID: 65534, Home: "/home/" + name}, Former: r.Former, ID: r.ID, Repo: r.Repo, Open: r.Keyless}
	var config system.Bounded
	if err := r.Run(ctx, r.Work, &config, "dump", "--no-cache", point, "/cp/"+name); err != nil {
		return a, storage.Because(refuse.AccountPackageInvalid, err)
	}
	for line := range strings.Lines(config.String()) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch key {
		case "STARTDATE":
			a.Created = value
		case "DNS":
			a.Domain = value
		}
	}
	if a.Created == "" {
		return a, refuse.AccountPackageInvalid
	}
	return a, nil
}

func (s *Service) bringBack(ctx context.Context, base string, c *call, q foundReturn) error {
	folder, ok := foundName(q.Path)
	name := c.account
	if !ok || !system.Username.MatchString(name) || name == "root" || !system.Digest.MatchString(q.ID) {
		return refuse.Invalid
	}
	repo := base + "/" + q.Path
	if t := s.failedReturn(name, repo); t != nil {
		if err := s.renewReturn(t, q); err != nil {
			return err
		}
		return s.createReturned(ctx, c, s.registry()[name], q.ID)
	}
	if s.registry()[name] != nil {
		return account.Present
	}
	if err := s.mayEnrol(name); err != nil {
		return err
	}
	r, done, err := foundRepository(repo, q.Key)
	if err != nil {
		return err
	}
	defer done()
	r.Name = folder
	points, err := foundPoints(ctx, &r)
	if err != nil {
		return err
	}
	pt, ok := storage.FindPoint(points, q.ID)
	if !ok {
		return refuse.Missing
	}
	if r.Name != name {
		return refuse.Invalid
	}
	a, err := foundIdentity(ctx, r, pt.ID)
	if err != nil {
		return err
	}
	if err = a.Vacant(); err != nil {
		return err
	}
	for _, t := range s.registry() {
		for _, generation := range t.storageRepo().Generations() {
			if generation.ID == a.ID {
				return storage.InUse
			}
		}
	}
	id, err := r.ReadIdentity(ctx)
	if err != nil {
		return err
	}
	a.RepositoryIDs = map[string]string{a.ID: id}
	var granted job.State
	allowCustomer(&granted)
	policy := job.Portable(granted)
	policy.HadPoints, policy.Schedule, policy.Calendar = true, q.Schedule, q.Calendar
	a.Held = &account.RecoveryHold{Snapshot: system.Token(), Policy: policy}
	if err = a.Held.Policy.Validate(a); err != nil {
		return err
	}
	own, err := storage.For(a)
	if err != nil {
		return err
	}
	// This server may have known the same backup before. Keep its history.
	state := filepath.Join(own.Work, "state.json")
	if system.Private(state, false) == nil {
		if a.Held.LocalState, err = account.FileDigest(state); err != nil {
			return err
		}
	}
	if err = ownKey(ctx, r, own, q.Key); err != nil {
		return err
	}
	// From here on the key stays, whatever happens. The next try goes on with it.
	if err = system.WriteJSON(filepath.Join(system.ConfigDir, name+".json"), a); err != nil {
		return err
	}
	if err = s.reloadTenant(name); err != nil {
		return err
	}
	return s.createReturned(ctx, c, s.registry()[name], pt.ID)
}

// renewReturn takes the nightly backup from this request. An earlier attempt may
// have asked for another one, or for none. The caller holds enrol.lock.
func (s *Service) renewReturn(t *Tenant, q foundReturn) error {
	a := t.storageRepo().Account
	hold := *a.Held
	if hold.Policy.Schedule == q.Schedule && hold.Policy.Calendar == q.Calendar {
		return nil
	}
	hold.Policy.Schedule, hold.Policy.Calendar = q.Schedule, q.Calendar
	if err := hold.Policy.Validate(a); err != nil {
		return err
	}
	a.Held = &hold
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.retired || t.managing || active(t.state) || slices.ContainsFunc(t.state.Jobs, hooks.AfterPending) {
		return refuse.Busy
	}
	if err := system.WriteJSON(filepath.Join(system.ConfigDir, a.Name+".json"), a); err != nil {
		return err
	}
	if err := s.reloadTenant(a.Name); err != nil {
		return err
	}
	t.retired = true
	return nil
}

func (s *Service) createReturned(ctx context.Context, c *call, t *Tenant, id string) error {
	points, err := t.repo.Snapshots(ctx)
	if err != nil {
		return err
	}
	pt, ok := storage.FindPoint(points, id)
	if !ok {
		return refuse.Missing
	}
	previous := ""
	if jobs := t.view().Jobs; len(jobs) > 0 {
		previous = jobs[0].ID
	}
	create := accountCreation{ID: id, Confirmation: t.repo.Name, Approval: sourceApproval(t.repo, pt, previous)}
	creation := t.systemCall("restoreMissing", time.Time{})
	creation.common.Acceptance = c.common.Acceptance
	for {
		err = s.createMissing(ctx, creation, create, true)
		if !errors.Is(err, refuse.Busy) || !system.Pause(ctx) {
			break
		}
	}
	if err == nil {
		// The queue knows about it now, so the second name of the key can go.
		_ = os.Remove(returningKey(t.repo.Key))
	}
	return err
}

// returningKey is a second name for the key of an account that is coming back.
// It exists from before the key is used until the account is in the queue. When
// the server stops in between, it proves that a key without an account came from
// here. Every other key may belong to a repository and is left alone.
func returningKey(path string) string {
	return filepath.Join(filepath.Dir(path), ".returning-"+strings.TrimSuffix(filepath.Base(path), ".key"))
}

func unfinishedReturn(path string) bool {
	key, e1 := os.Lstat(path)
	second, e2 := os.Lstat(returningKey(path))
	return e1 == nil && e2 == nil && key.Mode().IsRegular() && os.SameFile(key, second)
}

// ownKey gives this server its own way in. A typed key already is one.
func ownKey(ctx context.Context, r, own storage.Repository, typed string) error {
	second := returningKey(own.Key)
	if _, err := os.Lstat(own.Key); errors.Is(err, os.ErrNotExist) {
		// Without the first name no repository has heard of the second one.
		if err = os.Remove(second); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if typed != "" {
			err = account.CopyPrivate(r.Key, second)
		} else {
			err = system.CreateKey(second)
		}
		if err != nil {
			return err
		}
		if err = errors.Join(os.Link(second, own.Key), system.SyncDir(filepath.Dir(own.Key))); err != nil {
			return err
		}
		if typed != "" {
			return nil
		}
	} else if err != nil || !unfinishedReturn(own.Key) {
		return storage.InUse
	} else if opens, err := opensWith(ctx, own); opens || err != nil {
		return err
	}
	r.HistoryOnly = false
	if err := r.Run(ctx, r.Work, nil, "key", "add", "--no-cache", "--new-password-file", own.Key); err != nil {
		return storage.Because(storage.LocationFolder, err)
	}
	return nil
}

// opensWith tells whether the repository knows the key already.
func opensWith(ctx context.Context, own storage.Repository) (bool, error) {
	_, err := own.ReadIdentity(ctx)
	var failure *exec.ExitError
	if errors.As(err, &failure) && failure.ExitCode() == 12 {
		return false, nil
	}
	return err == nil, err
}

func (t *Tenant) comingBack() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.repo.Held != nil && !t.retired && !t.managing && len(t.state.Jobs) > 0 && t.state.Jobs[0].Return && t.state.Jobs[0].State == "Review" && !hooks.AfterPending(t.state.Jobs[0])
}

// finishReturn activates an account that cPanel has just created from this
// very backup. Automatic expiry stays suspended until someone reviews it. Any
// doubt leaves the account on hold with the usual recovery review.
func (s *Service) finishReturn(ctx context.Context, t *Tenant) {
	j := t.view().Jobs[0]
	report, bound := recovery.ReviewRecovery(t.repo.Account)
	err := recovery.OwnershipChanged
	if report.Ready && j.Result == system.ReviewDigest(bound.Identity) {
		err = s.resumeHeld(ctx, t, activation{Approval: report.Approval, Rebind: report.IdentityChanged, Reviewed: j.ID})
	}
	if err == nil || ctx.Err() != nil {
		return
	}
	if errors.Is(err, refuse.Busy) {
		system.Pause(ctx)
		return
	}
	log.Printf("account %s was created but not activated: %v", t.repo.Name, err)
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.state
	state.Jobs = slices.Clone(state.Jobs)
	state.Jobs[0].Return = false
	if err = t.save(state); err != nil {
		log.Printf("cannot record the recovery review: %v", err)
		t.state = state
	}
}
