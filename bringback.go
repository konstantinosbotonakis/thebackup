package main

import (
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
	"strings"
	"time"
)

// Bring accounts back from a storage place on a server that has never seen
// them. Only the backups are read. The settings of the lost server stay in
// its recovery vault.
type foundAccount struct {
	Folder, Name       string
	Encrypted, Present bool           `json:",omitempty"`
	Points             []accountPoint `json:",omitempty"`
}

var foundUnreadable = refuse(http.StatusBadRequest, "This folder does not hold a readable TheBackup account backup.")
var foundWrongKey = refuse(http.StatusBadRequest, "This key does not open the backup.")

// Repositories are named after their account. Every one except the first
// local repository also carries a random identifier.
func foundName(folder string) (string, bool) {
	name, id, marked := strings.Cut(folder, "-")
	return name, username.MatchString(name) && name != "root" && (!marked || digest.MatchString(id))
}

// listFolders names the folders of one storage place. Where a look inside is
// cheap, it leaves out folders that are certainly not a repository.
func listFolders(ctx context.Context, base string) ([]string, error) {
	var entries []os.FileInfo
	var stat func(string) (os.FileInfo, error)
	switch backend(base) {
	case "s3":
		store, err := (Repository{Account: Account{Repo: base}}).openObjects()
		if err != nil {
			return nil, err
		}
		return store.folders(ctx)
	case "sftp":
		client, addr, done, err := openSFTP(ctx, base)
		if err != nil {
			return nil, err
		}
		defer done()
		stat = func(p string) (os.FileInfo, error) { return client.Stat(path.Join(addr.dir, p)) }
		if entries, err = client.ReadDirContext(ctx, addr.dir); err != nil {
			return nil, because(locationFolder, err)
		}
	case "local":
		stat = func(p string) (os.FileInfo, error) { return os.Stat(filepath.Join(base, p)) }
		files, err := os.ReadDir(base)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, because(locationLocal, err)
		}
		for _, f := range files {
			if info, err := f.Info(); err == nil {
				entries = append(entries, info)
			}
		}
	default:
		return nil, storageUnknown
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
	if t == nil || t.repo.Held == nil || t.repo.Repo != repo || t.repo.vacant() != nil {
		return nil
	}
	jobs := t.view().Jobs
	if len(jobs) == 0 || !jobs[0].Return || jobs[0].Unconfirmed || jobs[0].State != "Failed" && jobs[0].State != "Cancelled" && jobs[0].State != "Interrupted" {
		return nil
	}
	return t
}

func (s *Service) findAccounts(ctx context.Context, base string) ([]foundAccount, error) {
	folders, err := listFolders(ctx, base)
	if err != nil {
		return nil, err
	}
	found := []foundAccount{}
	for _, folder := range folders {
		if name, ok := foundName(folder); ok {
			present := s.failedReturn(name, base+"/"+folder) == nil && (s.registry()[name] != nil || (Account{Identity: Identity{Name: name, UID: 1, Home: "/home/" + name}}).vacant() != nil)
			found = append(found, foundAccount{Folder: folder, Name: name, Present: present})
		}
	}
	slices.SortFunc(found, func(a, b foundAccount) int { return strings.Compare(a.Folder, b.Folder) })
	return found, nil
}

// foundRepository opens a backup without any saved configuration, with the
// empty password or with a key the administrator typed.
func foundRepository(repo, key string) (Repository, func(), error) {
	r := Repository{Account: Account{Repo: repo}, Restic: resticBin, Work: dataDir, historyOnly: true, keyless: key == ""}
	if r.keyless {
		return r, func() {}, nil
	}
	f, err := os.CreateTemp(dataDir, ".found-key-")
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

// foundPoints also learns the account identifier that every snapshot carries.
func (r *Repository) foundPoints(ctx context.Context) ([]Point, error) {
	var buf bounded
	err := r.run(ctx, r.Work, &buf, "snapshots", "--json", "--tag", "ready", "--no-cache")
	var failure *exec.ExitError
	if errors.As(err, &failure) && failure.ExitCode() == 12 {
		return nil, foundWrongKey
	}
	if err != nil {
		return nil, because(foundUnreadable, err)
	}
	var hosts []struct{ Hostname string }
	if json.Unmarshal(buf.Bytes(), &hosts) != nil {
		return nil, foundUnreadable
	}
	if len(hosts) == 0 {
		return nil, nil
	}
	if r.ID = hosts[0].Hostname; !digest.MatchString(r.ID) {
		return nil, foundUnreadable
	}
	points, err := r.parsePoints(buf.Bytes())
	if err != nil {
		return nil, foundUnreadable
	}
	return slices.DeleteFunc(points, func(p Point) bool { return !fullPackage(p) }), nil
}

func readFound(ctx context.Context, base string, q Request) (*foundAccount, error) {
	name, ok := foundName(q.Path)
	if !ok {
		return nil, invalid
	}
	r, done, err := foundRepository(base+"/"+q.Path, q.Key)
	if err != nil {
		return nil, err
	}
	defer done()
	found := &foundAccount{Folder: q.Path, Name: name}
	points, err := r.foundPoints(ctx)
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
func (r Repository) foundIdentity(ctx context.Context, point, name string) (Account, error) {
	a := Account{Identity: Identity{Name: name, UID: 65534, GID: 65534, Home: "/home/" + name}, ID: r.ID, Repo: r.Repo, Open: r.keyless}
	var config bounded
	if err := r.run(ctx, r.Work, &config, "dump", "--no-cache", point, "/cp/"+name); err != nil {
		return a, because(accountPackageInvalid, err)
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
		return a, accountPackageInvalid
	}
	return a, nil
}

func (s *Service) bringBack(ctx context.Context, base string, q Request) error {
	name, ok := foundName(q.Path)
	if !ok || name != q.Account || !digest.MatchString(q.ID) {
		return invalid
	}
	repo := base + "/" + q.Path
	if t := s.failedReturn(name, repo); t != nil {
		return s.createReturned(ctx, t, q.ID)
	}
	if s.registry()[name] != nil {
		return accountPresent
	}
	r, done, err := foundRepository(repo, q.Key)
	if err != nil {
		return err
	}
	defer done()
	points, err := r.foundPoints(ctx)
	if err != nil {
		return err
	}
	pt, ok := findPoint(points, q.ID)
	if !ok {
		return missing
	}
	a, err := r.foundIdentity(ctx, pt.ID, name)
	if err != nil {
		return err
	}
	if err = a.vacant(); err != nil {
		return err
	}
	for _, t := range s.registry() {
		for _, generation := range t.storageRepo().generations() {
			if generation.ID == a.ID {
				return storageInUse
			}
		}
	}
	id, err := r.readIdentity(ctx)
	if err != nil {
		return err
	}
	a.RepositoryIDs = map[string]string{a.ID: id}
	var granted State
	granted.allowCustomer()
	policy := portable(granted)
	policy.HadPoints, policy.Schedule, policy.Calendar = true, q.Schedule, q.Calendar
	a.Held = &recoveryHold{Snapshot: token(), Policy: policy}
	if err = a.Held.Policy.validate(a); err != nil {
		return err
	}
	own, err := repository(a)
	if err != nil {
		return err
	}
	// This server may have known the same backup before. Keep its history.
	state := filepath.Join(own.Work, "state.json")
	if private(state, false) == nil {
		if a.Held.LocalState, err = fileDigest(state); err != nil {
			return err
		}
	}
	if err = r.ownKey(ctx, own.Key, q.Key); err != nil {
		return err
	}
	config := filepath.Join(configDir, name+".json")
	if err = writeJSON(config, a); err != nil {
		return errors.Join(err, os.Remove(own.Key))
	}
	if err = s.reloadTenant(name); err != nil {
		return err
	}
	return s.createReturned(ctx, s.registry()[name], pt.ID)
}

func (s *Service) createReturned(ctx context.Context, t *Tenant, id string) error {
	points, err := t.repo.snapshots(ctx)
	if err != nil {
		return err
	}
	pt, ok := findPoint(points, id)
	if !ok {
		return missing
	}
	previous := ""
	if jobs := t.view().Jobs; len(jobs) > 0 {
		previous = jobs[0].ID
	}
	name := t.repo.Name
	create := Request{Action: "restoreMissing", Account: name, ID: id, Confirmation: name, Approval: t.repo.sourceApproval(pt, previous), comingBack: true}
	for {
		_, err = s.accountRecovery(ctx, t, create)
		if !errors.Is(err, busy) || !pause(ctx) {
			return err
		}
	}
}

func pause(ctx context.Context) bool { return pauseFor(ctx, time.Second) }

func pauseFor(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// ownKey gives this server its own way in. A typed key already is one.
func (r Repository) ownKey(ctx context.Context, path, typed string) error {
	if _, err := os.Lstat(path); err == nil {
		return storageInUse
	}
	if typed != "" {
		return copyPrivate(r.Key, path)
	}
	if err := createKey(path); err != nil {
		return err
	}
	r.historyOnly = false
	if err := r.run(ctx, r.Work, nil, "key", "add", "--no-cache", "--new-password-file", path); err != nil {
		os.Remove(path)
		return because(locationFolder, err)
	}
	return nil
}

func (t *Tenant) comingBack() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.repo.Held != nil && !t.retired && !t.managing && len(t.state.Jobs) > 0 && t.state.Jobs[0].Return && t.state.Jobs[0].State == "Review" && !t.state.Jobs[0].afterPending()
}

// finishReturn activates an account that cPanel has just created from this
// very backup. Automatic expiry stays suspended until someone reviews it. Any
// doubt leaves the account on hold with the usual recovery review.
func (s *Service) finishReturn(ctx context.Context, t *Tenant) {
	j := t.view().Jobs[0]
	report, bound := t.repo.reviewRecovery()
	err := ownershipChanged
	if report.Ready && j.Result == reviewDigest(bound.Identity) {
		err = s.resumeHeld(ctx, t, Request{Approval: report.Approval, Rebind: report.IdentityChanged, Reviewed: j.ID})
	}
	if err == nil || ctx.Err() != nil {
		return
	}
	if errors.Is(err, busy) {
		pause(ctx)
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
