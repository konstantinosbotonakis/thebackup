package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

const MaxMailboxCount = 10000
const MaxMailboxQuota = 1 << 32

var MailboxUnavailable = refuse.New(http.StatusBadRequest, "cPanel could not confirm the mailbox settings")
var MailboxChanged = refuse.New(http.StatusConflict, "mailbox or account settings changed. Compare the mailboxes again")
var MailboxUnverified = errors.New("mailbox change could not be verified")
var MailboxRejected = errors.New("cPanel did not apply the mailbox change")

type MailboxSettings struct {
	Address                         string
	QuotaMB                         int64
	Login, Incoming, Outgoing, Held bool
}

func (s MailboxSettings) restricted() bool { return s.Login || s.Incoming || s.Outgoing || s.Held }

type MailboxIndex struct {
	Version             int
	Account, Repository string
	Entries             []MailboxSettings
}

type mailboxRow struct {
	Email, Domain, User string
	Quota               json.Number `json:"_diskquota"`
	Shown               any         `json:"diskquota"`
	Used                json.Number `json:"_diskused"`
	Login               signIn      `json:"suspended_login"`
	Incoming            json.Number `json:"suspended_incoming"`
	Outgoing            json.Number `json:"suspended_outgoing"`
	Held                json.Number `json:"hold_outgoing"`
}

// signIn says whether a login is suspended. For a mailbox that is new in its
// cache, cPanel has not read the password file yet and answers null. Suspending
// a login changes that file, so such a mailbox is not suspended.
type signIn string

func (s *signIn) UnmarshalJSON(data []byte) error {
	if *s = signIn(strings.Trim(string(data), `"`)); *s == "null" {
		*s = "0"
	}
	return nil
}

type MailboxLive struct {
	MailboxSettings
	Used int64 `json:"-"`
}

func MailboxName(name string) bool {
	local, domain, _ := strings.Cut(name, "@")
	return ValidMailbox(name) && plan.ZoneName(domain) && local != "cpanel"
}

// Use the byte fields. The display quota can be localized or contain HTML. It
// only confirms that a mailbox without a byte quota, null in cPanel, has no limit.
// An absent restriction must never be treated as permission to recreate.
func parseMailboxes(rows []mailboxRow, domains map[string]bool) (map[string]MailboxLive, error) {
	if rows == nil || len(rows) > MaxMailboxCount+1 {
		return nil, MailboxUnavailable
	}
	result := make(map[string]MailboxLive, len(rows))
	for _, row := range rows {
		if row.Email == "Main Account" {
			continue
		}
		name := strings.ToLower(row.Email)
		local, domain, _ := strings.Cut(name, "@")
		if !asciiAddress(row.Email) || !MailboxName(name) && !leftOut(name) || !domains[domain] || !strings.EqualFold(row.Domain, domain) || !strings.EqualFold(row.User, local) {
			return nil, fmt.Errorf("%w: %+v", MailboxUnavailable, row)
		}
		if leftOut(name) {
			continue
		}
		if _, duplicate := result[name]; duplicate || len(result) >= MaxMailboxCount {
			return nil, fmt.Errorf("%w: %+v", MailboxUnavailable, row)
		}
		if row.Quota == "" && row.Shown == "unlimited" {
			row.Quota = "0"
		}
		quota, qerr := row.Quota.Int64()
		used, uerr := row.Used.Int64()
		if qerr != nil || quota < 0 || quota > MaxMailboxQuota<<20 || quota%(1<<20) != 0 || uerr != nil || used < 0 {
			return nil, fmt.Errorf("%w: %+v", MailboxUnavailable, row)
		}
		for _, flag := range []json.Number{json.Number(row.Login), row.Incoming, row.Outgoing, row.Held} {
			if flag != "0" && flag != "1" {
				return nil, fmt.Errorf("%w: %+v", MailboxUnavailable, row)
			}
		}
		result[name] = MailboxLive{MailboxSettings{name, quota >> 20, row.Login == "1", row.Incoming == "1", row.Outgoing == "1", row.Held == "1"}, used}
	}
	return result, nil
}

func MailboxInventory(ctx context.Context, a account.Account, domains map[string]bool) (map[string]MailboxLive, error) {
	var rows []mailboxRow
	params := map[string]string{"get_restrictions": "1", "infinitylang": "0", "no_disk": "0", "no_validate": "0"}
	err := a.UAPI(ctx, "Email", "list_pops_with_disk", params, &rows)
	var boxes map[string]MailboxLive
	if err == nil {
		boxes, err = parseMailboxes(rows, domains)
	}
	if err != nil {
		a.Unread("mailboxes", err)
		return nil, MailboxUnavailable
	}
	return boxes, nil
}

func StageMailboxes(ctx context.Context, r storage.Repository, dir string, p plan.BackupPlan) error {
	explicit := p.Scope.Has("mailboxes")
	if !explicit && p.ID != "" && !p.Scope.Has("account") {
		return nil
	}
	path := filepath.Join(dir, plan.MailboxIndexName)
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return refuse.Invalid
	}
	// A full package still contains cPanel's native mail data on hosts
	// without the inventory API. Never advertise selective recovery there.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	domains, err := dns.Domains(ctx, r.Account)
	var boxes map[string]MailboxLive
	if err == nil && len(domains) > 0 {
		boxes, err = MailboxInventory(ctx, r.Account, domains)
	}
	if err != nil || boxes == nil {
		if explicit {
			return MailboxUnavailable
		}
		return ctx.Err()
	}
	idx := MailboxIndex{1, r.Name, r.ID, make([]MailboxSettings, 0, len(boxes))}
	for _, name := range slices.Sorted(maps.Keys(boxes)) {
		idx.Entries = append(idx.Entries, boxes[name].MailboxSettings)
	}
	return system.WriteJSON(path, idx)
}

func DecodeMailboxes(r storage.Repository, data []byte) ([]MailboxSettings, error) {
	var index MailboxIndex
	if system.ReadJSON(bytes.NewReader(data), &index) != nil || index.Version != 1 || !r.Knows(index.Account) || index.Repository != r.ID || index.Entries == nil || len(index.Entries) > MaxMailboxCount {
		return nil, refuse.Invalid
	}
	// Require every flag and quota, including explicit false and zero.
	canonical, err := json.Marshal(index)
	if err != nil || !bytes.Equal(bytes.TrimSpace(data), canonical) {
		return nil, refuse.Invalid
	}
	previous := ""
	for _, box := range index.Entries {
		if box.Address <= previous || !MailboxName(box.Address) || box.QuotaMB < 0 || box.QuotaMB > MaxMailboxQuota {
			return nil, refuse.Invalid
		}
		previous = box.Address
	}
	return index.Entries, nil
}

func SavedMailboxes(ctx context.Context, r storage.Repository, id string) ([]MailboxSettings, error) {
	node, _, err := r.Browse(ctx, id, plan.MailboxIndexName)
	if err != nil {
		return nil, err
	}
	if node.Type != "file" || node.Size <= 0 || node.Size > 4<<20 {
		return nil, refuse.Invalid
	}
	var data system.Bounded
	if err = r.Run(ctx, r.Work, &data, "dump", id, "/"+plan.MailboxIndexName); err != nil {
		return nil, err
	}
	defer clear(data.Bytes())
	if int64(data.Len()) != node.Size {
		return nil, refuse.Invalid
	}
	return DecodeMailboxes(r, data.Bytes())
}
