package service

import (
	"context"
	"strconv"
	"strings"
	"time"

	"thebackup/internal/ftp"
	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/refuse"
)

func (t *Tenant) restrictionAccess(uid uint32, s job.State) bool {
	return t.mailboxAccess(uid, s) && t.permits(uid, "mailRestrictions", s.MailboxRestrictions)
}

// Verify every transition before the next write. A timeout, changed owner,
// lost acknowledgement or replaced mailbox leaves the operation unconfirmed.
func (t *Tenant) applyRestrictions(ctx context.Context, j *job.Job, c mail.MailboxComparison) error {
	plan := c.Restrictions
	create := c.Current == nil
	guard := mail.IncomingGuard(t.repo, c.Saved)
	if !t.restrictionAccess(j.UID, t.view()) || !t.liveGrant(*j) {
		return refuse.Denied
	}
	if err := mail.CheckMailboxUser(ctx, t.repo.Account, j.Target, create); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Minute)
	defer cancel()

	abortBeforeWrite := func(err error) error {
		if plan.Guarded && !plan.Pending && guard.Clear() != nil {
			return mail.MailboxUnverified
		}
		return err
	}
	if plan.Guarded {
		if !plan.Pending {
			if err := guard.Place(); err != nil {
				return err
			}
		}
		if !guard.Verify(finish) {
			return abortBeforeWrite(mail.GuardUnavailable)
		}
	}
	// Recheck identity after routing checks. The route marker itself is the
	// only change we expect between review and account creation.
	live, err := t.liveMailboxes(finish, j.UID)
	if err != nil || !t.liveGrant(*j) || !t.restrictionAccess(j.UID, t.view()) {
		return abortBeforeWrite(refuse.Denied)
	}
	now := mail.CompareMailbox(t.repo, live, j.UID, j.Point, c.Saved)
	if live.Maximum != plan.Maximum || now.PathID != c.PathID || (now.Current == nil) != create || !create && *now.Current != *c.Current {
		return abortBeforeWrite(mail.MailboxChanged)
	}

	if plan.Guarded && !guard.Verify(finish) {
		return abortBeforeWrite(mail.GuardUnavailable)
	}
	stamp := c.PathID
	current := mail.MailboxSettings{Address: j.Target, QuotaMB: plan.After.QuotaMB}
	verify := func() bool {
		state, err := t.liveMailboxes(finish, j.UID)
		if err != nil || state.Users[j.Target].MailboxSettings != current || !t.liveGrant(*j) || !t.restrictionAccess(j.UID, t.view()) {
			return false
		}
		id, err := ftp.OwnedDirectory(t.repo.Account, mail.MailboxDir(j.Target), false)
		if err != nil || stamp != "" && stamp != id || mail.CheckMailboxUser(finish, t.repo.Account, j.Target, false) != nil {
			return false
		}
		stamp = id
		return true
	}
	if create {
		if err := mail.CheckMailboxUser(finish, t.repo.Account, j.Target, true); err != nil {
			return abortBeforeWrite(err)
		}
		user, domain, _ := strings.Cut(j.Target, "@")
		args := map[string]string{"email": user, "domain": domain, "quota": strconv.FormatInt(current.QuotaMB, 10)}
		mail.PrepareNewMailbox(args)
		err = t.repo.UAPI(finish, "Email", "add_pop", args, nil)
		clear(args)
		stamp = ""
		if err != nil || !verify() {
			return mail.MailboxUnverified
		}
	} else {
		current = *c.Current
	}
	for _, step := range []struct {
		fn     string
		flag   *bool
		wanted bool
	}{
		{"suspend_incoming", &current.Incoming, plan.After.Incoming},
		{"suspend_login", &current.Login, plan.After.Login},
		{"suspend_outgoing", &current.Outgoing, plan.After.Outgoing},
		{"hold_outgoing", &current.Held, plan.After.Held},
	} {
		if *step.flag || !step.wanted {
			continue
		}
		*step.flag = true
		if t.repo.UAPI(finish, "Email", step.fn, map[string]string{"email": j.Target}, nil) != nil || !verify() {
			return mail.MailboxUnverified
		}
	}
	if current != plan.After {
		return mail.MailboxUnverified
	}
	if plan.Guarded && (!current.Incoming || !verify() || guard.Clear() != nil) {
		return mail.MailboxUnverified
	}
	j.MailboxCreated = create
	j.RestrictionsApplied = true
	return nil
}
