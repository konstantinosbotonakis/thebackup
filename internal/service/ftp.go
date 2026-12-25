package service

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"thebackup/internal/dns"
	"thebackup/internal/ftp"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func (t *Tenant) ftpAccess(uid uint32, s job.State) bool {
	return t.permits(uid, "ftp", s.FTPRecovery)
}

// liveFTP reads the current logins. With a name, only the quota of that login
// is certain.
func (t *Tenant) liveFTP(ctx context.Context, uid uint32, only string) (ftp.Live, error) {
	var live ftp.Live
	if !t.ftpAccess(uid, t.view()) {
		return live, refuse.Denied
	}
	var domains map[string]bool
	var server ftp.Server
	var users []ftp.Account
	if err := system.Together(
		func() error {
			if uid != 0 && t.repo.UAPI(ctx, "Features", "has_feature", map[string]string{"name": "ftpaccts"}, nil) != nil {
				return refuse.Denied
			}
			return nil
		},
		func() (err error) {
			if domains, err = dns.Domains(ctx, t.repo.Account); err != nil {
				return refuse.Denied
			}
			return nil
		},
		func() (err error) { server, users, err = ftp.Inventory(ctx, t.repo.Account, only); return },
	); err != nil {
		return live, err
	}
	live = ftp.Live{Server: server, Domains: domains, Users: make(map[string]ftp.Account, len(users))}
	for _, u := range users {
		live.Users[u.Login] = u
	}
	return live, nil
}

func (t *Tenant) planFTP(ctx context.Context, uid uint32, id, target string) (ftp.Review, ftp.Change, error) {
	var review ftp.Review
	var chosen ftp.Change
	state := t.view()
	p, ok := storage.FindPoint(state.Points, id)
	if !ok || !p.Supports("ftp") || !t.ftpAccess(uid, state) {
		return review, chosen, refuse.Denied
	}
	if !p.FTPIndex {
		return review, chosen, ftp.NoIndex
	}
	var live ftp.Live
	var index ftp.Index
	var data []byte
	defer func() { clear(data) }()
	if err := system.Together(
		func() (err error) { live, err = t.liveFTP(ctx, uid, target); return },
		func() (err error) { index, data, err = ftp.SavedFTP(ctx, t.repo, id); return },
	); err != nil {
		return review, chosen, err
	}
	var passwords map[string][]byte
	if index.Source == t.repo.Identity {
		passwords = index.SavedPasswords(data)
	}
	review.Daemon = live.Server.Name
	for _, saved := range index.Entries {
		if target != "" && saved.Login != target {
			continue
		}
		c := ftp.CompareFTP(t.repo, live, uid, id, saved, passwords[saved.Login])
		review.Accounts = append(review.Accounts, c.Comparison)
		if saved.Login == target {
			c.Hash = append([]byte(nil), c.Hash...)
			chosen = c
		}
	}
	if target != "" && chosen.Saved.Login == "" {
		return review, chosen, refuse.Missing
	}
	return review, chosen, nil
}

func (t *Tenant) ftpUndo(s job.State, id string, uid uint32, now time.Time) (job.Job, error) {
	i := s.JobIndex(id)
	if i < 0 || !system.Digest.MatchString(id) || !t.ftpAccess(uid, s) {
		return job.Job{}, refuse.Denied
	}
	j := s.Jobs[i]
	if !t.ownsJob(uid, j) || j.Action != "restoreFTP" || j.State != "Completed" || !system.Digest.MatchString(j.FTPUndoHash) || !now.Before(j.Finished.Add(ftp.UndoLifetime)) {
		return job.Job{}, refuse.Missing
	}
	if _, err := os.Stat(filepath.Join(t.repo.Work, "ftpundo-"+id)); err != nil {
		return job.Job{}, refuse.Missing
	}
	return j, nil
}

func (t *Tenant) previousFTP(ctx context.Context, j job.Job) (ftp.Change, error) {
	var empty ftp.Change
	parent, err := t.ftpUndo(t.view(), j.Parent, j.UID, time.Now())
	if err != nil {
		return empty, err
	}
	f, err := os.Open(filepath.Join(t.repo.Work, "ftpundo-"+j.Parent))
	if err != nil {
		return empty, refuse.Missing
	}
	defer f.Close()
	var h ftp.History
	if system.ReadJSON(f, &h) != nil || system.ReviewDigest(h) != parent.FTPUndoHash || h.Before.Login != j.Target {
		return empty, refuse.Invalid
	}
	live, err := t.liveFTP(ctx, j.UID, j.Target)
	if err != nil {
		return empty, err
	}
	c := ftp.CompareFTP(t.repo, live, j.UID, j.Parent, h.Before, nil)
	if c.Current == nil || *c.Current != h.After || c.Issue != "" || c.Revision != h.Revision {
		return empty, ftp.Changed
	}
	return c, nil
}

// Recheck authorization, the daemon, both directories and the exact
// subaccount immediately before each write and after every response.
func (t *Tenant) verifyFTP(ctx context.Context, uid uint32, c ftp.Change, want *ftp.Account) (ftp.Live, error) {
	name := c.Saved.Login
	live, err := t.liveFTP(ctx, uid, name)
	if err != nil {
		return live, err
	}
	_, domain, _ := strings.Cut(name, "@")
	if !live.Domains[domain] || live.Server.Reserved[name] || live.Server.Name != c.Server ||
		(c.Saved.QuotaMB == ftp.NoFTPQuota) != (*live.Server.Supports.Quota == 0) {
		return live, ftp.Changed
	}
	actual, ok := live.Users[name]
	if ok != (want != nil) || ok && actual != *want {
		return live, ftp.Changed
	}
	if stamp, err := ftp.Directory(t.repo.Account, c.Saved.Folder); err != nil || stamp != c.PathID {
		return live, ftp.Changed
	}
	if c.Current != nil {
		if stamp, err := ftp.Directory(t.repo.Account, c.Current.Folder); err != nil || stamp != c.OldPathID {
			return live, ftp.Changed
		}
	}
	return live, nil
}

func (t *Tenant) restoreFTP(ctx context.Context, j *job.Job) error {
	var c ftp.Change
	var err error
	if j.Action == "undoFTP" {
		c, err = t.previousFTP(ctx, *j)
		if err != nil {
			return err
		}
	} else {
		_, c, err = t.planFTP(ctx, j.UID, j.Point, j.Target)
		if err != nil {
			return err
		}
		defer clear(c.Hash)
		if err = c.Approve(j.FTP); err != nil {
			return err
		}
	}
	user, domain, _ := strings.Cut(c.Saved.Login, "@")
	j.Stage = "applyFTP"
	if err = t.checkpoint(*j); err != nil {
		return err
	}
	if _, err = t.verifyFTP(ctx, j.UID, c, c.Current); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
	defer cancel()
	var after ftp.Live
	applied := false
	prior := c.Current
	write := func(fn string, args map[string]string, want ftp.Account) error {
		args["user"], args["domain"] = user, domain
		writeErr := t.repo.UAPI(finish, "Ftp", fn, args, nil)
		clear(args)
		var checkErr error
		after, checkErr = t.verifyFTP(finish, j.UID, c, &want)
		if checkErr != nil {
			if !applied && writeErr != nil {
				if _, e := t.verifyFTP(finish, j.UID, c, prior); e == nil {
					return ftp.Rejected
				}
			}
			return ftp.Unverified
		}
		// An ambiguous create could be a different actor's new account. Its
		// password cannot be verified from the account list. Do not retry.
		if fn == "add_ftp" && writeErr != nil {
			return ftp.Unverified
		}
		applied = true
		prior = &want
		return nil
	}
	if c.Current == nil {
		args := map[string]string{"homedir": c.Saved.Folder, "disallowdot": "0"}
		if c.Saved.QuotaMB >= 0 {
			args["quota"] = strconv.Itoa(c.Saved.QuotaMB)
		}
		if j.FTP.KeepPassword {
			args["pass_hash"] = string(c.Hash)
		} else {
			// cPanel requires a credential. Discard the random bootstrap value.
			// The operator sets a new password in cPanel before granting access.
			args["pass"] = "Tb8!" + system.Token()[:36]
		}
		j.FTPCreated = true
		j.FTPReset = !j.FTP.KeepPassword
		return write("add_ftp", args, c.Saved)
	}
	if c.Current.QuotaMB != c.Saved.QuotaMB {
		want := *c.Current
		want.QuotaMB = c.Saved.QuotaMB
		if err = write("set_quota", map[string]string{"quota": strconv.Itoa(want.QuotaMB)}, want); err != nil {
			return err
		}
	}
	if c.Current.Folder != c.Saved.Folder {
		if err = write("set_homedir", map[string]string{"homedir": c.Saved.Folder}, c.Saved); err != nil {
			return err
		}
	}
	if j.Action == "undoFTP" {
		if err = os.Remove(filepath.Join(t.repo.Work, "ftpundo-"+j.Parent)); err != nil {
			return ftp.Unverified
		}
	} else {
		reverse := ftp.CompareFTP(t.repo, after, j.UID, j.ID, *c.Current, nil)
		if reverse.Issue != "" {
			return ftp.Unverified
		}
		h := ftp.History{Before: *c.Current, After: c.Saved, Revision: reverse.Revision}
		if err = system.WriteJSON(filepath.Join(t.repo.Work, "ftpundo-"+j.ID), h); err != nil {
			return ftp.Unverified
		}
		j.FTPUndoHash = system.ReviewDigest(h)
	}
	return nil
}
