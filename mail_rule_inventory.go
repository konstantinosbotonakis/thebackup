package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type routeIndex struct {
	Version             int
	Account, Repository string
	Kind                routeKind
	Domains             []string
	Entries             []mailRoute
	Skipped             int
}

// Unsupported rules participate in comparison and ordering, but their raw
// content never enters a portable index, queue entry or review response.
type routeSlot struct {
	Route             mailRoute
	Protected, NameID string
}
type routeLive struct {
	Domains, Boxes, Forwarded map[string]bool
	Lists                     map[string][]routeSlot
}

func (v routeLive) index(r Repository, k routeKind) routeIndex {
	x := routeIndex{Version: 1, Account: r.Name, Repository: r.ID, Kind: k, Domains: slices.Sorted(maps.Keys(v.Domains))}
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
func (i routeIndex) valid(r Repository, k routeKind) bool {
	if i.Version != 1 || i.Kind != k || i.Account != r.Name || i.Repository != r.ID || len(i.Domains) == 0 || i.Skipped < 0 || i.Skipped > maxRoutingRules || len(i.Entries) > maxRoutingRules-i.Skipped {
		return false
	}
	for n, d := range i.Domains {
		if !zoneName(d) || n > 0 && i.Domains[n-1] >= d {
			return false
		}
	}
	seen := map[string]bool{}
	for n, e := range i.Entries {
		if !e.valid(k, r.Name) || n > 0 && i.Entries[n-1].Scope > e.Scope {
			return false
		}
		if _, ok := slices.BinarySearch(i.Domains, routingDomain(e.Scope)); k != globalFilters && !ok {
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

func (a Account) routingBoxes(ctx context.Context, domains map[string]bool) (map[string]bool, error) {
	var rows []struct {
		Email     string
		Suspended json.Number `json:"suspended_login"`
		Incoming  json.Number `json:"suspended_incoming"`
	}
	if a.uapi(ctx, "Email", "list_pops", map[string]string{"skip_main": "1", "no_validate": "0"}, &rows) != nil || rows == nil || len(rows) > maxMailboxCount {
		return nil, routeUnavailable
	}
	boxes := map[string]bool{}
	for _, row := range rows {
		name := strings.ToLower(row.Email)
		if _, duplicate := boxes[name]; duplicate || !asciiAddress(row.Email) || !mailboxName(name) || !domains[routingDomain(name)] {
			return nil, routeUnavailable
		}
		boxes[name] = row.Suspended == "0" && row.Incoming == "0"
	}
	return boxes, nil
}

func (v *routeLive) defaults(rows []defaultRow, account string) error {
	if rows == nil || len(rows) > maxRoutingRules {
		return routeUnavailable
	}
	for _, row := range rows {
		if !v.Domains[row.Domain] || v.Lists[row.Domain] != nil || row.DefaultAddress == "" {
			return routeUnavailable
		}
		r, ok := row.route(account)
		slot := routeSlot{Route: r}
		if !ok {
			slot = routeSlot{Protected: reviewDigest(row)}
		}
		v.Lists[row.Domain] = []routeSlot{slot}
	}
	return nil
}

func filterSlots(k routeKind, account, scope string, rows []filterRow) ([]routeSlot, error) {
	if rows == nil || len(rows) > maxRoutingRules {
		return nil, routeUnavailable
	}
	slots := make([]routeSlot, 0, len(rows))
	seen := map[string]bool{}
	for _, row := range rows {
		id := reviewDigest(strings.ToLower(row.FilterName))
		if row.FilterName == "" || seen[id] || row.Enabled != "1" && row.Enabled != "0" {
			return nil, routeUnavailable
		}
		seen[id] = true
		r, ok := row.route(k, account, scope)
		slot := routeSlot{NameID: id}
		if ok {
			slot.Route = r
		} else {
			slot.Protected = reviewDigest(row)
		}
		slots = append(slots, slot)
	}
	return slots, nil
}

func (a Account) mailboxFilterLists(ctx context.Context, v *routeLive, scopes map[string]bool) error {
	var names []string
	for box := range v.Boxes {
		if scopes == nil || scopes[box] {
			names = append(names, box)
		}
	}
	slices.Sort(names)
	total, size := 0, 0
	for batch := range slices.Chunk(names, forwardBatchSize) {
		params := map[string]string{}
		for i, name := range batch {
			cmd, err := json.Marshal([]any{"Email", "list_filters", map[string]string{"account": name}})
			if err != nil {
				return err
			}
			params["command-"+strconv.Itoa(i)] = string(cmd)
		}
		var results []struct {
			Status           int
			Errors, Warnings []json.RawMessage
			Data             []filterRow
		}
		if a.uapi(ctx, "Batch", "strict", params, &results) != nil || len(results) != len(batch) {
			return routeUnavailable
		}
		for i, item := range results {
			if item.Status != 1 || len(item.Errors)+len(item.Warnings) > 0 {
				return routeUnavailable
			}
			total += len(item.Data)
			if total > maxRoutingRules {
				return tooLarge
			}
			entries, err := filterSlots(mailboxFilters, a.Name, batch[i], item.Data)
			if err != nil {
				return err
			}
			b, err := json.Marshal(entries)
			if err != nil {
				return err
			}
			size += len(b)
			if size > maxRoutingBytes {
				return tooLarge
			}
			v.Lists[batch[i]] = entries
		}
	}
	return nil
}

// scopes limits per-mailbox queries to subjects of the saved rules.
// A capture uses nil and always enumerates every mailbox.
func (a Account) routeInventory(ctx context.Context, k routeKind, scopes map[string]bool) (routeLive, error) {
	v := routeLive{Lists: map[string][]routeSlot{}}
	if !k.valid() {
		return v, invalid
	}
	domains, err := a.dnsDomains(ctx)
	if err != nil || len(domains) == 0 {
		return v, routeUnavailable
	}
	v.Domains = domains
	if k == mailboxFilters || scopes != nil {
		v.Boxes, err = a.routingBoxes(ctx, domains)
		if err != nil {
			return v, err
		}
	}
	switch k {
	case defaultAddresses:
		var rows []defaultRow
		if a.uapi(ctx, "Email", "list_default_address", map[string]string{"user": a.Name}, &rows) != nil {
			return v, routeUnavailable
		}
		err = v.defaults(rows, a.Name)
	case globalFilters:
		var rows []filterRow
		if a.uapi(ctx, "Email", "list_filters", nil, &rows) != nil {
			return v, routeUnavailable
		}
		v.Lists[a.Name], err = filterSlots(k, a.Name, a.Name, rows)
	case mailboxFilters:
		err = a.mailboxFilterLists(ctx, &v, scopes)
	}
	if err != nil {
		return v, err
	}
	if scopes == nil {
		// Membership can change between the first and last UAPI batches.
		current, err := a.dnsDomains(ctx)
		if err != nil || !maps.Equal(current, domains) {
			return v, routeUnavailable
		}
		if k == mailboxFilters {
			boxes, err := a.routingBoxes(ctx, current)
			if err != nil || !maps.Equal(boxes, v.Boxes) {
				return v, routeUnavailable
			}
		}
		return v, nil
	}
	// A domain forwarder takes precedence over its default address. Local
	// redirects must end at an actual mailbox without additional forwarding.
	fw, e := a.forwardInventory(ctx)
	if e != nil || !maps.Equal(fw.Domains, v.Domains) {
		return v, routeUnavailable
	}
	v.Forwarded = maps.Clone(fw.Protected)
	for _, r := range fw.Rules {
		v.Forwarded[r.From] = true
	}
	return v, nil
}

func (r Repository) stageMailRules(ctx context.Context, dir string, p BackupPlan) error {
	full := p.ID == "" || p.Scope.has("account")
	if full {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	for _, k := range routeKinds {
		if !full && !p.Scope.has(string(k)) {
			continue
		}
		file := filepath.Join(dir, k.file())
		if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
			return invalid
		}
		live, err := r.routeInventory(ctx, k, nil)
		if err != nil {
			if full {
				continue
			}
			return err
		}
		index := live.index(r, k)
		b, err := json.Marshal(index)
		if err != nil || !index.valid(r, k) {
			return invalid
		}
		if len(b) >= maxRoutingBytes {
			return tooLarge
		}
		if err = writeJSON(file, index); err != nil {
			return err
		}
	}
	return nil
}

func (r Repository) savedMailRules(ctx context.Context, id string, k routeKind) (routeIndex, error) {
	var x routeIndex
	if !k.valid() || !digest.MatchString(id) {
		return x, invalid
	}
	node, _, err := r.browse(ctx, id, k.file())
	if err != nil {
		return x, err
	}
	if node.Type != "file" || node.Size <= 0 || node.Size > maxRoutingBytes {
		return x, invalid
	}
	var data bounded
	if err = r.run(ctx, r.Work, &data, "dump", id, "/"+k.file()); err != nil {
		return x, err
	}
	defer clear(data.Bytes())
	if int64(data.Len()) != node.Size || readJSON(bytes.NewReader(data.Bytes()), &x) != nil || !x.valid(r, k) {
		return x, invalid
	}
	return x, nil
}
