package account

import (
	"os/user"
	"slices"
	"strconv"
	"strings"
	"time"

	"thebackup/internal/system"
)

// FormerName is how cPanel called the account until somebody changed it. Backups
// from that time have the old name in them.
type FormerName struct {
	Name  string
	Until time.Time
}

func validNames(names []FormerName) bool {
	return !slices.ContainsFunc(names, func(f FormerName) bool { return !system.Username.MatchString(f.Name) || f.Until.IsZero() })
}

// Names are the present name and every former one.
func (a Account) Names() []string {
	names := []string{a.Name}
	for _, f := range a.Former {
		names = append(names, f.Name)
	}
	return names
}

func (a Account) Knows(name string) bool { return slices.Contains(a.Names(), name) }

// NameAt is what cPanel called the account at that time.
func (a Account) NameAt(at time.Time) string {
	for _, f := range a.Former {
		if at.Before(f.Until) {
			return f.Name
		}
	}
	return a.Name
}

// Successor finds the same account under another name. cPanel keeps the user
// number and the creation time when it renames one, and no other account has both.
func (i Identity) Successor() (Identity, Details, bool) {
	u, err := user.LookupId(strconv.FormatUint(uint64(i.UID), 10))
	if err != nil || u.Username == i.Name {
		return Identity{}, Details{}, false
	}
	who, details, err := Metadata(u.Username)
	return who, details, err == nil && who.UID == i.UID && who.Created == i.Created
}

// Renamed is the account with its new name. The key, the storage place and the
// histories of earlier accounts stay.
func (a Account) Renamed(live Identity, domain string, now time.Time) Account {
	old := FormerName{a.Name, now.UTC()}
	a.Identity, a.Domain, a.SeparateEnv = live, domain, true
	a.Former = append(slices.Clone(a.Former), old)
	a.History = slices.Clone(a.History)
	for i := range a.History {
		p := &a.History[i]
		p.Name, p.Former = live.Name, append(slices.Clone(p.Former), old)
	}
	return a
}

// Present is what cPanel calls a database or a login of one that has the account
// name in front. It renames them together with the account, unless the
// administrator chose otherwise.
func (a Account) Present(name string, live func(string) bool) string {
	if live(name) {
		return name
	}
	for _, f := range a.Former {
		// Older servers use only the first eight letters.
		for _, short := range []bool{false, true} {
			from, to := f.Name, a.Name
			if short {
				from, to = from[:min(8, len(from))], to[:min(8, len(to))]
			}
			if rest, ok := strings.CutPrefix(name, from+"_"); ok && live(to+"_"+rest) {
				return to + "_" + rest
			}
		}
	}
	return name
}
