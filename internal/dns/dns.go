// Package dns restores DNS records.
package dns

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

var Changed = refuse.New(http.StatusConflict, "DNS zone changed since review")
var Unverified = errors.New("DNS update could not be verified")

const UndoLifetime = 24 * time.Hour

type Change struct {
	Name, Kind      string
	Current, Backup []dnsRecord
}

type Review struct {
	Zone, Revision       string
	Serial               uint32
	Protected, Identical int
	Skipped              int `json:",omitempty"` // Sets with unusual values, not offered.
	Changes              []Change
}

type History struct {
	Zone, After string
	Before      Zone
}

func Domains(ctx context.Context, a account.Account) (map[string]bool, error) {
	var list struct {
		Main   string   `json:"main_domain"`
		Addon  []string `json:"addon_domains"`
		Parked []string `json:"parked_domains"`
		Sub    []string `json:"sub_domains"`
	}
	if err := a.UAPI(ctx, "DomainInfo", "list_domains", map[string]string{"hide_temporary_domains": "1"}, &list); err != nil {
		return nil, err
	}
	owned := make(map[string]bool)
	for _, domain := range slices.Concat([]string{list.Main}, list.Addon, list.Sub, list.Parked) {
		name := strings.ToLower(domain)
		if plan.ZoneName(name) {
			owned[name] = true
		}
	}
	return owned, nil
}

func Files(ctx context.Context, r storage.Repository, point string) (map[string]int64, error) {
	owned, err := Domains(ctx, r.Account)
	if err != nil {
		return nil, err
	}
	_, nodes, err := r.Browse(ctx, point, "dnszones")
	if errors.Is(err, refuse.Missing) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	files := make(map[string]int64)
	for _, n := range nodes {
		name, ok := strings.CutSuffix(n.Name, ".db")
		if ok && owned[name] && n.Type == "file" && n.Size > 0 {
			files[name] = n.Size
		}
	}
	return files, nil
}

// OwnedZone names a zone that belongs to the account. Only Owned makes one, so
// nobody can read a zone without asking cPanel first who owns it.
type OwnedZone struct {
	account account.Account
	name    string
}

func Owned(ctx context.Context, a account.Account, zone string) (OwnedZone, error) {
	domains, err := Domains(ctx, a)
	if err != nil {
		return OwnedZone{}, err
	}
	if !domains[zone] {
		return OwnedZone{}, refuse.Denied
	}
	return OwnedZone{a, zone}, nil
}

// Saved reads the zone in the backup.
func (z OwnedZone) Saved(ctx context.Context, r storage.Repository, point string) (Zone, error) {
	if z.name == "" || r.Identity != z.account.Identity {
		return Zone{}, refuse.Denied
	}
	file := "dnszones/" + z.name + ".db"
	node, _, err := r.Browse(ctx, point, file)
	if err != nil {
		return Zone{}, err
	}
	if node.Type != "file" || node.Size <= 0 {
		return Zone{}, refuse.Denied
	}
	if node.Size > maxZoneBytes {
		return Zone{}, refuse.TooLarge
	}
	var buf system.Bounded
	if err = r.Run(ctx, r.Work, &buf, "dump", point, "/"+file); err != nil {
		return Zone{}, err
	}
	if int64(buf.Len()) != node.Size {
		return Zone{}, BadZone
	}
	return archivedZone(z.name, buf.Bytes())
}

// Live reads the zone in cPanel.
func (z OwnedZone) Live(ctx context.Context) (Zone, error) {
	if z.name == "" {
		return Zone{}, refuse.Denied
	}
	var lines []dnsLine
	if err := z.account.UAPI(ctx, "DNS", "parse_zone", map[string]string{"zone": z.name}, &lines); err != nil {
		return Zone{}, err
	}
	return currentZone(z.name, lines)
}

// Compare complete record sets so a round-robin server or a second MX
// value cannot disappear as a side effect of selecting one address.
func CompareZones(zone string, live, backup Zone) Review {
	sets := map[recordKey]*Change{}
	group := func(r dnsRecord) *Change {
		key := r.key()
		if sets[key] == nil {
			sets[key] = &Change{Name: r.Name, Kind: r.Kind}
		}
		return sets[key]
	}
	for _, r := range live.Records {
		c := group(r)
		c.Current = append(c.Current, r)
	}
	for _, r := range backup.Records {
		c := group(r)
		c.Backup = append(c.Backup, r)
	}
	review := Review{Zone: zone, Serial: live.Serial, Protected: len(live.Protected) + 1, Skipped: len(backup.Unusual)}
	for key, c := range sets {
		if live.unusual(key) || backup.unusual(key) {
			if !backup.unusual(key) {
				review.Skipped++
			}
			continue
		}
		if slices.EqualFunc(c.Current, c.Backup, func(a, b dnsRecord) bool { return a.TTL == b.TTL && slices.Equal(a.Data, b.Data) }) {
			review.Identical++
		} else {
			review.Changes = append(review.Changes, *c)
		}
	}
	slices.SortFunc(review.Changes, func(a, b Change) int {
		return recordKey{a.Name, a.Kind}.compare(recordKey{b.Name, b.Kind})
	})
	return review
}

func (r Review) Selected(pick *job.DNSSelection, overwrite bool) ([]Change, error) {
	if pick == nil || pick.Revision != r.Revision {
		return nil, Changed
	}
	if len(pick.Groups) == 0 {
		return nil, refuse.Invalid
	}
	seen := map[int]bool{}
	changes := make([]Change, 0, len(pick.Groups))
	for _, i := range pick.Groups {
		if i < 0 || i >= len(r.Changes) || seen[i] {
			return nil, refuse.Invalid
		}
		seen[i] = true
		c := r.Changes[i]
		if len(c.Current) > 0 && !overwrite {
			return nil, refuse.Denied
		}
		changes = append(changes, c)
	}
	return changes, nil
}

// Use one serial-guarded request for the entire selection. Only use
// zero-based line numbers from the newest UAPI read, never the browser.
func ZoneUpdate(zone string, live Zone, changes []Change) (map[string]string, Zone, error) {
	expected := Zone{Authority: live.Authority, Protected: live.Protected, Unusual: live.Unusual}
	replace := map[recordKey]bool{}
	var add []string
	var remove []uint32
	for _, c := range changes {
		replace[recordKey{c.Name, c.Kind}] = true
		for _, r := range c.Backup {
			r.Line = nil
			b, err := json.Marshal(r)
			if err != nil {
				return nil, Zone{}, refuse.Invalid
			}
			add = append(add, string(b))
			expected.Records = append(expected.Records, r)
		}
	}
	for _, r := range live.Records {
		if replace[r.key()] {
			if r.Line == nil {
				return nil, Zone{}, BadZone
			}
			remove = append(remove, *r.Line)
		} else {
			r.Line = nil
			expected.Records = append(expected.Records, r)
		}
	}
	if len(add)+len(remove) == 0 || len(expected.Records)+len(expected.Protected) >= maxZoneRecords {
		return nil, Zone{}, refuse.Invalid
	}
	if expected.aliasConflict(changes) {
		return nil, Zone{}, Alias
	}
	slices.SortFunc(expected.Records, recordOrder)
	params := map[string]string{"zone": zone, "serial": strconv.FormatUint(uint64(live.Serial), 10)}
	slices.Sort(remove)
	slices.Reverse(remove)
	lines := make([]string, len(remove))
	for i, line := range remove {
		lines[i] = strconv.FormatUint(uint64(line), 10)
	}
	account.Several(params, "add", add)
	account.Several(params, "remove", lines)
	return params, expected, nil
}

func ZoneContent(z Zone) string {
	z.Records = slices.Clone(z.Records)
	for i := range z.Records {
		z.Records[i].Line = nil
	}
	z.Serial = 0
	return system.ReviewDigest(z)
}
