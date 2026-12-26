package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/dns"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

type RouteIndex struct {
	Version             int
	Account, Repository string
	Kind                plan.RouteKind
	Domains             []string
	Entries             []Route
	Skipped             int
}

// Unsupported rules participate in comparison and ordering, but their raw
// content never enters a portable index, queue entry or review response.
type RouteSlot struct {
	Route             Route
	Protected, NameID string
}
type RouteLive struct {
	Domains, Boxes, Forwarded map[string]bool
	Lists                     map[string][]RouteSlot
}

func (v RouteLive) Index(r storage.Repository, k plan.RouteKind) RouteIndex {
	x := RouteIndex{Version: 1, Account: r.Name, Repository: r.ID, Kind: k, Domains: slices.Sorted(maps.Keys(v.Domains))}
	for _, scope := range slices.Sorted(maps.Keys(v.Lists)) {
		for _, slot := range v.Lists[scope] {
			if slot.Protected != "" {
				x.Skipped++
				continue
			}
			x.Entries = append(x.Entries, slot.Route)
		}
	}
	return x
}
func (i RouteIndex) Valid(r storage.Repository, k plan.RouteKind) bool {
	if i.Version != 1 || i.Kind != k || !r.Knows(i.Account) || i.Repository != r.ID || len(i.Domains) == 0 || i.Skipped < 0 || i.Skipped > maxRoutingRules || len(i.Entries) > maxRoutingRules-i.Skipped {
		return false
	}
	for n, d := range i.Domains {
		if !plan.ZoneName(d) || n > 0 && i.Domains[n-1] >= d {
			return false
		}
	}
	seen := map[string]bool{}
	for n, e := range i.Entries {
		if !e.Valid(k, i.Account) || n > 0 && i.Entries[n-1].Scope > e.Scope {
			return false
		}
		if _, ok := slices.BinarySearch(i.Domains, RoutingDomain(e.Scope)); k != plan.GlobalFilters && !ok {
			return false
		}
		id := e.Scope + "\x00" + strings.ToLower(e.Name)
		if seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func routingBoxes(ctx context.Context, a account.Account, domains map[string]bool) (map[string]bool, error) {
	var rows []struct {
		Email     string
		Suspended signIn      `json:"suspended_login"`
		Incoming  json.Number `json:"suspended_incoming"`
	}
	if err := a.UAPI(ctx, "Email", "list_pops", map[string]string{"skip_main": "1", "no_validate": "0"}, &rows); err != nil {
		return nil, err
	}
	if rows == nil || len(rows) > MaxMailboxCount {
		return nil, RouteUnavailable
	}
	boxes := map[string]bool{}
	for _, row := range rows {
		name := strings.ToLower(row.Email)
		if _, duplicate := boxes[name]; duplicate || !asciiAddress(row.Email) || !MailboxName(name) && !leftOut(name) || !domains[RoutingDomain(name)] {
			return nil, RouteUnavailable
		}
		if leftOut(name) {
			continue
		}
		boxes[name] = row.Suspended == "0" && row.Incoming == "0"
	}
	return boxes, nil
}

func (v *RouteLive) defaults(rows []defaultRow, account string) error {
	if rows == nil || len(rows) > maxRoutingRules {
		return RouteUnavailable
	}
	for _, row := range rows {
		if !v.Domains[row.Domain] || v.Lists[row.Domain] != nil || row.DefaultAddress == "" {
			return RouteUnavailable
		}
		r, ok := row.route(account)
		slot := RouteSlot{Route: r}
		if !ok {
			slot = RouteSlot{Protected: system.ReviewDigest(row)}
		}
		v.Lists[row.Domain] = []RouteSlot{slot}
	}
	return nil
}

func FilterSlots(k plan.RouteKind, account, scope string, rows []FilterRow) ([]RouteSlot, error) {
	if rows == nil || len(rows) > maxRoutingRules {
		return nil, RouteUnavailable
	}
	slots := make([]RouteSlot, 0, len(rows))
	seen := map[string]bool{}
	for _, row := range rows {
		id := system.ReviewDigest(strings.ToLower(row.FilterName))
		if row.FilterName == "" || seen[id] || row.Enabled != "1" && row.Enabled != "0" {
			return nil, RouteUnavailable
		}
		seen[id] = true
		r, ok := row.route(k, account, scope)
		slot := RouteSlot{NameID: id}
		if ok {
			slot.Route = r
		} else {
			slot.Protected = system.ReviewDigest(row)
		}
		slots = append(slots, slot)
	}
	return slots, nil
}

func mailboxFilterLists(ctx context.Context, a account.Account, v *RouteLive, scopes map[string]bool) error {
	var names []string
	for box := range v.Boxes {
		if scopes == nil || scopes[box] {
			names = append(names, box)
		}
	}
	slices.Sort(names)
	total, size := 0, 0
	for batch := range slices.Chunk(names, forwardBatchSize) {
		questions := make([]account.Question, len(batch))
		for i, name := range batch {
			questions[i] = account.Question{Module: "Email", Function: "list_filters", Arguments: map[string]string{"account": name}}
		}
		var results []struct {
			Status           int
			Errors, Warnings []json.RawMessage
			Data             []FilterRow
		}
		if err := a.Batch(ctx, questions, &results); err != nil {
			a.Unread("mailbox filters", err)
			return RouteUnavailable
		}
		if len(results) != len(batch) {
			return RouteUnavailable
		}
		for i, item := range results {
			if item.Status != 1 || len(item.Errors)+len(item.Warnings) > 0 {
				return RouteUnavailable
			}
			total += len(item.Data)
			if total > maxRoutingRules {
				return refuse.TooLarge
			}
			entries, err := FilterSlots(plan.MailboxFilters, a.Name, batch[i], item.Data)
			if err != nil {
				return err
			}
			b, err := json.Marshal(entries)
			if err != nil {
				return err
			}
			size += len(b)
			if size > maxRoutingBytes {
				return refuse.TooLarge
			}
			v.Lists[batch[i]] = entries
		}
	}
	return nil
}

// scopes limits per-mailbox queries to subjects of the saved rules.
// A capture uses nil and always enumerates every mailbox.
func RouteInventory(ctx context.Context, a account.Account, k plan.RouteKind, scopes map[string]bool) (RouteLive, error) {
	v := RouteLive{Lists: map[string][]RouteSlot{}}
	if !k.Valid() {
		return v, refuse.Invalid
	}
	domains, err := dns.Domains(ctx, a)
	if err != nil || len(domains) == 0 {
		return v, RouteUnavailable
	}
	v.Domains = domains
	var defaults []defaultRow
	var filters []FilterRow
	var fw ForwardLive
	if err = system.Together(
		func() (err error) {
			if k == plan.MailboxFilters || scopes != nil {
				v.Boxes, err = routingBoxes(ctx, a, domains)
			}
			return err
		},
		func() error {
			switch k {
			case plan.DefaultAddresses:
				return a.UAPI(ctx, "Email", "list_default_address", map[string]string{"user": a.Name}, &defaults)
			case plan.GlobalFilters:
				return a.UAPI(ctx, "Email", "list_filters", nil, &filters)
			}
			return nil
		},
		func() (err error) {
			if scopes != nil {
				fw, err = forwardRules(ctx, a, domains)
			}
			return err
		},
	); err != nil {
		a.Unread(string(k), err)
		return v, RouteUnavailable
	}
	switch k {
	case plan.DefaultAddresses:
		err = v.defaults(defaults, a.Name)
	case plan.GlobalFilters:
		v.Lists[a.Name], err = FilterSlots(k, a.Name, a.Name, filters)
	case plan.MailboxFilters:
		err = mailboxFilterLists(ctx, a, &v, scopes)
	}
	if err != nil {
		return v, err
	}
	if scopes == nil {
		// Membership can change between the first and last UAPI batches.
		current, err := dns.Domains(ctx, a)
		if err != nil || !maps.Equal(current, domains) {
			return v, RouteUnavailable
		}
		if k == plan.MailboxFilters {
			boxes, err := routingBoxes(ctx, a, current)
			if err != nil || !maps.Equal(boxes, v.Boxes) {
				return v, RouteUnavailable
			}
		}
		return v, nil
	}
	// A domain forwarder takes precedence over its default address. Local
	// redirects must end at an actual mailbox without additional forwarding.
	v.Forwarded = maps.Clone(fw.Protected)
	for _, r := range fw.Rules {
		v.Forwarded[r.From] = true
	}
	return v, nil
}

func StageMailRules(ctx context.Context, r storage.Repository, dir string, p plan.BackupPlan) error {
	full := p.ID == "" || p.Scope.Has("account")
	if full {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	for _, k := range plan.RouteKinds {
		if !full && !p.Scope.Has(string(k)) {
			continue
		}
		file := filepath.Join(dir, k.File())
		if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
			return refuse.Invalid
		}
		live, err := RouteInventory(ctx, r.Account, k, nil)
		if err != nil {
			if full {
				continue
			}
			return err
		}
		index := live.Index(r, k)
		b, err := json.Marshal(index)
		if err != nil || !index.Valid(r, k) {
			return refuse.Invalid
		}
		if len(b) >= maxRoutingBytes {
			return refuse.TooLarge
		}
		if err = system.WriteJSON(file, index); err != nil {
			return err
		}
	}
	return nil
}

func SavedMailRules(ctx context.Context, r storage.Repository, id string, k plan.RouteKind) (RouteIndex, error) {
	var x RouteIndex
	if !k.Valid() || !system.Digest.MatchString(id) {
		return x, refuse.Invalid
	}
	node, _, err := r.Browse(ctx, id, k.File())
	if err != nil {
		return x, err
	}
	if node.Type != "file" || node.Size <= 0 || node.Size > maxRoutingBytes {
		return x, refuse.Invalid
	}
	var data system.Bounded
	if err = r.Run(ctx, r.Work, &data, "dump", id, "/"+k.File()); err != nil {
		return x, err
	}
	defer clear(data.Bytes())
	if int64(data.Len()) != node.Size || system.ReadJSON(bytes.NewReader(data.Bytes()), &x) != nil || !x.Valid(r, k) {
		return x, refuse.Invalid
	}
	// The filters of the whole account carry its name.
	for i := range x.Entries {
		if x.Entries[i].Scope == x.Account {
			x.Entries[i].Scope = r.Name
		}
	}
	return x, nil
}
