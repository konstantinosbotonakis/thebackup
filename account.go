package main

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

const (
	version   = "0.1.0"
	configDir = "/etc/thebackup"
	dataDir   = "/var/lib/thebackup"
	socket    = "/run/thebackup/panel.sock"
	binary    = "/usr/local/thebackup/thebackup"
	resticBin = "/usr/local/thebackup/restic"
)

var (
	username = regexp.MustCompile(`^[a-z][a-z0-9]{0,15}$`)
	digest   = regexp.MustCompile("^[0-9a-f]{64}$")
	denied   = refuse(http.StatusForbidden, "access denied")
	invalid  = refuse(http.StatusBadRequest, "invalid request")
)

type Identity struct {
	Name          string
	UID, GID      uint32
	Home, Created string
}

type Account struct {
	Origin          *historyOrigin    `json:",omitempty"`
	History         []priorAccount    `json:",omitempty"`
	SeparateEnv     bool              `json:",omitempty"`
	Domain          string            `json:",omitempty"`
	ResellerRules   resellerRules     `json:",omitempty"`
	ResellerVersion string            `json:",omitempty"`
	RepositoryIDs   map[string]string `json:",omitempty"`
	Held            *recoveryHold     `json:",omitempty"`
	Copies          []Replica         `json:",omitempty"`
	Open            bool              `json:",omitempty"` // The primary accepts an empty password.
	Directory       string            `json:",omitempty"`
	Identity
	ID       string
	Repo     string
	Reseller *Identity
}

func token() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// Fingerprint deterministic, server-derived review data. Authorization is
// checked separately using the Unix peer and the live account identity.
func reviewDigest(v any) string {
	data, _ := json.Marshal(v)
	sum := sha256.Sum256(data)
	clear(data)
	return hex.EncodeToString(sum[:])
}

type accountDetails struct {
	Owner, Package, Domain string
	Suspended, Demo        bool
}

func identify(name string) (Identity, string, error) {
	who, details, err := inspectAccount(name)
	return who, details.Owner, err
}

func inspectAccount(name string) (Identity, accountDetails, error) {
	who, details, err := accountMetadata(name)
	if details.Suspended {
		return Identity{}, accountDetails{}, denied
	}
	return who, details, err
}

// Only the administrator's group backup path can explicitly select a
// suspended account. Login, restore and enrolment still use inspectAccount.
func accountMetadata(name string) (Identity, accountDetails, error) {
	var details accountDetails
	if !username.MatchString(name) || name == "root" {
		return Identity{}, accountDetails{}, denied
	}
	u, err := user.Lookup(name)
	if err != nil {
		return Identity{}, accountDetails{}, err
	}
	uid, e1 := strconv.ParseUint(u.Uid, 10, 32)
	gid, e2 := strconv.ParseUint(u.Gid, 10, 32)
	if e1 != nil || e2 != nil || uid == 0 || gid == 0 || !filepath.IsAbs(u.HomeDir) || u.HomeDir == "/" {
		return Identity{}, accountDetails{}, denied
	}
	f, err := os.Open("/var/cpanel/users/" + name)
	if err != nil {
		return Identity{}, accountDetails{}, err
	}
	defer f.Close()
	var created string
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
				return Identity{}, accountDetails{}, denied
			}
		}
	}
	if s.Err() != nil || created == "" || details.Owner == "" {
		return Identity{}, accountDetails{}, denied
	}
	if _, err := os.Lstat("/var/cpanel/suspended/" + name); err == nil {
		details.Suspended = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return Identity{}, accountDetails{}, denied
	}
	return Identity{name, uint32(uid), uint32(gid), u.HomeDir, created}, details, nil
}

// Recheck the live account generation. Neither a reused UID nor a stale
// reseller assignment should grant access to a former customer's data.
func (a Account) role(uid uint32) string {
	if uid == 0 {
		return "Administrator"
	}
	if a.Directory != "" || a.Held != nil {
		return ""
	}
	if uid != a.UID && (a.Reseller == nil || a.Reseller.UID != uid) {
		return ""
	}
	current, details, err := inspectAccount(a.Name)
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
		r, _, err := identify(owner)
		if err == nil && r == *a.Reseller {
			return "Reseller"
		}
	}
	return ""
}

func private(path string, dir bool) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if st.IsDir() != dir || (!dir && !st.Mode().IsRegular()) || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != 0 {
		return fmt.Errorf("%s must be private and root-owned", path)
	}
	return nil
}

func readJSON(r io.Reader, dst any) error {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return invalid
	}
	return nil
}

func writeJSON(path string, value any) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".state-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = json.NewEncoder(f).Encode(value); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func loadAccount(name string) (Account, error) { return readAccount(configDir, name) }

func readAccount(dir, name string) (Account, error) {
	var a Account
	if !username.MatchString(name) {
		return a, invalid
	}
	path := filepath.Join(dir, name+".json")
	if err := private(path, false); err != nil {
		return a, err
	}
	f, err := os.Open(path)
	if err != nil {
		return a, err
	}
	defer f.Close()
	if err = readJSON(f, &a); err != nil {
		return a, err
	}
	if a.Directory != "" {
		if a.UID != 0 || a.Reseller != nil || validDirectory(a.Directory, a.Repo) != nil {
			return a, invalid
		}
	} else if a.UID == 0 {
		return a, invalid
	}
	if !a.validHistory() || !a.validReseller() || a.Name != name || name == "root" || !digest.MatchString(a.ID) || !validRepo(a.Repo) {
		return a, invalid
	}
	if a.Held != nil && (a.Held.LocalState != "" && !digest.MatchString(a.Held.LocalState) || !digest.MatchString(a.Held.Snapshot) || a.Held.Policy.validate(a) != nil) {
		return a, invalid
	}
	if err = a.validateCopies(); err != nil {
		return a, err
	}
	return a, nil
}

func keyPath(a Account) string { return filepath.Join(configDir, a.ID+".key") }

func validRepo(repo string) bool {
	if strings.ContainsAny(repo, "\r\n\x00") {
		return false
	}
	if filepath.IsAbs(repo) {
		return filepath.Clean(repo) == repo && repo != "/"
	}
	return strings.HasPrefix(repo, "sftp:") || strings.HasPrefix(repo, "s3:") || strings.HasPrefix(repo, "b2:") || strings.HasPrefix(repo, "azure:") || strings.HasPrefix(repo, "gs:")
}
