// Package ftp restores FTP logins.
package ftp

import (
	"strings"
	"time"

	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

const UndoLifetime = 24 * time.Hour

type Comparison struct {
	Saved           Account
	Current         *Account
	Revision, Issue string
	CanKeepPassword bool
}

type Review struct {
	Daemon   string
	Accounts []Comparison
}

type Live struct {
	Server  Server
	Domains map[string]bool
	Users   map[string]Account
}

type History struct {
	Before, After Account
	Revision      string
}

type Change struct {
	Comparison
	PathID, OldPathID string `json:"-"`
	Server            string `json:"-"`
	Hash              []byte `json:"-"`
}

func CompareFTP(r storage.Repository, live Live, uid uint32, point string, saved Account, hash []byte) Change {
	c := Change{Server: live.Server.Name}
	c.Saved = saved
	_, domain, _ := strings.Cut(saved.Login, "@")
	current, exists := live.Users[saved.Login]
	if exists {
		c.Current = &current
	}
	switch {
	case !live.Domains[domain]:
		c.Issue = "Domain no longer on this account"
	case live.Server.Reserved[saved.Login]:
		c.Issue = "Managed by cPanel"
	case saved.Folder == "" || exists && current.Folder == "":
		c.Issue = "Unsupported FTP directory"
	case saved.QuotaMB == UnknownFTPQuota || exists && current.QuotaMB == UnknownFTPQuota:
		c.Issue = "Quota could not be confirmed"
	case (saved.QuotaMB == NoFTPQuota) != (*live.Server.Supports.Quota == 0):
		c.Issue = "Server quota support differs"
	case exists && saved == current:
		c.Issue = "Already matches"
	}
	if c.Issue != "" {
		return c
	}
	var err error
	c.PathID, err = Directory(r.Account, saved.Folder)
	if err != nil {
		c.Issue = "Restore or check the saved directory first"
		return c
	}
	if exists {
		c.OldPathID, err = Directory(r.Account, current.Folder)
		if err != nil {
			c.Issue = "Check the current directory first"
			return c
		}
	} else if len(hash) > 0 {
		c.CanKeepPassword = true
		c.Hash = hash
	}
	c.Revision = system.ReviewDigest([]any{r.ID, r.Identity, uid, point, c.Server, c.Saved, c.Current, c.PathID, c.OldPathID, c.CanKeepPassword})
	return c
}

func (c Change) Approve(p *job.FTPSelection) error {
	if p == nil || !p.Confirm {
		return refuse.Denied
	}
	if c.Issue != "" || c.Revision != p.Revision {
		return Changed
	}
	if p.KeepPassword && !c.CanKeepPassword {
		return refuse.Denied
	}
	return nil
}
