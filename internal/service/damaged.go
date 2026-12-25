package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"

	"thebackup/internal/account"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// An account whose saved files cannot be read stays closed until somebody
// repairs them and starts the service again. All others work. It is neither a
// new account nor a deleted one, so nothing may enrol it, give it a key, write
// over its settings or expire its backups.
var (
	errSharedKey      = errors.New("two accounts use the same key")
	accountDamaged    = refuse.New(http.StatusConflict, "The saved files of this account cannot be read, so its backups have stopped. The service log names the file. Repair it and restart the service.")
	accountWaits      = refuse.New(http.StatusConflict, "This account already has settings on this server. Restart the service to use them.")
	damagedMayUseThis = refuse.New(http.StatusConflict, "The saved files of an account cannot be read, so nobody can tell whether it still uses this place. Repair them first. The account is marked in the list.")
)

// configured tells that an account has settings here, readable or not.
func configured(name string) bool {
	_, err := os.Lstat(filepath.Join(system.ConfigDir, name+".json"))
	return !errors.Is(err, os.ErrNotExist)
}

// mayEnrol refuses a name that already has settings. Only an account that the
// service does not know reaches this.
func (s *Service) mayEnrol(name string) error {
	switch {
	case s.damaged[name]:
		return accountDamaged
	case configured(name):
		return accountWaits
	}
	return nil
}

// openAccount reads one account at the start. owners holds the account of each
// key so far. Two accounts with one key are the only fault that has to stop the
// service, because each could expire the backups of the other.
func (s *Service) openAccount(name string, owners map[string]string) (*Tenant, error) {
	a, broken := account.LoadAccount(name)
	if broken != nil && system.Username.MatchString(name) {
		// Whatever can still be read tells about the keys.
		a = account.Account{}
		if data, err := os.ReadFile(filepath.Join(system.ConfigDir, name+".json")); err == nil {
			_ = json.Unmarshal(data, &a)
		}
	}
	for _, generation := range a.Generations() {
		for _, id := range generation.KeyIDs() {
			if other := owners[id]; other != "" && other != name {
				return nil, fmt.Errorf("%w: %s and %s", errSharedKey, other, name)
			}
			if system.Digest.MatchString(id) {
				owners[id] = name
			}
		}
	}
	if broken != nil {
		return nil, fmt.Errorf("its settings in %s: %w", filepath.Join(system.ConfigDir, name+".json"), broken)
	}
	if err := system.Private(account.KeyPath(a), false); err != nil {
		return nil, fmt.Errorf("its key: %w", err)
	}
	r, err := storage.For(a)
	if err != nil {
		return nil, fmt.Errorf("its storage settings in %s: %w", filepath.Join(system.ConfigDir, a.EnvFile()), err)
	}
	t, err := s.managedTenant(r)
	if err != nil {
		return nil, fmt.Errorf("its job history in %s: %w", r.Work, err)
	}
	return t, nil
}

func (s *Service) openAccounts(names []string) error {
	seen := lastSeen(seenPath)
	owners := map[string]string{}
	for _, name := range names {
		t, err := s.openAccount(name, owners)
		if err != nil && (s.pilot != nil || errors.Is(err, errSharedKey)) {
			return fmt.Errorf("account %s: %w", name, err)
		}
		if err != nil {
			log.Printf("the account %s cannot be read and has no backups until it is repaired: %v", name, err)
			s.damaged[name] = true
			continue
		}
		t.state.Seen = seen
		s.tenants[name] = t
	}
	return nil
}
