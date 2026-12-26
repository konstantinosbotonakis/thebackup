package mail

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/ftp"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

const MailboxUndoLifetime = 24 * time.Hour

type MailboxComparison struct {
	Saved           MailboxSettings
	Current         *MailboxSettings
	Revision, Issue string
	Restrictions    *restrictionPlan `json:",omitempty"`
	PathID          string           `json:"-"`
}

type MailboxReview struct {
	Accounts []MailboxComparison
	Total    int
}

// Filter the immutable, sorted inventory before touching per-address files.
// Keep the original complete response for non-paged automation requests.
const MailboxPageSize = 50

func MailboxPage(entries []MailboxSettings, query string, cursor uint32) ([]MailboxSettings, int, error) {
	query = strings.ToLower(strings.TrimSpace(query))
	if len(query) > 254 || cursor > uint32(len(entries)) {
		return nil, 0, refuse.Invalid
	}
	page := make([]MailboxSettings, 0, min(MailboxPageSize, len(entries)))
	total := 0
	for _, saved := range entries {
		if !strings.Contains(saved.Address, query) {
			continue
		}
		if total >= int(cursor) && len(page) < MailboxPageSize {
			page = append(page, saved)
		}
		total++
	}
	if cursor != 0 && len(page) == 0 {
		return nil, 0, refuse.Invalid
	}
	return page, total, nil
}

type MailboxHistory struct {
	Before   MailboxSettings
	Revision string
}

type MailboxState struct {
	Domains map[string]bool
	Users   map[string]MailboxLive
	Maximum int64
}

func MailboxDir(address string) string {
	user, domain, _ := strings.Cut(address, "@")
	return "mail/" + domain + "/" + user
}

func CompareMailbox(r storage.Repository, live MailboxState, uid uint32, point string, saved MailboxSettings) MailboxComparison {
	c := MailboxComparison{Saved: saved}
	current, exists := live.Users[saved.Address]
	if exists {
		c.Current = &current.MailboxSettings
	}
	if !MailboxName(saved.Address) || !live.Domains[RoutingDomain(saved.Address)] {
		c.Issue = "Domain no longer on this account"
		return c
	}
	var err error
	c.PathID, err = ftp.OwnedDirectory(r.Account, MailboxDir(saved.Address), !exists)
	if err != nil {
		c.Issue = "Check the mailbox directory in cPanel"
		return c
	}
	switch {
	case exists && saved.QuotaMB == current.QuotaMB:
		c.Issue = "Quota already matches"
	case live.Maximum != MaxMailboxQuota && (saved.QuotaMB == 0 || saved.QuotaMB > live.Maximum):
		c.Issue = "Exceeds the current plan limit"
	case exists && saved.QuotaMB > 0 && saved.QuotaMB<<20 < current.Used:
		c.Issue = "Saved quota is below current usage"
	}
	if c.Issue != "" {
		if !exists {
			c.PathID = ""
		}
		return c
	}
	if !exists {
		if saved.restricted() {
			c.Issue = "Recreating this address requires permission to restore its restrictions"
			return c
		}
		if pending, err := IncomingGuard(r, saved).pending(); err != nil || pending {
			c.Issue = "Ask the administrator to check the pending delivery block"
			return c
		}
	}
	c.Revision = system.ReviewDigest([]any{r.ID, r.Identity, uid, point, saved, c.Current, c.PathID, live.Maximum})
	return c
}

// A lookup failure, stale Dovecot user, foreign UID or redirected storage
// must not become authorization to provision a new login.
func CheckMailboxUser(ctx context.Context, a account.Account, address string, missing bool) error {
	if !MailboxName(address) || a.UID == 0 || a.GID == 0 {
		return refuse.Denied
	}
	// Dovecot remembers an address for a while, on cPanel for an hour, also one
	// that does not exist. Ask without that memory when a mailbox is missing.
	forget := func() error { return Command(ctx, Doveadm, "auth", "cache", "flush", address).Run() }
	if missing && forget() != nil {
		return MailboxUnavailable
	}
	cmd := Command(ctx, Doveadm, "-f", "json", "user", address)
	var data system.Bounded
	cmd.Stdout = &data
	err := cmd.Run()
	if missing {
		var status *exec.ExitError
		if !errors.As(err, &status) || status.ExitCode() != 67 || ctx.Err() != nil {
			return MailboxChanged
		}
		// A mailbox that is created now would otherwise stay unreachable.
		if forget() != nil {
			return MailboxUnavailable
		}
		return nil
	}
	var fields []struct{ Field, Value string }
	if err != nil || json.Unmarshal(data.Bytes(), &fields) != nil {
		return MailboxUnavailable
	}
	values := map[string]string{}
	for _, f := range fields {
		if _, ok := values[f.Field]; ok {
			return refuse.Denied
		}
		values[f.Field] = f.Value
	}
	home := filepath.Join(a.Home, MailboxDir(address))
	if values["uid"] != strconv.FormatUint(uint64(a.UID), 10) || values["gid"] != strconv.FormatUint(uint64(a.GID), 10) || values["home"] != home || values["mail_path"] != "" && values["mail_path"] != home {
		return refuse.Denied
	}
	return nil
}

func (c MailboxComparison) Approve(p *job.MailboxSelection) error {
	if p == nil || !p.Confirm || !system.Digest.MatchString(p.Revision) {
		return refuse.Denied
	}
	if p.Restrictions {
		if c.Restrictions == nil || p.Revision != c.Restrictions.Revision {
			return MailboxChanged
		}
		return nil
	}
	if c.Issue != "" || c.Revision != p.Revision {
		return MailboxChanged
	}
	return nil
}
