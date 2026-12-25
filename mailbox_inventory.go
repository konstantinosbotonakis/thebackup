package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const mailboxIndexName = "thebackup-mailboxes.json"
const maxMailboxCount = 10000
const maxMailboxQuota = 1 << 32

var mailboxUnavailable = refuse(http.StatusBadRequest, "cPanel could not confirm the mailbox settings")
var mailboxChanged = refuse(http.StatusConflict, "mailbox or account settings changed. Compare the mailboxes again")
var mailboxUnverified = errors.New("mailbox change could not be verified")
var mailboxRejected = errors.New("cPanel did not apply the mailbox change")

type mailboxSettings struct {
	Address                         string
	QuotaMB                         int64
	Login, Incoming, Outgoing, Held bool
}

func (s mailboxSettings) restricted() bool { return s.Login || s.Incoming || s.Outgoing || s.Held }

type mailboxIndex struct {
	Version             int
	Account, Repository string
	Entries             []mailboxSettings
}

type mailboxRow struct {
	Email, Domain, User string
	Quota               json.Number `json:"_diskquota"`
	Used                json.Number `json:"_diskused"`
	Login               json.Number `json:"suspended_login"`
	Incoming            json.Number `json:"suspended_incoming"`
	Outgoing            json.Number `json:"suspended_outgoing"`
	Held                json.Number `json:"hold_outgoing"`
}

type mailboxLive struct {
	mailboxSettings
	used int64
}

func mailboxName(name string) bool {
	local, domain, _ := strings.Cut(name, "@")
	return validMailbox(name) && zoneName(domain) && local != "cpanel"
}

// Use the byte fields. The display quota can be localized or contain HTML.
// An absent restriction must never be treated as permission to recreate.
func parseMailboxes(rows []mailboxRow, domains map[string]bool) (map[string]mailboxLive, error) {
	if rows == nil || len(rows) > maxMailboxCount+1 {
		return nil, mailboxUnavailable
	}
	result := make(map[string]mailboxLive, len(rows))
	for _, row := range rows {
		if row.Email == "Main Account" {
			continue
		}
		name := strings.ToLower(row.Email)
		local, domain, _ := strings.Cut(name, "@")
		if !asciiAddress(row.Email) || !mailboxName(name) || !domains[domain] || !strings.EqualFold(row.Domain, domain) || !strings.EqualFold(row.User, local) {
			return nil, mailboxUnavailable
		}
		if _, duplicate := result[name]; duplicate || len(result) >= maxMailboxCount {
			return nil, mailboxUnavailable
		}
		quota, qerr := row.Quota.Int64()
		used, uerr := row.Used.Int64()
		if qerr != nil || quota < 0 || quota > maxMailboxQuota<<20 || quota%(1<<20) != 0 || uerr != nil || used < 0 {
			return nil, mailboxUnavailable
		}
		for _, flag := range []json.Number{row.Login, row.Incoming, row.Outgoing, row.Held} {
			if flag != "0" && flag != "1" {
				return nil, mailboxUnavailable
			}
		}
		result[name] = mailboxLive{mailboxSettings{name, quota >> 20, row.Login == "1", row.Incoming == "1", row.Outgoing == "1", row.Held == "1"}, used}
	}
	return result, nil
}

func (a Account) mailboxInventory(ctx context.Context, domains map[string]bool) (map[string]mailboxLive, error) {
	var rows []mailboxRow
	params := map[string]string{"get_restrictions": "1", "infinitylang": "0", "no_disk": "0", "no_validate": "0"}
	if a.uapi(ctx, "Email", "list_pops_with_disk", params, &rows) != nil {
		return nil, mailboxUnavailable
	}
	return parseMailboxes(rows, domains)
}

func (r Repository) stageMailboxes(ctx context.Context, dir string, p BackupPlan) error {
	explicit := p.Scope.has("mailboxes")
	if !explicit && p.ID != "" && !p.Scope.has("account") {
		return nil
	}
	path := filepath.Join(dir, mailboxIndexName)
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return invalid
	}
	// A full package still contains cPanel's native mail data on hosts
	// without the inventory API. Never advertise selective recovery there.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	domains, err := r.dnsDomains(ctx)
	var boxes map[string]mailboxLive
	if err == nil && len(domains) > 0 {
		boxes, err = r.mailboxInventory(ctx, domains)
	}
	if err != nil || boxes == nil {
		if explicit {
			return mailboxUnavailable
		}
		return ctx.Err()
	}
	idx := mailboxIndex{1, r.Name, r.ID, make([]mailboxSettings, 0, len(boxes))}
	for _, name := range slices.Sorted(maps.Keys(boxes)) {
		idx.Entries = append(idx.Entries, boxes[name].mailboxSettings)
	}
	return writeJSON(path, idx)
}

func (r Repository) decodeMailboxes(data []byte) ([]mailboxSettings, error) {
	var index mailboxIndex
	if readJSON(bytes.NewReader(data), &index) != nil || index.Version != 1 || index.Account != r.Name || index.Repository != r.ID || index.Entries == nil || len(index.Entries) > maxMailboxCount {
		return nil, invalid
	}
	// Require every flag and quota, including explicit false and zero.
	canonical, err := json.Marshal(index)
	if err != nil || !bytes.Equal(bytes.TrimSpace(data), canonical) {
		return nil, invalid
	}
	previous := ""
	for _, box := range index.Entries {
		if box.Address <= previous || !mailboxName(box.Address) || box.QuotaMB < 0 || box.QuotaMB > maxMailboxQuota {
			return nil, invalid
		}
		previous = box.Address
	}
	return index.Entries, nil
}

// Only immutable saved settings are reusable. Every page still checks the
// caller, storage policy, cPanel inventory and directory ownership. Approval
// and execution always reopen the encrypted backup.
type mailboxCache struct {
	mu    sync.Mutex
	pages map[string][]mailboxSettings
}

func (cache *mailboxCache) inventory(ctx context.Context, r Repository, uid uint32, q Request) ([]mailboxSettings, error) {
	if cache == nil || q.Action != "mailboxReview" || !q.Paged || q.Target != "" {
		return r.savedMailboxes(ctx, q.ID)
	}
	key := reviewDigest([]any{r.ID, r.Identity, r.Repo, r.expectedID(), q.ID, uid, q.grant})
	cache.mu.Lock()
	saved := cache.pages[key]
	cache.mu.Unlock()
	if saved != nil {
		if _, err := r.storageArgs(ctx, []string{"dump"}); err != nil {
			return nil, err
		}
		return saved, nil
	}
	entries, err := r.savedMailboxes(ctx, q.ID)
	if err != nil || len(entries) <= mailboxPageSize {
		return entries, err
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.pages == nil {
		cache.pages = make(map[string][]mailboxSettings)
	}
	if len(cache.pages) < 8 && cache.pages[key] == nil {
		cache.pages[key] = entries
		time.AfterFunc(45*time.Second, func() {
			cache.mu.Lock()
			delete(cache.pages, key)
			cache.mu.Unlock()
		})
	}
	return entries, nil
}

func (r Repository) savedMailboxes(ctx context.Context, id string) ([]mailboxSettings, error) {
	node, _, err := r.browse(ctx, id, mailboxIndexName)
	if err != nil {
		return nil, err
	}
	if node.Type != "file" || node.Size <= 0 || node.Size > 4<<20 {
		return nil, invalid
	}
	var data bounded
	if err = r.run(ctx, r.Work, &data, "dump", id, "/"+mailboxIndexName); err != nil {
		return nil, err
	}
	defer clear(data.Bytes())
	if int64(data.Len()) != node.Size {
		return nil, invalid
	}
	return r.decodeMailboxes(data.Bytes())
}
