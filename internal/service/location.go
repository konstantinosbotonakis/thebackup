package service

import (
	"context"
	"net/http"
	"path/filepath"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

type locationInput struct{ Location *storage.Location }

// probeLocation tries a new address without saving it.
func (s *Service) probeLocation(ctx context.Context, _ *call, in locationInput) (Result, error) {
	_, done, err := lockedBook()
	if err != nil {
		return Result{}, err
	}
	defer done()
	if in.Location == nil {
		return Result{}, refuse.Invalid
	}
	check, err := in.Location.Probe(ctx)
	return Result{LocationCheck: check}, err
}

func (s *Service) addLocation(ctx context.Context, _ *call, in locationInput) (Result, error) {
	book, done, err := lockedBook()
	if err != nil {
		return Result{}, err
	}
	defer done()
	if in.Location == nil {
		return Result{}, refuse.Invalid
	}
	return Result{}, s.saveLocation(ctx, book, *in.Location)
}

type locationName struct{ Destination, Approval string }

var newAccountsHere = refuse.New(http.StatusConflict, "Accounts created later get their backups in this storage place. Change that under Accounts → Choose accounts first.")

// startsIn tells whether the rule for new accounts uses this storage place.
func (n *newAccountStore) startsIn(name string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.rule != nil && n.rule.Destination == name
}

func (s *Service) forgetLocation(_ context.Context, _ *call, in locationName) (Result, error) {
	book, done, err := lockedBook()
	if err != nil {
		return Result{}, err
	}
	defer done()
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	return Result{}, s.removeLocation(book, in)
}

func (s *Service) saveLocation(ctx context.Context, book storage.Book, l storage.Location) error {
	if !system.Username.MatchString(l.Name) || l.Name == "local" {
		return refuse.Invalid
	}
	base, err := l.Address()
	if err != nil {
		return err
	}
	roots, err := account.StorageRoots(system.ConfigDir)
	if err != nil {
		return err
	}
	if current, exists := book.Profiles[l.Name]; exists && (l.Type != "s3" || current.Base != base) {
		return storage.LocationTaken
	}
	for name, other := range book.Profiles {
		if name != l.Name && other.Base != "" && (system.Inside(other.Base, base) || system.Inside(base, other.Base)) {
			return storage.LocationOverlap
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	switch l.Type {
	case "local":
		if storage.PrepareStorage(base) != nil {
			return storage.LocationLocal
		}
	case "sftp":
		host, err := l.ConnectSFTP(ctx)
		if err != nil {
			return err
		}
		if err = l.Trust(system.ConfigDir, host); err != nil {
			return err
		}
	case "s3":
		c := storage.ObjectCredentials{AccessKey: l.AccessKey, SecretKey: l.SecretKey, Region: l.Region}
		if c.Region == "" {
			c.Region = "us-east-1"
		}
		store, err := (storage.Repository{Account: account.Account{Repo: base}, Env: c.Env()}).OpenObjects()
		if err != nil {
			return storage.LocationBucket
		}
		defer store.Client.CloseIdleConnections()
		if err = store.Verify(ctx); err != nil {
			return storage.Because(storage.LocationBucket, err)
		}
		saved, err := storage.Credentials(system.ConfigDir)
		if err != nil {
			return err
		}
		saved[l.Name] = c
		if err = system.WriteJSON(filepath.Join(system.ConfigDir, storage.CredentialsFile), saved); err != nil {
			return err
		}
	}
	delete(roots, "local")
	roots[l.Name] = base
	return system.WriteJSON(filepath.Join(system.ConfigDir, "destinations"), roots)
}

// removeLocation forgets an unused address. Stored data stays in place.
func (s *Service) removeLocation(book storage.Book, q locationName) error {
	p, ok := book.Profiles[q.Destination]
	if !ok || p.Root != "" || p.Name == "local" || q.Approval != p.Version {
		return refuse.StorageChanged
	}
	if len(s.damaged) > 0 {
		return damagedMayUseThis
	}
	for _, entry := range s.storageView(book).Profiles {
		if entry.Name == p.Name && (entry.Accounts != 0 || entry.Groups != 0) || entry.Root == p.Name {
			return storage.InUse
		}
	}
	if s.newAccounts.startsIn(p.Name) {
		return newAccountsHere
	}
	if p.LockDays != 0 {
		return storage.LockReview
	}
	roots, err := account.StorageRoots(system.ConfigDir)
	if err != nil {
		return err
	}
	delete(roots, "local")
	delete(roots, p.Name)
	if err = system.WriteJSON(filepath.Join(system.ConfigDir, "destinations"), roots); err != nil {
		return err
	}
	if _, ok = book.Rules[p.Name]; ok {
		delete(book.Rules, p.Name)
		if err = system.WriteJSON(filepath.Join(system.ConfigDir, storage.File), book.Rules); err != nil {
			return err
		}
	}
	saved, err := storage.Credentials(system.ConfigDir)
	if err != nil {
		return err
	}
	if _, ok = saved[p.Name]; ok {
		delete(saved, p.Name)
		return system.WriteJSON(filepath.Join(system.ConfigDir, storage.CredentialsFile), saved)
	}
	return nil
}
