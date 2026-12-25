package main

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type Candidate struct {
	Name     string
	Reseller string
}
type Destination struct {
	Name, Type string
}

func acquire(name string) (*os.File, error) {
	lock, err := os.OpenFile(filepath.Join(dataDir, name), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, busy
	}
	return lock, nil
}

// Only root-managed profiles can supply a path or remote address.
// The browser sends the label. It cannot supply options to SSH or restic.
func profiles() (map[string]string, error) { return profilesAt(configDir) }
func storageRoots(dir string) (map[string]string, error) {
	dests := map[string]string{}
	file := filepath.Join(dir, "destinations")
	if err := private(file, false); err == nil {
		f, err := os.Open(file)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		if err = readJSON(f, &dests); err != nil {
			return nil, err
		}
		if dests == nil {
			return nil, invalid
		}
		for label, p := range dests {
			if !username.MatchString(label) || label == "local" || !validRepo(p) {
				return nil, invalid
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	dests["local"] = filepath.Join(dataDir, "repositories")
	return dests, nil
}

// Published maps are immutable. Enrolment replaces the map once, after
// repository creation. Other accounts can continue serving requests.
func (s *Service) registry() map[string]*Tenant {
	s.registryMu.Lock()
	defer s.registryMu.Unlock()
	return s.tenants
}

func (s *Service) discover() (Result, error) {
	var res Result
	dests, err := profiles()
	if err != nil {
		return res, err
	}
	res.GroupProfiles = make(map[string]string, len(dests))
	for label, addr := range dests {
		res.GroupProfiles[label] = reviewDigest([]string{label, addr})
		kind, _, _ := strings.Cut(addr, ":")
		if filepath.IsAbs(addr) {
			kind = "local"
		}
		res.Destinations = append(res.Destinations, Destination{label, strings.ToUpper(kind)})
	}
	files, err := os.ReadDir("/var/cpanel/users")
	if err != nil {
		return res, err
	}
	res.ResellerApprovals = make(map[string]string)
	policy := s.resellers.snapshot()
	res.Rights = policy.rights(Account{}, false)
	owners := make(map[string]Identity)
	existing := s.registry()
	for _, file := range files {
		name := file.Name()
		if !file.Type().IsRegular() || existing[name] != nil {
			continue
		}
		who, owner, err := identify(name)
		if err != nil {
			continue
		}
		if owner != "root" && owner != name {
			reseller, known := owners[owner]
			if !known {
				reseller, _, _ = identify(owner)
				owners[owner] = reseller
			}
			if reseller.UID != 0 && reseller.UID != who.UID {
				res.ResellerApprovals[name] = policy.enrollmentApproval(who, reseller)
			}
		}
		if res.ResellerApprovals[name] == "" {
			owner = ""
		}
		res.Candidates = append(res.Candidates, Candidate{name, owner})
	}
	return res, nil
}

func (s *Service) provision(ctx context.Context, q Request) error {
	if !username.MatchString(q.Account) {
		return invalid
	}
	lock, err := acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	if s.registry()[q.Account] != nil {
		return busy
	}
	dests, err := profiles()
	if err != nil {
		return err
	}
	base, ok := dests[q.Destination]
	if !ok {
		return invalid
	}
	if q.Approval != "" && q.Approval != reviewDigest([]string{q.Destination, base}) {
		return storageChanged
	}
	a, err := enrollment(q.Account, strings.TrimSuffix(base, "/")+"/"+q.Account, q.Reseller)
	if err != nil {
		return err
	}
	if a.Reseller != nil && q.ResellerApproval != s.resellers.snapshot().enrollmentApproval(a.Identity, *a.Reseller) {
		return resellerChanged
	}
	if used, err := usedBefore(a.Name); err != nil {
		return err
	} else if used {
		a.Repo += "-" + a.ID
	}
	a.Open = !q.Encrypted
	if err = prepareStorage(base); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err = initialise(ctx, a); err != nil {
		return err
	}
	return s.reloadTenant(q.Account)
}

// Startup, enrolment and vault activation must attach the same server policies.
func (s *Service) managedTenant(r Repository) (*Tenant, error) {
	t, err := openTenant(r)
	if err != nil {
		return nil, err
	}
	t.resellers = &s.resellers
	t.groups = &s.groups
	t.conditions = &s.conditions
	t.hooks = &s.hooks
	t.monitors = &s.monitors
	return t, nil
}

func (s *Service) reloadTenant(name string) error {
	a, err := loadAccount(name)
	if err != nil {
		return err
	}
	r, err := repository(a)
	if err != nil {
		return err
	}
	t, err := s.managedTenant(r)
	if err != nil {
		return err
	}
	s.registryMu.Lock()
	defer s.registryMu.Unlock()
	updated := maps.Clone(s.tenants)
	updated[name] = t
	s.tenants = updated
	s.newAccounts.signal()
	return nil
}
