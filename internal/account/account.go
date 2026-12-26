// Package account knows the accounts of the server: who they are, where their
// backups go and what cPanel says about them.
package account

import (
	"bufio"
	"errors"
	"io"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

type Identity struct {
	Name          string
	UID, GID      uint32
	Home, Created string
}

type Account struct {
	Origin          *HistoryOrigin    `json:",omitempty"`
	History         []PriorAccount    `json:",omitempty"`
	SeparateEnv     bool              `json:",omitempty"`
	Domain          string            `json:",omitempty"`
	ResellerRules   ResellerRules     `json:",omitempty"`
	ResellerVersion string            `json:",omitempty"`
	RepositoryIDs   map[string]string `json:",omitempty"`
	Held            *RecoveryHold     `json:",omitempty"`
	Copies          []Replica         `json:",omitempty"`
	Open            bool              `json:",omitempty"` // The primary accepts an empty password.
	Directory       string            `json:",omitempty"`
	Identity
	Former   []FormerName `json:",omitempty"` // The oldest first.
	ID       string
	Repo     string
	Reseller *Identity
}

type Details struct {
	Owner, Package, Domain string
	Suspended, Demo        bool
}

func Identify(name string) (Identity, string, error) {
	who, details, err := InspectAccount(name)
	return who, details.Owner, err
}

// Suspended is also the answer to everything else that needs an active account.
var Suspended = refuse.New(http.StatusConflict, "This account is suspended in WHM, so its backups are paused. Unsuspend it first.")

func InspectAccount(name string) (Identity, Details, error) {
	who, details, err := Metadata(name)
	if details.Suspended {
		return Identity{}, Details{}, Suspended
	}
	return who, details, err
}

// Only the administrator's group backup path can explicitly select a
// suspended account. Login, restore and enrolment still use inspectAccount.
func Metadata(name string) (Identity, Details, error) {
	var details Details
	if !system.Username.MatchString(name) || name == "root" {
		return Identity{}, Details{}, refuse.Denied
	}
	u, err := user.Lookup(name)
	if err != nil {
		return Identity{}, Details{}, err
	}
	uid, e1 := strconv.ParseUint(u.Uid, 10, 32)
	gid, e2 := strconv.ParseUint(u.Gid, 10, 32)
	if e1 != nil || e2 != nil || uid == 0 || gid == 0 || !filepath.IsAbs(u.HomeDir) || u.HomeDir == "/" {
		return Identity{}, Details{}, refuse.Denied
	}
	details, created, err := readDetails(name)
	if err != nil {
		return Identity{}, Details{}, err
	}
	return Identity{name, uint32(uid), uint32(gid), u.HomeDir, created}, details, nil
}

func suspension(name string) string { return "/var/cpanel/suspended/" + name }

// SuspendedNow tells whether WHM suspended the account, and since when if it
// says so. It leaves out the search for the login, so that the queue and the
// monitors can ask often.
func SuspendedNow(name string) (time.Time, bool) {
	if mark, err := os.Lstat(suspension(name)); err == nil {
		return mark.ModTime(), true
	}
	details, _, err := readDetails(name)
	return time.Time{}, err == nil && details.Suspended
}

func readDetails(name string) (details Details, created string, err error) {
	f, err := os.Open("/var/cpanel/users/" + name)
	if err != nil {
		return Details{}, "", err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		k, v, _ := strings.Cut(s.Text(), "=")
		switch k {
		case "STARTDATE":
			created = v
		case "OWNER":
			details.Owner = v
		case "PLAN":
			details.Package = v
		case "DNS":
			details.Domain = v
		case "DEMO":
			details.Demo = v == "1"
		case "SUSPENDED":
			switch v {
			case "1":
				details.Suspended = true
			case "0", "":
			default:
				return Details{}, "", refuse.Denied
			}
		}
	}
	if s.Err() != nil || created == "" || details.Owner == "" {
		return Details{}, "", refuse.Denied
	}
	if _, err := os.Lstat(suspension(name)); err == nil {
		details.Suspended = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return Details{}, "", refuse.Denied
	}
	return details, created, nil
}

// Recheck the live account generation. Neither a reused UID nor a stale
// reseller assignment should grant access to a former customer's data.
func (a Account) Role(uid uint32) string {
	if uid == 0 {
		return "Administrator"
	}
	if a.Directory != "" || a.Held != nil {
		return ""
	}
	if uid != a.UID && (a.Reseller == nil || a.Reseller.UID != uid) {
		return ""
	}
	current, details, err := InspectAccount(a.Name)
	if err != nil || current != a.Identity {
		return ""
	}
	if uid == a.UID {
		// Everybody knows the password of a demo account.
		if details.Demo {
			return ""
		}
		return "Account"
	}
	if owner := details.Owner; owner == a.Reseller.Name {
		r, _, err := Identify(owner)
		if err == nil && r == *a.Reseller {
			return "Reseller"
		}
	}
	return ""
}

func LoadAccount(name string) (Account, error) { return ReadAccount(system.ConfigDir, name) }

func ReadAccount(dir, name string) (Account, error) {
	var a Account
	if !system.Username.MatchString(name) {
		return a, refuse.Invalid
	}
	path := filepath.Join(dir, name+".json")
	if err := system.Private(path, false); err != nil {
		return a, err
	}
	f, err := os.Open(path)
	if err != nil {
		return a, err
	}
	defer f.Close()
	if err = system.ReadJSON(f, &a); err != nil {
		return a, err
	}
	if a.Directory != "" {
		if a.UID != 0 || a.Reseller != nil || system.ValidDirectory(a.Directory, a.Repo) != nil {
			return a, refuse.Invalid
		}
	} else if a.UID == 0 {
		return a, refuse.Invalid
	}
	if !a.ValidHistory() || !a.ValidReseller() || !validNames(a.Former) || a.Name != name || name == "root" || !system.Digest.MatchString(a.ID) || !system.ValidRepo(a.Repo) {
		return a, refuse.Invalid
	}
	if a.Held != nil && (a.Held.LocalState != "" && !system.Digest.MatchString(a.Held.LocalState) || !system.Digest.MatchString(a.Held.Snapshot) || a.Held.Policy.Validate(a) != nil) {
		return a, refuse.Invalid
	}
	if err = a.ValidateCopies(); err != nil {
		return a, err
	}
	return a, nil
}

func KeyPath(a Account) string { return filepath.Join(system.ConfigDir, a.ID+".key") }

var Present = refuse.New(http.StatusConflict, "An account, home directory or suspension record still exists, or its absence could not be verified.")

func (a Account) MissingAccount() bool {
	if a.Directory != "" || a.UID == 0 {
		return false
	}
	// Check the cheap path first when generating the server-wide list.
	if _, err := os.Lstat("/var/cpanel/users/" + a.Name); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	if dir, err := os.Stat("/var/cpanel/users"); err != nil || !dir.IsDir() {
		return false
	}
	return RequireAbsent(a.Name) == nil
}
func (a Account) Vacant() error {
	if !a.MissingAccount() {
		return Present
	}
	for _, p := range []string{a.Home, "/home/" + a.Name, "/var/cpanel/suspended/" + a.Name} {
		if !filepath.IsAbs(p) {
			return Present
		}
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			return Present
		}
	}
	return nil
}

var DBPrefix = regexp.MustCompile(`^[a-z0-9]{1,16}_$`)

func StorageRoots(dir string) (map[string]string, error) {
	dests := map[string]string{}
	file := filepath.Join(dir, "destinations")
	if err := system.Private(file, false); err == nil {
		f, err := os.Open(file)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		if err = system.ReadJSON(f, &dests); err != nil {
			return nil, err
		}
		if dests == nil {
			return nil, refuse.Invalid
		}
		for label, p := range dests {
			if !system.Username.MatchString(label) || label == "local" || !system.ValidRepo(p) {
				return nil, refuse.Invalid
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	dests["local"] = filepath.Join(system.DataDir, "repositories")
	return dests, nil
}

func RequireAbsent(name string) error {
	if !system.Username.MatchString(name) || name == "root" {
		return refuse.Invalid
	}
	_, err := user.Lookup(name)
	var unknown user.UnknownUserError
	if !errors.As(err, &unknown) {
		return errors.New("account exists or lookup failed")
	}
	if _, err = os.Lstat("/var/cpanel/users/" + name); !errors.Is(err, os.ErrNotExist) {
		return errors.New("cPanel account exists or metadata is unavailable")
	}
	return nil
}

var OnHold = refuse.New(http.StatusConflict, "recovered account is on hold")

func CopyPrivate(from, to string) error {
	if err := system.Private(from, false); err != nil {
		return err
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := io.Copy(out, in)
	return errors.Join(writeErr, out.Sync(), out.Close())
}

type Replica struct {
	Label, Repo, KeyID string
	Open               bool `json:",omitempty"` // Accepts an empty password.
}

func (a Account) ValidateCopies() error {
	labels := map[string]bool{}
	ids := map[string]bool{a.ID: true}
	destinations := map[string]bool{a.Repo: true}
	for _, cp := range a.Copies {
		if !system.Username.MatchString(cp.Label) || labels[cp.Label] || !system.Digest.MatchString(cp.KeyID) || ids[cp.KeyID] || !system.ValidRepo(cp.Repo) || destinations[cp.Repo] {
			return refuse.Invalid
		}
		if a.Directory != "" && system.ValidDirectory(a.Directory, cp.Repo) != nil {
			return refuse.Invalid
		}
		labels[cp.Label] = true
		ids[cp.KeyID] = true
		destinations[cp.Repo] = true
	}
	for key, id := range a.RepositoryIDs {
		if !ids[key] || !system.Digest.MatchString(id) {
			return refuse.Invalid
		}
	}
	return nil
}

var ResellerKeys = []string{"backup", "browse", "copy", "download", "original", "mysqlRestore", "mysqlReplace", "mysqlDownload", "mysqlUsers", "postgresRestore", "postgresReplace", "postgresDownload", "postgresUsers", "mail", "mailboxes", "mailRestrictions", "forwarders", "domainForwarders", string(plan.DefaultAddresses), string(plan.GlobalFilters), string(plan.MailboxFilters), "dns", "ssl", "ftp", "cron"}

type ResellerRules map[string]string

func (rules ResellerRules) Valid(global bool) bool {
	for key, value := range rules {
		if !slices.Contains(ResellerKeys, key) || value != "allow" && value != "deny" && !(global && value == "never") {
			return false
		}
	}
	return true
}
func (a Account) ValidReseller() bool {
	if a.ResellerVersion != "" && !system.Digest.MatchString(a.ResellerVersion) {
		return false
	}
	if a.Reseller == nil {
		return len(a.ResellerRules) == 0
	}
	owner := a.Reseller
	return a.Directory == "" && owner.Name != a.Name && owner.Name != "root" && system.Username.MatchString(owner.Name) && owner.UID != 0 && owner.UID != a.UID && owner.GID != 0 && owner.Created != "" && filepath.IsAbs(owner.Home) && a.ResellerRules.Valid(false) && (len(a.ResellerRules) == 0 || a.ResellerVersion != "")
}
