package mail

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"net/http"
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

const maxForwardRules = 10000
const maxForwardBytes = 8 << 20

var ForwardUnavailable = refuse.New(http.StatusBadRequest, "cPanel could not confirm the forwarding rules")
var ForwardChanged = refuse.New(http.StatusConflict, "forwarding rules or domain ownership changed. Review the current rules again")
var ForwardUnverified = errors.New("forwarding change could not be verified")
var ForwardRejected = errors.New("cPanel did not apply the forwarding change")
var ForwardLoop = refuse.New(http.StatusBadRequest, "these rules could create a mail forwarding loop")

type ForwardRule struct{ From, To string }

func (r ForwardRule) Domain() bool { return !strings.Contains(r.From, "@") }
func RoutingDomain(value string) string {
	if _, domain, ok := strings.Cut(value, "@"); ok {
		return domain
	}
	return value
}
func (r ForwardRule) valid() bool {
	if strings.EqualFold(r.From, r.To) {
		return false
	}
	if r.Domain() {
		return plan.ZoneName(r.From) && plan.ZoneName(r.To)
	}
	// Keep case-sensitive destination local parts intact. cPanel source
	// addresses and domains are canonical lowercase.
	return ValidMailbox(r.From) && ValidMailbox(strings.ToLower(r.To)) && plan.ZoneName(RoutingDomain(r.To)) && asciiAddress(r.To)
}
func asciiAddress(v string) bool {
	for i := range len(v) {
		if v[i] >= 128 {
			return false
		}
	}
	return true
}

func orderForward(a, b ForwardRule) int {
	if d := cmp.Compare(a.From, b.From); d != 0 {
		return d
	}
	return cmp.Compare(a.To, b.To)
}

type ForwardIndex struct {
	Version             int
	Account, Repository string
	Domains             []string
	Rules               []ForwardRule
	Skipped             int
}

type ForwardLive struct {
	Domains   map[string]bool
	Rules     []ForwardRule
	Protected map[string]bool
	Skipped   int
}

type forwardRow struct{ Dest, Forward string }

// UAPI's "dest" is the source. Never feed an Exim instruction, pipe,
// system user or catch-all address into the email-to-email API.
func (v *ForwardLive) collect(rows []forwardRow, domain string) error {
	if rows == nil || len(rows) > maxForwardRules {
		return ForwardUnavailable
	}
	for _, row := range rows {
		from := strings.ToLower(row.Dest)
		if !asciiAddress(row.Dest) || strings.ContainsAny(row.Forward, "\x00\r\n") || from == "" || row.Forward == "" {
			return ForwardUnavailable
		}
		if domain != "" && (from == "*" || from == "*@"+domain) {
			v.Skipped++
			continue
		}
		if !v.Domains[RoutingDomain(from)] || domain != "" && RoutingDomain(from) != domain {
			return ForwardUnavailable
		}
		if domain == "" && !plan.ZoneName(from) || domain != "" && !ValidMailbox(from) {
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
					return ForwardUnavailable
				}
				to = strings.ToLower(to)
			}
			r := ForwardRule{from, to}
			if !r.valid() || domain == "" && len(v.Rules) > start {
				v.Rules = v.Rules[:start]
				v.Protected[from] = true
				v.Skipped++
				break
			}
			if len(v.Rules) >= maxForwardRules {
				return refuse.TooLarge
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
func (v *ForwardLive) collectBatch(domains []string, results []forwardResponse) error {
	if len(results) != len(domains) {
		return ForwardUnavailable
	}
	for i, item := range results {
		if item.Status != 1 || len(item.Errors) != 0 {
			return ForwardUnavailable
		}
		if err := v.collect(item.Data, domains[i]); err != nil {
			return err
		}
	}
	return nil
}

// unread logs why cPanel did not show some settings. A backup of the whole
// account goes on without them, and nobody would learn the reason. A hosting
// plan without the feature is no fault.
func unread(a account.Account, what string, err error) {
	if !strings.Contains(err.Error(), "do not have the feature") {
		log.Printf("%s: cannot read the %s: %v", a.Name, what, err)
	}
}

func ForwardInventory(ctx context.Context, a account.Account) (ForwardLive, error) {
	domains, err := dns.Domains(ctx, a)
	if err != nil || len(domains) == 0 {
		return ForwardLive{}, ForwardUnavailable
	}
	return forwardRules(ctx, a, domains)
}

func forwardRules(ctx context.Context, a account.Account, domains map[string]bool) (ForwardLive, error) {
	v := ForwardLive{Domains: domains, Protected: map[string]bool{}}
	// One account-wide domain list, then an address list for each domain.
	names := append([]string{""}, slices.Sorted(maps.Keys(domains))...)
	for batch := range slices.Chunk(names, forwardBatchSize) {
		questions := make([]account.Question, len(batch))
		for i, domain := range batch {
			questions[i] = account.Question{Module: "Email", Function: "list_domain_forwarders"}
			if domain != "" {
				questions[i] = account.Question{Module: "Email", Function: "list_forwarders", Arguments: map[string]string{"domain": domain}}
			}
		}
		var results []forwardResponse
		if err := a.Batch(ctx, questions, &results); err != nil {
			unread(a, "forwarders", err)
			return v, ForwardUnavailable
		}
		if err := v.collectBatch(batch, results); err != nil {
			return v, err
		}
	}
	return v, v.settle()
}

// The mail server delivers once, even if a rule stands twice in its list. Two
// destinations for a whole domain contradict each other.
func (v *ForwardLive) settle() error {
	slices.SortFunc(v.Rules, orderForward)
	v.Rules = slices.Compact(v.Rules)
	for i, r := range v.Rules {
		if i > 0 && r.Domain() && v.Rules[i-1].From == r.From {
			return ForwardUnavailable
		}
	}
	return nil
}

func StageForwarders(ctx context.Context, r storage.Repository, dir string, p plan.BackupPlan) error {
	explicit := p.Scope.Has("forwarders")
	if !explicit && p.ID != "" && !p.Scope.Has("account") {
		return nil
	}
	path := filepath.Join(dir, plan.ForwardIndexName)
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return refuse.Invalid
	}
	// Full captures retain the native va and vad package data even when
	// the host has disabled email. Explicit selection requires a valid list.
	if !explicit {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	live, err := ForwardInventory(ctx, r.Account)
	if err != nil {
		if explicit {
			return err
		}
		return nil
	}
	index := ForwardIndex{1, r.Name, r.ID, slices.Sorted(maps.Keys(live.Domains)), live.Rules, live.Skipped}
	b, err := json.Marshal(index)
	if err != nil {
		return err
	}
	if len(b) >= maxForwardBytes {
		return refuse.TooLarge
	}
	return system.WriteJSON(path, index)
}

func SavedForwarders(ctx context.Context, r storage.Repository, id string) (ForwardIndex, error) {
	var index ForwardIndex
	node, _, err := r.Browse(ctx, id, plan.ForwardIndexName)
	if err != nil {
		return index, err
	}
	if node.Type != "file" || node.Size <= 0 || node.Size > maxForwardBytes {
		return index, refuse.Invalid
	}
	var data system.Bounded
	if err = r.Run(ctx, r.Work, &data, "dump", id, "/"+plan.ForwardIndexName); err != nil {
		return index, err
	}
	defer clear(data.Bytes())
	if int64(data.Len()) != node.Size || system.ReadJSON(bytes.NewReader(data.Bytes()), &index) != nil || index.Version != 1 || index.Account != r.Name || index.Repository != r.ID || index.Skipped < 0 || len(index.Rules) > maxForwardRules {
		return index, refuse.Invalid
	}
	owned := map[string]bool{}
	for _, d := range index.Domains {
		if !plan.ZoneName(d) || owned[d] {
			return index, refuse.Invalid
		}
		owned[d] = true
	}
	for i, rule := range index.Rules {
		if !rule.valid() || !owned[RoutingDomain(rule.From)] || i > 0 && (orderForward(index.Rules[i-1], rule) >= 0 || rule.Domain() && index.Rules[i-1].From == rule.From) {
			return index, refuse.Invalid
		}
	}
	return index, nil
}
