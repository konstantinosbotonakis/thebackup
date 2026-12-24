package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const ftpUndoLifetime = 24 * time.Hour

type ftpSelection struct {
	Revision              string
	Confirm, KeepPassword bool
}

type ftpComparison struct {
	Saved           ftpAccount
	Current         *ftpAccount
	Revision, Issue string
	CanKeepPassword bool
}

type ftpReview struct {
	Daemon   string
	Accounts []ftpComparison
}

type ftpLive struct {
	server  ftpServer
	domains map[string]bool
	users   map[string]ftpAccount
}

type ftpHistory struct {
	Before, After ftpAccount
	Revision      string
}

type ftpChange struct {
	ftpComparison
	pathID, oldPathID string
	server            string
	hash              []byte
}

func (t *Tenant) ftpAccess(uid uint32, s State) bool {
	return t.repo.Directory == "" && (uid == 0 || uid == t.repo.UID && s.FTPRecovery)
}

func (t *Tenant) liveFTP(ctx context.Context, uid uint32) (ftpLive, error) {
	var live ftpLive
	if !t.ftpAccess(uid, t.view()) {
		return live, denied
	}
	if uid != 0 && t.repo.uapi(ctx, "Features", "has_feature", map[string]string{"name": "ftpaccts"}, nil) != nil {
		return live, denied
	}
	domains, err := t.repo.dnsDomains(ctx)
	if err != nil {
		return live, denied
	}
	server, users, err := t.repo.ftpInventory(ctx)
	if err != nil {
		return live, err
	}
	live = ftpLive{server, domains, make(map[string]ftpAccount, len(users))}
	for _, u := range users {
		live.users[u.Login] = u
	}
	return live, nil
}

func (r Repository) compareFTP(live ftpLive, uid uint32, point string, saved ftpAccount, hash []byte) ftpChange {
	c := ftpChange{server: live.server.Name}
	c.Saved = saved
	_, domain, _ := strings.Cut(saved.Login, "@")
	current, exists := live.users[saved.Login]
	if exists {
		c.Current = &current
	}
	switch {
	case !live.domains[domain]:
		c.Issue = "Domain no longer on this account"
	case live.server.reserved[saved.Login]:
		c.Issue = "Managed by cPanel"
	case saved.Folder == "" || exists && current.Folder == "":
		c.Issue = "Unsupported FTP directory"
	case saved.QuotaMB == unknownFTPQuota || exists && current.QuotaMB == unknownFTPQuota:
		c.Issue = "Quota could not be confirmed"
	case (saved.QuotaMB == noFTPQuota) != (*live.server.Supports.Quota == 0):
		c.Issue = "Server quota support differs"
	case exists && saved == current:
		c.Issue = "Already matches"
	}
	if c.Issue != "" {
		return c
	}
	var err error
	c.pathID, err = r.ftpDirectory(saved.Folder)
	if err != nil {
		c.Issue = "Restore or check the saved directory first"
		return c
	}
	if exists {
		c.oldPathID, err = r.ftpDirectory(current.Folder)
		if err != nil {
			c.Issue = "Check the current directory first"
			return c
		}
	} else if len(hash) > 0 {
		c.CanKeepPassword = true
		c.hash = hash
	}
	c.Revision = reviewDigest([]any{r.ID, r.Identity, uid, point, c.server, c.Saved, c.Current, c.pathID, c.oldPathID, c.CanKeepPassword})
	return c
}

func (t *Tenant) planFTP(ctx context.Context, uid uint32, id, target string) (ftpReview, ftpChange, error) {
	var review ftpReview
	var chosen ftpChange
	state := t.view()
	p, ok := findPoint(state.Points, id)
	if !ok || !p.supports("ftp") || !t.ftpAccess(uid, state) {
		return review, chosen, denied
	}
	if !p.FTPIndex {
		return review, chosen, ftpNoIndex
	}
	live, err := t.liveFTP(ctx, uid)
	if err != nil {
		return review, chosen, err
	}
	index, data, err := t.repo.savedFTP(ctx, id)
	if err != nil {
		return review, chosen, err
	}
	defer clear(data)
	var passwords map[string][]byte
	if index.Source == t.repo.Identity {
		passwords = index.savedPasswords(data)
	}
	review.Daemon = live.server.Name
	for _, saved := range index.Entries {
		if target != "" && saved.Login != target {
			continue
		}
		c := t.repo.compareFTP(live, uid, id, saved, passwords[saved.Login])
		review.Accounts = append(review.Accounts, c.ftpComparison)
		if saved.Login == target {
			c.hash = append([]byte(nil), c.hash...)
			chosen = c
		}
	}
	if target != "" && chosen.Saved.Login == "" {
		return review, chosen, missing
	}
	return review, chosen, nil
}

func (c ftpChange) approve(p *ftpSelection) error {
	if p == nil || !p.Confirm {
		return denied
	}
	if c.Issue != "" || c.Revision != p.Revision {
		return ftpChanged
	}
	if p.KeepPassword && !c.CanKeepPassword {
		return denied
	}
	return nil
}

func (t *Tenant) ftpUndo(s State, id string, uid uint32, now time.Time) (Job, error) {
	i := s.jobIndex(id)
	if i < 0 || !digest.MatchString(id) || !t.ftpAccess(uid, s) {
		return Job{}, denied
	}
	j := s.Jobs[i]
	if j.UID != uid || j.Action != "restoreFTP" || j.State != "Completed" || !digest.MatchString(j.FTPUndoHash) || !now.Before(j.Finished.Add(ftpUndoLifetime)) {
		return Job{}, missing
	}
	if _, err := os.Stat(filepath.Join(t.repo.Work, "ftpundo-"+id)); err != nil {
		return Job{}, missing
	}
	return j, nil
}

func (t *Tenant) previousFTP(ctx context.Context, j Job) (ftpChange, error) {
	var empty ftpChange
	parent, err := t.ftpUndo(t.view(), j.Parent, j.UID, time.Now())
	if err != nil {
		return empty, err
	}
	f, err := os.Open(filepath.Join(t.repo.Work, "ftpundo-"+j.Parent))
	if err != nil {
		return empty, missing
	}
	defer f.Close()
	var h ftpHistory
	if readJSON(f, &h) != nil || reviewDigest(h) != parent.FTPUndoHash || h.Before.Login != j.Target {
		return empty, invalid
	}
	live, err := t.liveFTP(ctx, j.UID)
	if err != nil {
		return empty, err
	}
	c := t.repo.compareFTP(live, j.UID, j.Parent, h.Before, nil)
	if c.Current == nil || *c.Current != h.After || c.Issue != "" || c.Revision != h.Revision {
		return empty, ftpChanged
	}
	return c, nil
}

// Recheck authorization, the daemon, both directories and the exact
// subaccount immediately before each write and after every response.
func (t *Tenant) verifyFTP(ctx context.Context, uid uint32, c ftpChange, want *ftpAccount) (ftpLive, error) {
	live, err := t.liveFTP(ctx, uid)
	if err != nil {
		return live, err
	}
	name := c.Saved.Login
	_, domain, _ := strings.Cut(name, "@")
	if !live.domains[domain] || live.server.reserved[name] || live.server.Name != c.server ||
		(c.Saved.QuotaMB == noFTPQuota) != (*live.server.Supports.Quota == 0) {
		return live, ftpChanged
	}
	actual, ok := live.users[name]
	if ok != (want != nil) || ok && actual != *want {
		return live, ftpChanged
	}
	if stamp, err := t.repo.ftpDirectory(c.Saved.Folder); err != nil || stamp != c.pathID {
		return live, ftpChanged
	}
	if c.Current != nil {
		if stamp, err := t.repo.ftpDirectory(c.Current.Folder); err != nil || stamp != c.oldPathID {
			return live, ftpChanged
		}
	}
	return live, nil
}

func (t *Tenant) restoreFTP(ctx context.Context, j *Job) error {
	var c ftpChange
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
		defer clear(c.hash)
		if err = c.approve(j.FTP); err != nil {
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
	var after ftpLive
	applied := false
	prior := c.Current
	write := func(fn string, args map[string]string, want ftpAccount) error {
		args["user"], args["domain"] = user, domain
		writeErr := t.repo.uapi(finish, "Ftp", fn, args, nil)
		clear(args)
		var checkErr error
		after, checkErr = t.verifyFTP(finish, j.UID, c, &want)
		if checkErr != nil {
			if !applied && writeErr != nil {
				if _, e := t.verifyFTP(finish, j.UID, c, prior); e == nil {
					return ftpRejected
				}
			}
			return ftpUnverified
		}
		// An ambiguous create could be a different actor's new account. Its
		// password cannot be verified from the account list. Do not retry.
		if fn == "add_ftp" && writeErr != nil {
			return ftpUnverified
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
			args["pass_hash"] = string(c.hash)
		} else {
			// cPanel requires a credential. Discard the random bootstrap value.
			// The operator sets a new password in cPanel before granting access.
			args["pass"] = "Tb8!" + token()[:36]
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
			return ftpUnverified
		}
	} else {
		reverse := t.repo.compareFTP(after, j.UID, j.ID, *c.Current, nil)
		if reverse.Issue != "" {
			return ftpUnverified
		}
		h := ftpHistory{*c.Current, c.Saved, reverse.Revision}
		if err = writeJSON(filepath.Join(t.repo.Work, "ftpundo-"+j.ID), h); err != nil {
			return ftpUnverified
		}
		j.FTPUndoHash = reviewDigest(h)
	}
	return nil
}
