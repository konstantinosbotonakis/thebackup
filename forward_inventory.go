package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const forwardIndexName = "thebackup-forwarders.json"
const maxForwardRules = 10000
const maxForwardBytes = 8 << 20

var forwardUnavailable = refuse(http.StatusBadRequest, "cPanel could not confirm the forwarding rules")
var forwardChanged = refuse(http.StatusConflict, "forwarding rules or domain ownership changed. Review the current rules again")
var forwardUnverified = errors.New("forwarding change could not be verified")
var forwardRejected = errors.New("cPanel did not apply the forwarding change")
var forwardLoop = refuse(http.StatusBadRequest, "these rules could create a mail forwarding loop")

type forwardRule struct{ From, To string }

func (r forwardRule) domain() bool { return !strings.Contains(r.From, "@") }
func routingDomain(value string) string {
	if _, domain, ok := strings.Cut(value, "@"); ok {
		return domain
	}
	return value
}
func (r forwardRule) valid() bool {
	if strings.EqualFold(r.From, r.To) {
		return false
	}
	if r.domain() {
		return zoneName(r.From) && zoneName(r.To)
	}
	// Keep case-sensitive destination local parts intact. cPanel source
	// addresses and domains are canonical lowercase.
	return validMailbox(r.From) && validMailbox(strings.ToLower(r.To)) && zoneName(routingDomain(r.To)) && asciiAddress(r.To)
}
func asciiAddress(v string) bool {
	for i := range len(v) {
		if v[i] >= 128 {
			return false
		}
	}
	return true
}

func orderForward(a, b forwardRule) int {
	if d := cmp.Compare(a.From, b.From); d != 0 {
		return d
	}
	return cmp.Compare(a.To, b.To)
}

type forwardIndex struct {
	Version             int
	Account, Repository string
	Domains             []string
	Rules               []forwardRule
	Skipped             int
}

type forwardLive struct {
	Domains   map[string]bool
	Rules     []forwardRule
	Protected map[string]bool
	Skipped   int
}

type forwardRow struct{ Dest, Forward string }

// UAPI's "dest" is the source. Never feed an Exim instruction, pipe,
// system user or catch-all address into the email-to-email API.
func (v *forwardLive) collect(rows []forwardRow, domain string) error {
	if rows == nil || len(rows) > maxForwardRules {
		return forwardUnavailable
	}
	for _, row := range rows {
		from := strings.ToLower(row.Dest)
		if !asciiAddress(row.Dest) || strings.ContainsAny(row.Forward, "\x00\r\n") || from == "" || row.Forward == "" {
			return forwardUnavailable
		}
		if domain != "" && (from == "*" || from == "*@"+domain) {
			v.Skipped++
			continue
		}
		if !v.Domains[routingDomain(from)] || domain != "" && routingDomain(from) != domain {
			return forwardUnavailable
		}
		if domain == "" && !zoneName(from) || domain != "" && !validMailbox(from) {
			v.Skipped++
			continue
		}
		// cPanel versions may report multiple recipients as separate rows
		// or as one comma-separated address list. Treat a mixed row as opaque.
		start := len(v.Rules)
		for to := range strings.SplitSeq(row.Forward, ",") {
			to = strings.TrimSpace(to)
			if domain == "" {
				if !asciiAddress(to) {
					return forwardUnavailable
				}
				to = strings.ToLower(to)
			}
			r := forwardRule{from, to}
			if !r.valid() || domain == "" && len(v.Rules) > start {
				v.Rules = v.Rules[:start]
				v.Protected[from] = true
				v.Skipped++
				break
			}
			if len(v.Rules) >= maxForwardRules {
				return tooLarge
			}
			v.Rules = append(v.Rules, r)
		}
	}
	return nil
}

const forwardBatchSize = 32

type forwardResponse struct {
	Status int
	Errors []json.RawMessage
	Data   []forwardRow
}

// Only read calls go into Batch::strict. Its outer status alone is not
// sufficient. Require every requested lookup in order, even empty ones.
func (v *forwardLive) collectBatch(domains []string, results []forwardResponse) error {
	if len(results) != len(domains) {
		return forwardUnavailable
	}
	for i, item := range results {
		if item.Status != 1 || len(item.Errors) != 0 {
			return forwardUnavailable
		}
		if err := v.collect(item.Data, domains[i]); err != nil {
			return err
		}
	}
	return nil
}

func (a Account) forwardInventory(ctx context.Context) (forwardLive, error) {
	v := forwardLive{Protected: map[string]bool{}}
	domains, err := a.dnsDomains(ctx)
	if err != nil || len(domains) == 0 {
		return v, forwardUnavailable
	}
	v.Domains = domains
	// One account-wide domain list, then an address list for each domain.
	names := append([]string{""}, slices.Sorted(maps.Keys(domains))...)
	for batch := range slices.Chunk(names, forwardBatchSize) {
		params := make(map[string]string, len(batch))
		for i, domain := range batch {
			command := []any{"Email", "list_domain_forwarders"}
			if domain != "" {
				command = []any{"Email", "list_forwarders", map[string]string{"domain": domain}}
			}
			value, err := json.Marshal(command)
			if err != nil {
				return v, err
			}
			params["command-"+strconv.Itoa(i)] = string(value)
		}
		var results []forwardResponse
		if a.uapi(ctx, "Batch", "strict", params, &results) != nil {
			return v, forwardUnavailable
		}
		if err = v.collectBatch(batch, results); err != nil {
			return v, err
		}
	}
	slices.SortFunc(v.Rules, orderForward)
	for i, r := range v.Rules {
		if i > 0 && v.Rules[i-1].From == r.From && (v.Rules[i-1] == r || r.domain()) {
			return v, forwardUnavailable
		}
	}
	return v, nil
}

func (r Repository) stageForwarders(ctx context.Context, dir string, p BackupPlan) error {
	explicit := p.Scope.has("forwarders")
	if !explicit && p.ID != "" && !p.Scope.has("account") {
		return nil
	}
	path := filepath.Join(dir, forwardIndexName)
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return invalid
	}
	// Full captures retain the native va and vad package data even when
	// the host has disabled email. Explicit selection requires a valid list.
	if !explicit {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	live, err := r.forwardInventory(ctx)
	if err != nil {
		if explicit {
			return err
		}
		return nil
	}
	index := forwardIndex{1, r.Name, r.ID, slices.Sorted(maps.Keys(live.Domains)), live.Rules, live.Skipped}
	b, err := json.Marshal(index)
	if err != nil {
		return err
	}
	if len(b) >= maxForwardBytes {
		return tooLarge
	}
	return writeJSON(path, index)
}

func (r Repository) savedForwarders(ctx context.Context, id string) (forwardIndex, error) {
	var index forwardIndex
	node, _, err := r.browse(ctx, id, forwardIndexName)
	if err != nil {
		return index, err
	}
	if node.Type != "file" || node.Size <= 0 || node.Size > maxForwardBytes {
		return index, invalid
	}
	var data bounded
	if err = r.run(ctx, r.Work, &data, "dump", id, "/"+forwardIndexName); err != nil {
		return index, err
	}
	defer clear(data.Bytes())
	if int64(data.Len()) != node.Size || readJSON(bytes.NewReader(data.Bytes()), &index) != nil || index.Version != 1 || index.Account != r.Name || index.Repository != r.ID || index.Skipped < 0 || len(index.Rules) > maxForwardRules {
		return index, invalid
	}
	owned := map[string]bool{}
	for _, d := range index.Domains {
		if !zoneName(d) || owned[d] {
			return index, invalid
		}
		owned[d] = true
	}
	for i, rule := range index.Rules {
		if !rule.valid() || !owned[routingDomain(rule.From)] || i > 0 && (orderForward(index.Rules[i-1], rule) >= 0 || rule.domain() && index.Rules[i-1].From == rule.From) {
			return index, invalid
		}
	}
	return index, nil
}
