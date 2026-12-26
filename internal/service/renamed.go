package service

import (
	"errors"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/history"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

var accountRenamed = refuse.New(http.StatusConflict, "This account had another name in cPanel. Its backups continue under the new name. Refresh the page.")

// followRenames goes on with the backups of accounts that got another name in
// cPanel. An account that is busy waits for the next look.
func (s *Service) followRenames() {
	for name, t := range s.registry() {
		if !t.repo.MissingAccount() {
			continue
		}
		who, details, ok := t.repo.Successor()
		if !ok {
			continue
		}
		if err := s.rename(t, who, details.Domain); err == nil {
			log.Printf("the account %s is now called %s, its backups continue under that name", name, who.Name)
		} else if !errors.Is(err, refuse.Busy) && !errors.Is(err, deletedRenamed) {
			log.Printf("cannot continue the backups of %s under its new name %s: %v", name, who.Name, err)
		}
	}
	s.followOwners()
}

// takeOver is for an account that is switched on under its new name before
// followRenames came by. A second history would be the wrong answer.
func (s *Service) takeOver(name string) bool {
	who, _, err := account.Metadata(name)
	if err != nil || s.registry()[name] != nil {
		return false
	}
	for _, t := range s.registry() {
		if t.repo.UID == who.UID && t.repo.Created == who.Created && t.repo.MissingAccount() {
			s.followRenames()
			return s.registry()[name] != nil
		}
	}
	return false
}

// rename moves the settings to the new name. The key, the storage place, the
// jobs and all backups stay where they are.
func (s *Service) rename(t *Tenant, who account.Identity, domain string) error {
	from := t.repo.Name
	if t.repo.Held != nil || s.registry()[who.Name] != nil || configured(who.Name) {
		return deletedRenamed // The new name already has backups of its own.
	}
	t.mu.Lock()
	if t.retired || t.managing || t.orphanID != "" || t.cancel != nil || historyBusy(t.state) || len(t.browsing) != 0 {
		t.mu.Unlock()
		return refuse.Busy
	}
	t.managing, t.switching = true, true
	t.mu.Unlock()
	defer func() { t.mu.Lock(); t.managing, t.switching = false, false; t.mu.Unlock(); s.signal() }()
	// Shared jobs come first. After an interruption the account still has its
	// old name, and the next look finishes the work.
	if err := s.groups.rename(t.repo.ID, from, who.Name); err != nil {
		return err
	}
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	r := t.storageRepo()
	a, err := account.LoadAccount(from)
	if err != nil || s.registry()[from] != t || system.ReviewDigest(r.Account) != system.ReviewDigest(a) {
		return refuse.AccountChanged
	}
	if err = history.FreezeEnvironment(r); err != nil {
		return err
	}
	next := a.Renamed(who, domain, time.Now())
	if !next.ValidHistory() || !next.ValidReseller() {
		return refuse.Invalid
	}
	repo, err := storage.For(next)
	if err != nil {
		return err
	}
	replacement, err := s.managedTenant(repo)
	if err != nil {
		return err
	}
	if live, _, ok := a.Successor(); !ok || live != who || !a.MissingAccount() {
		return refuse.AccountChanged
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	replacement.state.Seen, replacement.suspension = t.state.Seen, t.suspension
	old, file := filepath.Join(system.ConfigDir, from+".json"), filepath.Join(system.ConfigDir, who.Name+".json")
	if err = system.WriteJSON(file, next); err != nil {
		return errors.Join(err, removeIfThere(file))
	}
	if err = os.Remove(old); err != nil {
		return errors.Join(err, removeIfThere(file))
	}
	if err = system.SyncDir(system.ConfigDir); err != nil {
		log.Printf("cannot confirm the new name of %s on the disk: %v", who.Name, err)
	}
	t.retired = true
	s.registryMu.Lock()
	tenants := maps.Clone(s.tenants)
	delete(tenants, from)
	tenants[who.Name] = replacement
	s.tenants = tenants
	s.registryMu.Unlock()
	s.newAccounts.signal() // The icon in cPanel follows.
	return nil
}

func removeIfThere(file string) error {
	if err := os.Remove(file); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// finishRenames removes the old settings when the service ended between the two
// steps of a rename. Two files with one key would stop the service.
func finishRenames(names []string) ([]string, error) {
	var done []string
	for _, name := range names {
		a, err := account.LoadAccount(name)
		if err != nil || len(a.Former) == 0 {
			continue
		}
		from := a.Former[len(a.Former)-1].Name
		if !slices.Contains(names, from) {
			continue
		}
		if old, err := account.LoadAccount(from); err != nil || old.ID != a.ID {
			continue
		}
		if err = os.Remove(filepath.Join(system.ConfigDir, from+".json")); err != nil {
			return names, err
		}
		done = append(done, from)
	}
	return slices.DeleteFunc(names, func(name string) bool { return slices.Contains(done, name) }), nil
}

// followOwners keeps the access of a reseller whose own account got another name.
func (s *Service) followOwners() {
	for name, t := range s.registry() {
		owner := t.storageRepo().Reseller
		if owner == nil || !(account.Account{Identity: *owner}).MissingAccount() {
			continue
		}
		who, _, ok := owner.Successor()
		if !ok {
			continue
		}
		if err := s.moveReseller(t, *owner, who); err != nil && !errors.Is(err, refuse.Busy) {
			log.Printf("cannot keep the access of the reseller %s to %s: %v", who.Name, name, err)
		}
	}
}

func (s *Service) moveReseller(t *Tenant, from, to account.Identity) error {
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	a, err := account.LoadAccount(t.repo.Name)
	if err != nil {
		return err
	}
	if s.registry()[a.Name] != t || system.ReviewDigest(a) != system.ReviewDigest(t.storageRepo().Account) || a.Reseller == nil || *a.Reseller != from {
		return refuse.Busy
	}
	a.Reseller = &to
	if !a.ValidReseller() {
		return refuse.Invalid
	}
	if err = system.WriteJSON(filepath.Join(system.ConfigDir, a.Name+".json"), a); err != nil {
		return err
	}
	t.storage.Store(&a)
	s.signal()
	return nil
}

func (gs *groupStore) rename(id, from, to string) error {
	gs.mu.Lock()
	defer gs.mu.Unlock()
	book, changed := gs.book().Renamed(id, from, to)
	if !changed {
		return nil
	}
	// Each job points at the filters of its own book.
	for i := range book.Jobs {
		if err := book.Jobs[i].Filter.Bind(book.Filters); err != nil {
			return err
		}
	}
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	return gs.save(book)
}
