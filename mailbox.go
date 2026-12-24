package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const mailboxUndoLifetime = 24 * time.Hour

type mailboxSelection struct {
	Revision     string
	Confirm      bool
	Restrictions bool `json:",omitempty"`
}

type mailboxComparison struct {
	Saved           mailboxSettings
	Current         *mailboxSettings
	Revision, Issue string
	Restrictions    *restrictionPlan `json:",omitempty"`
	pathID          string
}

type mailboxReview struct {
	Accounts []mailboxComparison
	Total    int
}

// Filter the immutable, sorted inventory before touching per-address files.
// Keep the original complete response for non-paged automation requests.
const mailboxPageSize = 50

func mailboxPage(entries []mailboxSettings, query string, cursor uint32) ([]mailboxSettings, int, error) {
	query = strings.ToLower(strings.TrimSpace(query))
	if len(query) > 254 || cursor > uint32(len(entries)) {
		return nil, 0, invalid
	}
	page := make([]mailboxSettings, 0, min(mailboxPageSize, len(entries)))
	total := 0
	for _, saved := range entries {
		if !strings.Contains(saved.Address, query) {
			continue
		}
		if total >= int(cursor) && len(page) < mailboxPageSize {
			page = append(page, saved)
		}
		total++
	}
	if cursor != 0 && len(page) == 0 {
		return nil, 0, invalid
	}
	return page, total, nil
}

type mailboxHistory struct {
	Before   mailboxSettings
	Revision string
}

type mailboxState struct {
	domains map[string]bool
	users   map[string]mailboxLive
	maximum int64
}

func (t *Tenant) mailboxAccess(uid uint32, s State) bool {
	return t.permits(uid, "mailboxes", s.MailboxRecovery)
}

func (t *Tenant) liveMailboxes(ctx context.Context, uid uint32) (mailboxState, error) {
	var v mailboxState
	if !t.mailboxAccess(uid, t.view()) || uid != 0 && t.repo.uapi(ctx, "Features", "has_feature", map[string]string{"name": "popaccts"}, nil) != nil {
		return v, denied
	}
	domains, err := t.repo.dnsDomains(ctx)
	if err != nil || len(domains) == 0 {
		return v, denied
	}
	users, err := t.repo.mailboxInventory(ctx, domains)
	if err != nil {
		return v, err
	}
	var maxQuota json.Number
	if t.repo.uapi(ctx, "Email", "get_max_email_quota_mib", nil, &maxQuota) != nil {
		return v, mailboxUnavailable
	}
	maximum, err := maxQuota.Int64()
	if err != nil || maximum < 0 || maximum > maxMailboxQuota {
		return v, mailboxUnavailable
	}
	return mailboxState{domains, users, maximum}, nil
}

func mailboxDir(address string) string {
	user, domain, _ := strings.Cut(address, "@")
	return "mail/" + domain + "/" + user
}

func (r Repository) compareMailbox(live mailboxState, uid uint32, point string, saved mailboxSettings) mailboxComparison {
	c := mailboxComparison{Saved: saved}
	current, exists := live.users[saved.Address]
	if exists {
		c.Current = &current.mailboxSettings
	}
	if !mailboxName(saved.Address) || !live.domains[routingDomain(saved.Address)] {
		c.Issue = "Domain no longer on this account"
		return c
	}
	var err error
	c.pathID, err = r.ownedDirectory(mailboxDir(saved.Address), !exists)
	if err != nil {
		c.Issue = "Check the mailbox directory in cPanel"
		return c
	}
	switch {
	case exists && saved.QuotaMB == current.QuotaMB:
		c.Issue = "Quota already matches"
	case live.maximum != maxMailboxQuota && (saved.QuotaMB == 0 || saved.QuotaMB > live.maximum):
		c.Issue = "Exceeds the current plan limit"
	case exists && saved.QuotaMB > 0 && saved.QuotaMB<<20 < current.used:
		c.Issue = "Saved quota is below current usage"
	}
	if c.Issue != "" {
		if !exists {
			c.pathID = ""
		}
		return c
	}
	if !exists {
		if saved.restricted() {
			c.Issue = "Recreating this address requires permission to restore its restrictions"
			return c
		}
		if pending, err := r.incomingGuard(saved).pending(); err != nil || pending {
			c.Issue = "Ask the administrator to check the pending delivery block"
			return c
		}
	}
	c.Revision = reviewDigest([]any{r.ID, r.Identity, uid, point, saved, c.Current, c.pathID, live.maximum})
	return c
}

// A lookup failure, stale Dovecot user, foreign UID or redirected storage
// must not become authorization to provision a new login.
func (a Account) checkMailboxUser(ctx context.Context, address string, missing bool) error {
	if !mailboxName(address) || a.UID == 0 || a.GID == 0 {
		return denied
	}
	cmd := mailCommand(ctx, doveadm, "-f", "json", "user", address)
	var data bounded
	cmd.Stdout = &data
	err := cmd.Run()
	if missing {
		var status *exec.ExitError
		if errors.As(err, &status) && status.ExitCode() == 67 && ctx.Err() == nil {
			return nil
		}
		return mailboxChanged
	}
	var fields []struct{ Field, Value string }
	if err != nil || json.Unmarshal(data.Bytes(), &fields) != nil {
		return mailboxUnavailable
	}
	values := map[string]string{}
	for _, f := range fields {
		if _, ok := values[f.Field]; ok {
			return denied
		}
		values[f.Field] = f.Value
	}
	home := filepath.Join(a.Home, mailboxDir(address))
	if values["uid"] != strconv.FormatUint(uint64(a.UID), 10) || values["gid"] != strconv.FormatUint(uint64(a.GID), 10) || values["home"] != home || values["mail_path"] != "" && values["mail_path"] != home {
		return denied
	}
	return nil
}

func (t *Tenant) planMailbox(ctx context.Context, uid uint32, q Request, cache *mailboxCache) (mailboxReview, mailboxComparison, error) {
	id, target := q.ID, q.Target
	var review mailboxReview
	var chosen mailboxComparison
	state := t.view()
	p, ok := findPoint(state.Points, id)
	if !ok || !p.MailboxIndex || !p.supports("mailboxes") || !t.mailboxAccess(uid, state) {
		return review, chosen, denied
	}
	if q.Paged && (q.Action != "mailboxReview" || target != "" || cache == nil) {
		return review, chosen, invalid
	}
	entries, err := cache.inventory(ctx, t.repo, uid, q)
	if err != nil {
		return review, chosen, err
	}
	if q.Paged {
		entries, review.Total, err = mailboxPage(entries, q.Search, q.Cursor)
		if err != nil {
			return review, chosen, err
		}
	}
	live, err := t.liveMailboxes(ctx, uid)
	if err != nil {
		return review, chosen, err
	}
	state = t.view()
	if _, ok := findPoint(state.Points, id); !ok || !t.mailboxAccess(uid, state) {
		return review, chosen, denied
	}
	restrictions := t.restrictionAccess(uid, state)
	for _, saved := range entries {
		if target != "" && saved.Address != target {
			continue
		}
		c := t.repo.compareMailbox(live, uid, id, saved)
		if restrictions {
			t.repo.planRestrictions(&c, live, uid, id)
		}
		review.Accounts = append(review.Accounts, c)
		if saved.Address == target {
			chosen = c
		}
	}
	if !q.Paged {
		review.Total = len(review.Accounts)
	}
	if target != "" && chosen.Saved.Address == "" {
		return review, chosen, missing
	}
	return review, chosen, nil
}

func (c mailboxComparison) approve(p *mailboxSelection) error {
	if p == nil || !p.Confirm || !digest.MatchString(p.Revision) {
		return denied
	}
	if p.Restrictions {
		if c.Restrictions == nil || p.Revision != c.Restrictions.Revision {
			return mailboxChanged
		}
		return nil
	}
	if c.Issue != "" || c.Revision != p.Revision {
		return mailboxChanged
	}
	return nil
}

func (t *Tenant) mailboxUndo(s State, id string, uid uint32, now time.Time) (Job, error) {
	i := s.jobIndex(id)
	if i < 0 || !digest.MatchString(id) || !t.mailboxAccess(uid, s) {
		return Job{}, denied
	}
	j := s.Jobs[i]
	if !t.ownsJob(uid, j) || j.Action != "restoreMailbox" || j.MailboxCreated || j.RestrictionsApplied || j.State != "Completed" || !now.Before(j.Finished.Add(mailboxUndoLifetime)) {
		return Job{}, missing
	}
	if _, err := os.Stat(filepath.Join(t.repo.Work, "mailboxundo-"+id)); err != nil {
		return Job{}, missing
	}
	return j, nil
}

func (t *Tenant) previousMailbox(ctx context.Context, j Job) (mailboxComparison, error) {
	var empty mailboxComparison
	parent, err := t.mailboxUndo(t.view(), j.Parent, j.UID, time.Now())
	if err != nil {
		return empty, err
	}
	var h mailboxHistory
	if t.repo.loadUndo("mailbox", j.Parent, &h) != nil || h.Before.Address != parent.Target || j.Target != parent.Target || !digest.MatchString(h.Revision) {
		return empty, invalid
	}
	live, err := t.liveMailboxes(ctx, j.UID)
	if err != nil {
		return empty, err
	}
	c := t.repo.compareMailbox(live, j.UID, j.Parent, h.Before)
	if c.Current == nil || c.Revision != h.Revision {
		return empty, mailboxChanged
	}
	return c, nil
}

func (t *Tenant) restoreMailbox(ctx context.Context, j *Job) error {
	var c mailboxComparison
	var err error
	undo := j.Action == "undoMailbox"
	if undo {
		c, err = t.previousMailbox(ctx, *j)
	} else {
		_, c, err = t.planMailbox(ctx, j.UID, Request{ID: j.Point, Target: j.Target}, nil)
		if err == nil {
			err = c.approve(j.Mailbox)
		}
	}
	if err != nil {
		return err
	}
	j.Stage = "applyMailbox"
	if err = t.checkpoint(*j); err != nil {
		return err
	}
	live, err := t.liveMailboxes(ctx, j.UID)
	if err != nil {
		return err
	}
	key := j.Point
	if undo {
		key = j.Parent
	}
	if !undo && j.Mailbox.Restrictions {
		fresh := t.repo.compareMailbox(live, j.UID, key, c.Saved)
		t.repo.planRestrictions(&fresh, live, j.UID, key)
		if err = fresh.approve(j.Mailbox); err != nil {
			return err
		}
		return t.applyRestrictions(ctx, j, fresh)
	}
	if t.repo.compareMailbox(live, j.UID, key, c.Saved).Revision != c.Revision {
		return mailboxChanged
	}
	create := c.Current == nil
	if err = t.repo.checkMailboxUser(ctx, j.Target, create); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
	defer cancel()

	user, domain, _ := strings.Cut(j.Target, "@")
	args := map[string]string{"email": user, "domain": domain, "quota": strconv.FormatInt(c.Saved.QuotaMB, 10)}
	fn := "edit_pop_quota"
	want := c.Saved
	if create {
		fn = "add_pop"
		prepareNewMailbox(args)
	} else {
		// A quota restore never resets the login, removes a restriction or
		// releases messages held in the outbound queue.
		want = *c.Current
		want.QuotaMB = c.Saved.QuotaMB
	}
	writeErr := t.repo.uapi(finish, "Email", fn, args, nil)
	clear(args)
	after, err := t.liveMailboxes(finish, j.UID)
	if err != nil || !after.domains[domain] {
		return mailboxUnverified
	}
	actual, exists := after.users[j.Target]
	if writeErr != nil && t.repo.compareMailbox(after, j.UID, key, c.Saved).Revision == c.Revision && t.repo.checkMailboxUser(finish, j.Target, create) == nil {
		return mailboxRejected
	}
	if !exists || actual.mailboxSettings != want || create && writeErr != nil || t.repo.checkMailboxUser(finish, j.Target, false) != nil {
		return mailboxUnverified
	}
	stamp, err := t.repo.ownedDirectory(mailboxDir(j.Target), false)
	if err != nil || !create && c.pathID != stamp {
		return mailboxUnverified
	}
	if create {
		j.MailboxCreated = true
		return nil
	}
	if undo {
		if os.Remove(filepath.Join(t.repo.Work, "mailboxundo-"+j.Parent)) != nil {
			return mailboxUnverified
		}
		return nil
	}
	reverse := t.repo.compareMailbox(after, j.UID, j.ID, *c.Current)
	if reverse.Revision == "" || t.repo.saveUndo("mailbox", j.ID, mailboxHistory{*c.Current, reverse.Revision}) != nil {
		return mailboxUnverified
	}
	return nil
}
