package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

var dnsChanged = refuse(http.StatusConflict, "DNS zone changed since review")
var dnsUnverified = errors.New("DNS update could not be verified")

const dnsUndoLifetime = 24 * time.Hour

type dnsSelection struct {
	Revision string
	Groups   []int
}

type dnsChange struct {
	Name, Kind      string
	Current, Backup []dnsRecord
}

type dnsReview struct {
	Zone, Revision       string
	Serial               uint32
	Protected, Identical int
	Changes              []dnsChange
}

type dnsHistory struct {
	Zone, After string
	Before      dnsZone
}

func (t *Tenant) dnsAccess(uid uint32, s State) bool {
	return t.permits(uid, "dns", s.DNSRecovery)
}

// authorizeDNS also asks cPanel. The administrator can take the zone editor
// away from a hosting plan.
func (t *Tenant) authorizeDNS(ctx context.Context, uid uint32) error {
	if !t.dnsAccess(uid, t.view()) || uid != 0 && t.repo.uapi(ctx, "Features", "has_feature", map[string]string{"name": "zoneedit"}, nil) != nil {
		return denied
	}
	return nil
}

func (a Account) dnsDomains(ctx context.Context) (map[string]bool, error) {
	var list struct {
		Main   string   `json:"main_domain"`
		Addon  []string `json:"addon_domains"`
		Parked []string `json:"parked_domains"`
		Sub    []string `json:"sub_domains"`
	}
	if err := a.uapi(ctx, "DomainInfo", "list_domains", map[string]string{"hide_temporary_domains": "1"}, &list); err != nil {
		return nil, err
	}
	owned := make(map[string]bool)
	for _, domain := range slices.Concat([]string{list.Main}, list.Addon, list.Sub, list.Parked) {
		name := strings.ToLower(domain)
		if zoneName(name) {
			owned[name] = true
		}
	}
	return owned, nil
}

func (r Repository) dnsFiles(ctx context.Context, point string) (map[string]int64, error) {
	owned, err := r.dnsDomains(ctx)
	if err != nil {
		return nil, err
	}
	_, nodes, err := r.browse(ctx, point, "dnszones")
	if errors.Is(err, missing) {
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

func (r Repository) backupZone(ctx context.Context, point, zone string) (dnsZone, error) {
	files, err := r.dnsFiles(ctx, point)
	if err != nil {
		return dnsZone{}, err
	}
	size, ok := files[zone]
	if !ok {
		return dnsZone{}, denied
	}
	if size > maxZoneBytes {
		return dnsZone{}, tooLarge
	}
	var buf bounded
	if err = r.run(ctx, r.Work, &buf, "dump", point, "/dnszones/"+zone+".db"); err != nil {
		return dnsZone{}, err
	}
	if int64(buf.Len()) != size {
		return dnsZone{}, badZone
	}
	return archivedZone(zone, buf.Bytes())
}

func (a Account) liveZone(ctx context.Context, zone string) (dnsZone, error) {
	domains, err := a.dnsDomains(ctx)
	if err != nil {
		return dnsZone{}, err
	}
	if !domains[zone] {
		return dnsZone{}, denied
	}
	var lines []dnsLine
	if err = a.uapi(ctx, "DNS", "parse_zone", map[string]string{"zone": zone}, &lines); err != nil {
		return dnsZone{}, err
	}
	return currentZone(zone, lines)
}

type recordKey struct{ Name, Kind string }

func (r dnsRecord) key() recordKey { return recordKey{r.Name, r.Kind} }

// Compare complete record sets so a round-robin server or a second MX
// value cannot disappear as a side effect of selecting one address.
func compareZones(zone string, live, backup dnsZone) dnsReview {
	sets := map[recordKey]*dnsChange{}
	group := func(r dnsRecord) *dnsChange {
		key := r.key()
		if sets[key] == nil {
			sets[key] = &dnsChange{Name: r.Name, Kind: r.Kind}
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
	review := dnsReview{Zone: zone, Serial: live.Serial, Protected: len(live.Protected) + 1}
	for _, c := range sets {
		if slices.EqualFunc(c.Current, c.Backup, func(a, b dnsRecord) bool { return a.TTL == b.TTL && slices.Equal(a.Data, b.Data) }) {
			review.Identical++
		} else {
			review.Changes = append(review.Changes, *c)
		}
	}
	slices.SortFunc(review.Changes, func(a, b dnsChange) int {
		if a.Name != b.Name {
			return strings.Compare(a.Name, b.Name)
		}
		return strings.Compare(a.Kind, b.Kind)
	})
	return review
}

func (t *Tenant) dnsPreview(ctx context.Context, uid uint32, point, zone string) (dnsReview, dnsZone, error) {
	var empty dnsReview
	s := t.view()
	p, ok := findPoint(s.Points, point)
	if !zoneName(zone) || !ok || !p.supports("dns") {
		return empty, dnsZone{}, denied
	}
	if err := t.authorizeDNS(ctx, uid); err != nil {
		return empty, dnsZone{}, err
	}
	backup, err := t.repo.backupZone(ctx, point, zone)
	if err != nil {
		return empty, dnsZone{}, err
	}
	live, err := t.repo.liveZone(ctx, zone)
	if err != nil {
		return empty, dnsZone{}, err
	}
	review := compareZones(zone, live, backup)
	review.Revision = reviewDigest([]any{t.repo.ID, uid, point, zone, live, backup})
	return review, live, nil
}

func (r dnsReview) selected(pick *dnsSelection, overwrite bool) ([]dnsChange, error) {
	if pick == nil || pick.Revision != r.Revision {
		return nil, dnsChanged
	}
	if len(pick.Groups) == 0 {
		return nil, invalid
	}
	seen := map[int]bool{}
	changes := make([]dnsChange, 0, len(pick.Groups))
	for _, i := range pick.Groups {
		if i < 0 || i >= len(r.Changes) || seen[i] {
			return nil, invalid
		}
		seen[i] = true
		c := r.Changes[i]
		if len(c.Current) > 0 && !overwrite {
			return nil, denied
		}
		changes = append(changes, c)
	}
	return changes, nil
}

// Use one serial-guarded request for the entire selection. Only use
// zero-based line numbers from the newest UAPI read, never the browser.
func zoneUpdate(zone string, live dnsZone, changes []dnsChange) (map[string]any, dnsZone, error) {
	expected := dnsZone{Authority: live.Authority, Protected: slices.Clone(live.Protected)}
	replace := map[recordKey]bool{}
	var add []string
	var remove []uint32
	for _, c := range changes {
		replace[recordKey{c.Name, c.Kind}] = true
		for _, r := range c.Backup {
			r.Line = nil
			b, err := json.Marshal(r)
			if err != nil {
				return nil, dnsZone{}, invalid
			}
			add = append(add, string(b))
			expected.Records = append(expected.Records, r)
		}
	}
	for _, r := range live.Records {
		if replace[r.key()] {
			if r.Line == nil {
				return nil, dnsZone{}, badZone
			}
			remove = append(remove, *r.Line)
		} else {
			r.Line = nil
			expected.Records = append(expected.Records, r)
		}
	}
	if len(add)+len(remove) == 0 || len(expected.Records)+len(expected.Protected) >= maxZoneRecords {
		return nil, dnsZone{}, invalid
	}
	if err := expected.validate(); err != nil {
		return nil, dnsZone{}, err
	}
	params := map[string]any{"zone": zone, "serial": strconv.FormatUint(uint64(live.Serial), 10)}
	if len(remove) > 0 {
		slices.Sort(remove)
		slices.Reverse(remove)
		params["remove"] = remove
	}
	if len(add) > 0 {
		params["add"] = add
	}
	return params, expected, nil
}

func zoneContent(z dnsZone) string {
	z.Records = slices.Clone(z.Records)
	for i := range z.Records {
		z.Records[i].Line = nil
	}
	z.Serial = 0
	return reviewDigest(z)
}

func (t *Tenant) dnsUndo(s State, id string, uid uint32, now time.Time) (Job, error) {
	i := s.jobIndex(id)
	if i < 0 || !digest.MatchString(id) || !t.dnsAccess(uid, s) {
		return Job{}, denied
	}
	j := s.Jobs[i]
	if !t.ownsJob(uid, j) || j.Action != "restoreDNS" || j.State != "Completed" || !now.Before(j.Finished.Add(dnsUndoLifetime)) {
		return Job{}, missing
	}
	if _, err := os.Stat(filepath.Join(t.repo.Work, "dnsundo-"+id)); err != nil {
		return Job{}, missing
	}
	return j, nil
}

func (t *Tenant) restoreDNS(ctx context.Context, j *Job) error {
	var live dnsZone
	var changes []dnsChange
	var err error
	r := t.repo
	zone := j.Target
	if j.Action == "undoDNS" {
		parent, err := t.dnsUndo(t.view(), j.Parent, j.UID, time.Now())
		if err != nil {
			return err
		}
		file, err := os.Open(filepath.Join(r.Work, "dnsundo-"+j.Parent))
		if err != nil {
			return missing
		}
		defer file.Close()
		var h dnsHistory
		if readJSON(file, &h) != nil || h.Zone != zone || reviewDigest(h) != parent.DNSUndoHash {
			return invalid
		}
		live, err = r.liveZone(ctx, zone)
		if err != nil {
			return err
		}
		if reviewDigest(live) != h.After {
			return dnsChanged
		}
		changes = compareZones(zone, live, h.Before).Changes
	} else {
		var review dnsReview
		review, live, err = t.dnsPreview(ctx, j.UID, j.Point, zone)
		if err != nil {
			return err
		}
		changes, err = review.selected(j.DNS, j.Overwrite)
		if err != nil {
			return err
		}
	}
	params, expected, err := zoneUpdate(zone, live, changes)
	if err != nil {
		return err
	}
	path := filepath.Join(r.Work, "dnsundo-"+j.ID)
	history := dnsHistory{Zone: zone, Before: live}
	if j.Action == "restoreDNS" {
		if err = writeJSON(path, history); err != nil {
			return err
		}
	}
	if err = t.authorizeDNS(ctx, j.UID); err != nil {
		return err
	}
	// No automatic retries. Once cPanel starts the write, finish the
	// read-back even if the user closes the panel or cancels the job.
	j.Stage = "applyDNS"
	if err = t.checkpoint(*j); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	var reply struct {
		Serial *uint32 `json:"new_serial"`
	}
	writeErr := r.uapiInput(finish, "DNS", "mass_edit_zone", params, &reply)
	actual, err := r.liveZone(finish, zone)
	if err != nil {
		return dnsUnverified
	}
	if writeErr != nil && reviewDigest(actual) == reviewDigest(live) {
		return writeErr
	}
	if actual.Serial == live.Serial || zoneContent(actual) != zoneContent(expected) || writeErr == nil && (reply.Serial == nil || *reply.Serial != actual.Serial) {
		return dnsUnverified
	}
	j.DNSChanges = len(changes)
	if j.Action == "undoDNS" {
		return os.Remove(filepath.Join(r.Work, "dnsundo-"+j.Parent))
	}
	history.After = reviewDigest(actual)
	if err = writeJSON(path, history); err != nil {
		return dnsUnverified
	}
	j.DNSUndoHash = reviewDigest(history)
	return nil
}
