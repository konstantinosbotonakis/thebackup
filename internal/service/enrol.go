package service

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"thebackup/internal/access"
	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

type Candidate struct {
	Name     string
	Reseller string
}
type Destination struct {
	Name, Type string
}

// Published maps are immutable. Enrolment replaces the map once, after
// repository creation. Other accounts can continue serving requests.
func (s *Service) registry() map[string]*Tenant {
	s.registryMu.Lock()
	defer s.registryMu.Unlock()
	return s.tenants
}

func (s *Service) discover(context.Context, *call, noInput) (Result, error) {
	var res Result
	dests, err := storage.Profiles()
	if err != nil {
		return res, err
	}
	res.GroupProfiles = make(map[string]string, len(dests))
	for label, addr := range dests {
		res.GroupProfiles[label] = system.ReviewDigest([]string{label, addr})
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
	res.Rights = policy.Rights(account.Account{}, false)
	owners := make(map[string]account.Identity)
	existing := s.registry()
	for _, file := range files {
		name := file.Name()
		if !file.Type().IsRegular() || existing[name] != nil || configured(name) {
			continue
		}
		who, owner, err := account.Identify(name)
		if err != nil {
			continue
		}
		if owner != "root" && owner != name {
			reseller, known := owners[owner]
			if !known {
				reseller, _, _ = account.Identify(owner)
				owners[owner] = reseller
			}
			if reseller.UID != 0 && reseller.UID != who.UID {
				res.ResellerApprovals[name] = policy.EnrollmentApproval(who, reseller)
			}
		}
		if res.ResellerApprovals[name] == "" {
			owner = ""
		}
		res.Candidates = append(res.Candidates, Candidate{name, owner})
	}
	return res, nil
}

var noRoom = refuse.New(http.StatusConflict, "There is not enough free space on this server for backups. Free some space first.")

// enrolWith saves the first schedule, permissions and jobs of an account before
// its settings. A full disk or a crash then leaves no account at all, and never
// one that looks switched on without a schedule.
func enrolWith(ctx context.Context, a account.Account, first job.State) error {
	r, err := storage.For(a)
	if err != nil {
		return err
	}
	if err = system.WriteJSON(filepath.Join(r.Work, "state.json"), first); err == nil {
		err = storage.Initialise(ctx, a)
	}
	if err != nil {
		return errors.Join(err, os.RemoveAll(r.Work))
	}
	return nil
}

// hadName tells whether an account was called that before cPanel renamed it. Its
// backups are still at the usual address of this name.
func (s *Service) hadName(name string) bool {
	for _, t := range s.registry() {
		if t.repo.Name != name && t.repo.Knows(name) {
			return true
		}
	}
	return false
}

// usesAddress tells whether an account of this server keeps backups there.
func (s *Service) usesAddress(repo string) bool {
	for _, t := range s.registry() {
		for _, a := range t.storageRepo().Generations() {
			if a.Repo == repo || slices.ContainsFunc(a.Copies, func(cp account.Replica) bool { return cp.Repo == repo }) {
				return true
			}
		}
	}
	return false
}

type enrolment struct {
	Destination, Approval, ResellerApproval string
	Reseller, Encrypted                     bool
}

func (s *Service) enrolAccount(ctx context.Context, c *call, in enrolment) (Result, error) {
	return Result{}, s.provision(ctx, c.account, in, job.State{})
}

// provision switches an account on with its first settings and jobs.
func (s *Service) provision(ctx context.Context, name string, q enrolment, first job.State) error {
	if !system.Username.MatchString(name) {
		return refuse.Invalid
	}
	if s.takeOver(name) {
		return accountRenamed
	}
	lock, err := system.Acquire("enrol.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	if s.registry()[name] != nil {
		return refuse.Busy
	}
	if err = s.mayEnrol(name); err != nil {
		return err
	}
	dests, err := storage.Profiles()
	if err != nil {
		return err
	}
	base, ok := dests[q.Destination]
	if !ok {
		return refuse.Invalid
	}
	if q.Approval != "" && q.Approval != system.ReviewDigest([]string{q.Destination, base}) {
		return refuse.StorageChanged
	}
	a, err := enrollment(name, strings.TrimSuffix(base, "/")+"/"+name, q.Reseller)
	if err != nil {
		return err
	}
	if a.Reseller != nil && q.ResellerApproval != s.resellers.snapshot().EnrollmentApproval(a.Identity, *a.Reseller) {
		return access.ResellerChanged
	}
	if err = system.CheckSpace(system.DataDir, 0); errors.Is(err, refuse.LowSpace) {
		return noRoom
	} else if err != nil {
		return err
	}
	own := a.Repo + "-" + a.ID
	if used, err := usedBefore(a.Name); err != nil {
		return err
	} else if used || s.hadName(a.Name) {
		a.Repo = own
	}
	a.Open = !q.Encrypted
	if err = storage.PrepareStorage(base); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	err = enrolWith(ctx, a, first)
	if errors.Is(err, storage.AddressTaken) && a.Repo != own {
		// An earlier attempt or another server was here first. Leave it alone
		// and take an address of our own.
		if s.usesAddress(a.Repo) {
			return storage.InUse
		}
		a.Repo = own
		err = enrolWith(ctx, a, first)
	}
	if err != nil {
		return err
	}
	return s.reloadTenant(name)
}

// Startup, enrolment and vault activation must attach the same server policies.
func (s *Service) managedTenant(r storage.Repository) (*Tenant, error) {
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
	a, err := account.LoadAccount(name)
	if err != nil {
		return err
	}
	r, err := storage.For(a)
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

func Enrol(ctx context.Context, name, repo string, allowReseller, encrypt bool) error {
	a, err := enrollment(name, repo, allowReseller)
	if err != nil {
		return err
	}
	a.Open = !encrypt
	return storage.Initialise(ctx, a)
}

func enrollment(name, repo string, allowReseller bool) (account.Account, error) {
	if !system.ValidRepo(repo) {
		return account.Account{}, refuse.Invalid
	}
	who, details, err := account.InspectAccount(name)
	if err != nil {
		return account.Account{}, err
	}
	owner := details.Owner
	a := account.Account{Identity: who, Repo: repo, ID: system.Token(), Domain: details.Domain}
	if allowReseller {
		if owner == "root" || owner == name {
			return account.Account{}, errors.New("no reseller owns this account")
		}
		res, _, err := account.Identify(owner)
		if err != nil {
			return account.Account{}, err
		}
		a.Reseller = &res
	}
	if !a.ValidReseller() {
		return account.Account{}, refuse.Invalid
	}
	return a, nil
}
