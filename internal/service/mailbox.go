package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"thebackup/internal/dns"
	"thebackup/internal/ftp"
	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func (t *Tenant) mailboxAccess(uid uint32, s job.State) bool {
	return t.permits(uid, "mailboxes", s.MailboxRecovery)
}

func (t *Tenant) liveMailboxes(ctx context.Context, uid uint32) (mail.MailboxState, error) {
	var v mail.MailboxState
	if !t.mailboxAccess(uid, t.view()) || uid != 0 && t.repo.UAPI(ctx, "Features", "has_feature", map[string]string{"name": "popaccts"}, nil) != nil {
		return v, refuse.Denied
	}
	domains, err := dns.Domains(ctx, t.repo.Account)
	if err != nil || len(domains) == 0 {
		return v, refuse.Denied
	}
	users, err := mail.MailboxInventory(ctx, t.repo.Account, domains)
	if err != nil {
		return v, err
	}
	var maxQuota json.Number
	if t.repo.UAPI(ctx, "Email", "get_max_email_quota_mib", nil, &maxQuota) != nil {
		return v, mail.MailboxUnavailable
	}
	maximum, err := maxQuota.Int64()
	if err != nil || maximum < 0 || maximum > mail.MaxMailboxQuota {
		return v, mail.MailboxUnavailable
	}
	return mail.MailboxState{Domains: domains, Users: users, Maximum: maximum}, nil
}

func (t *Tenant) planMailbox(ctx context.Context, uid uint32, q Request, cache *mailboxCache) (mail.MailboxReview, mail.MailboxComparison, error) {
	id, target := q.ID, q.Target
	var review mail.MailboxReview
	var chosen mail.MailboxComparison
	state := t.view()
	p, ok := storage.FindPoint(state.Points, id)
	if !ok || !p.MailboxIndex || !p.Supports("mailboxes") || !t.mailboxAccess(uid, state) {
		return review, chosen, refuse.Denied
	}
	if q.Paged && (q.Action != "mailboxReview" || target != "" || cache == nil) {
		return review, chosen, refuse.Invalid
	}
	entries, err := cache.inventory(ctx, t.repo, uid, q)
	if err != nil {
		return review, chosen, err
	}
	if q.Paged {
		entries, review.Total, err = mail.MailboxPage(entries, q.Search, q.Cursor)
		if err != nil {
			return review, chosen, err
		}
	}
	live, err := t.liveMailboxes(ctx, uid)
	if err != nil {
		return review, chosen, err
	}
	state = t.view()
	if _, ok := storage.FindPoint(state.Points, id); !ok || !t.mailboxAccess(uid, state) {
		return review, chosen, refuse.Denied
	}
	restrictions := t.restrictionAccess(uid, state)
	for _, saved := range entries {
		if target != "" && saved.Address != target {
			continue
		}
		c := mail.CompareMailbox(t.repo, live, uid, id, saved)
		if restrictions {
			mail.PlanRestrictions(t.repo, &c, live, uid, id)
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
		return review, chosen, refuse.Missing
	}
	return review, chosen, nil
}

func (t *Tenant) mailboxUndo(s job.State, id string, uid uint32, now time.Time) (job.Job, error) {
	i := s.JobIndex(id)
	if i < 0 || !system.Digest.MatchString(id) || !t.mailboxAccess(uid, s) {
		return job.Job{}, refuse.Denied
	}
	j := s.Jobs[i]
	if !t.ownsJob(uid, j) || j.Action != "restoreMailbox" || j.MailboxCreated || j.RestrictionsApplied || j.State != "Completed" || !now.Before(j.Finished.Add(mail.MailboxUndoLifetime)) {
		return job.Job{}, refuse.Missing
	}
	if _, err := os.Stat(filepath.Join(t.repo.Work, "mailboxundo-"+id)); err != nil {
		return job.Job{}, refuse.Missing
	}
	return j, nil
}

func (t *Tenant) previousMailbox(ctx context.Context, j job.Job) (mail.MailboxComparison, error) {
	var empty mail.MailboxComparison
	parent, err := t.mailboxUndo(t.view(), j.Parent, j.UID, time.Now())
	if err != nil {
		return empty, err
	}
	var h mail.MailboxHistory
	if t.repo.LoadUndo("mailbox", j.Parent, &h) != nil || h.Before.Address != parent.Target || j.Target != parent.Target || !system.Digest.MatchString(h.Revision) {
		return empty, refuse.Invalid
	}
	live, err := t.liveMailboxes(ctx, j.UID)
	if err != nil {
		return empty, err
	}
	c := mail.CompareMailbox(t.repo, live, j.UID, j.Parent, h.Before)
	if c.Current == nil || c.Revision != h.Revision {
		return empty, mail.MailboxChanged
	}
	return c, nil
}

func (t *Tenant) restoreMailbox(ctx context.Context, j *job.Job) error {
	var c mail.MailboxComparison
	var err error
	undo := j.Action == "undoMailbox"
	if undo {
		c, err = t.previousMailbox(ctx, *j)
	} else {
		_, c, err = t.planMailbox(ctx, j.UID, Request{ID: j.Point, Target: j.Target}, nil)
		if err == nil {
			err = c.Approve(j.Mailbox)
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
		fresh := mail.CompareMailbox(t.repo, live, j.UID, key, c.Saved)
		mail.PlanRestrictions(t.repo, &fresh, live, j.UID, key)
		if err = fresh.Approve(j.Mailbox); err != nil {
			return err
		}
		return t.applyRestrictions(ctx, j, fresh)
	}
	if mail.CompareMailbox(t.repo, live, j.UID, key, c.Saved).Revision != c.Revision {
		return mail.MailboxChanged
	}
	create := c.Current == nil
	if err = mail.CheckMailboxUser(ctx, t.repo.Account, j.Target, create); err != nil {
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
		mail.PrepareNewMailbox(args)
	} else {
		// A quota restore never resets the login, removes a restriction or
		// releases messages held in the outbound queue.
		want = *c.Current
		want.QuotaMB = c.Saved.QuotaMB
	}
	writeErr := t.repo.UAPI(finish, "Email", fn, args, nil)
	clear(args)
	after, err := t.liveMailboxes(finish, j.UID)
	if err != nil || !after.Domains[domain] {
		return mail.MailboxUnverified
	}
	actual, exists := after.Users[j.Target]
	if writeErr != nil && mail.CompareMailbox(t.repo, after, j.UID, key, c.Saved).Revision == c.Revision && mail.CheckMailboxUser(finish, t.repo.Account, j.Target, create) == nil {
		return mail.MailboxRejected
	}
	if !exists || actual.MailboxSettings != want || create && writeErr != nil || mail.CheckMailboxUser(finish, t.repo.Account, j.Target, false) != nil {
		return mail.MailboxUnverified
	}
	stamp, err := ftp.OwnedDirectory(t.repo.Account, mail.MailboxDir(j.Target), false)
	if err != nil || !create && c.PathID != stamp {
		return mail.MailboxUnverified
	}
	if create {
		j.MailboxCreated = true
		return nil
	}
	if undo {
		if os.Remove(filepath.Join(t.repo.Work, "mailboxundo-"+j.Parent)) != nil {
			return mail.MailboxUnverified
		}
		return nil
	}
	reverse := mail.CompareMailbox(t.repo, after, j.UID, j.ID, *c.Current)
	if reverse.Revision == "" || t.repo.SaveUndo("mailbox", j.ID, mail.MailboxHistory{Before: *c.Current, Revision: reverse.Revision}) != nil {
		return mail.MailboxUnverified
	}
	return nil
}
