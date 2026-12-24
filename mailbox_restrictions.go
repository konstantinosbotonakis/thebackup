package main

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// Separate consent from a quota edit. The service derives the changes from
// the encrypted inventory and live account, never from client-supplied flags.
type restrictionPlan struct {
	After            mailboxSettings
	Revision         string
	Guarded, Pending bool
	maximum          int64
}

func (t *Tenant) restrictionAccess(uid uint32, s State) bool {
	return t.mailboxAccess(uid, s) && t.permits(uid, "mailRestrictions", s.MailboxRestrictions)
}

func (r Repository) planRestrictions(c *mailboxComparison, live mailboxState, uid uint32, point string) {
	saved := c.Saved
	if c.pathID == "" || !saved.restricted() {
		return
	}
	pending, err := r.incomingGuard(saved).pending()
	if err != nil || pending && !saved.Incoming {
		if c.Current == nil {
			c.Issue = "Ask the administrator to check the pending delivery block"
		}
		return
	}
	p := restrictionPlan{After: saved, Pending: pending, Guarded: pending, maximum: live.maximum}
	if c.Current == nil {
		if saved.Held && saved.Outgoing {
			c.Issue = "Check conflicting outgoing restrictions in cPanel"
			return
		}
		if saved.Incoming {
			local, _, _ := strings.Cut(saved.Address, "@")
			if strings.Contains(local, "+") || !guardReady() {
				c.Issue = "The server must be able to defer incoming mail before this address can be recreated. Contact the administrator."
				return
			}
			p.Guarded = true
		}
		c.Issue = ""
	} else {
		// Never replace a live hold with a rejection, or release a hold.
		// Preserve the password, quota and all existing restrictions.
		after := *c.Current
		after.Login = after.Login || saved.Login
		after.Incoming = after.Incoming || saved.Incoming
		if !after.Outgoing && !after.Held && saved.Outgoing != saved.Held {
			after.Outgoing, after.Held = saved.Outgoing, saved.Held
		}
		if after == *c.Current && !pending {
			return
		}
		p.After = after
	}
	p.Revision = reviewDigest([]any{"restrict", r.ID, r.Identity, uid, point, saved, c.Current, c.pathID, live.maximum, p})
	c.Restrictions = &p
}

func prepareNewMailbox(args map[string]string) {
	args["send_welcome_email"] = "0"
	args["skip_update_db"] = "0"
	args["password"] = "Tb8!" + token()[:36]
}

// Verify every transition before the next write. A timeout, changed owner,
// lost acknowledgement or replaced mailbox leaves the operation unconfirmed.
func (t *Tenant) applyRestrictions(ctx context.Context, j *Job, c mailboxComparison) error {
	plan := c.Restrictions
	create := c.Current == nil
	guard := t.repo.incomingGuard(c.Saved)
	if !t.restrictionAccess(j.UID, t.view()) || !t.liveGrant(*j) {
		return denied
	}
	if err := t.repo.checkMailboxUser(ctx, j.Target, create); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Minute)
	defer cancel()

	abortBeforeWrite := func(err error) error {
		if plan.Guarded && !plan.Pending && guard.clear() != nil {
			return mailboxUnverified
		}
		return err
	}
	if plan.Guarded {
		if !plan.Pending {
			if err := guard.place(); err != nil {
				return err
			}
		}
		if !guard.verify(finish) {
			return abortBeforeWrite(guardUnavailable)
		}
	}
	// Recheck identity after routing checks. The route marker itself is the
	// only change we expect between review and account creation.
	live, err := t.liveMailboxes(finish, j.UID)
	if err != nil || !t.liveGrant(*j) || !t.restrictionAccess(j.UID, t.view()) {
		return abortBeforeWrite(denied)
	}
	now := t.repo.compareMailbox(live, j.UID, j.Point, c.Saved)
	if live.maximum != plan.maximum || now.pathID != c.pathID || (now.Current == nil) != create || !create && *now.Current != *c.Current {
		return abortBeforeWrite(mailboxChanged)
	}

	if plan.Guarded && !guard.verify(finish) {
		return abortBeforeWrite(guardUnavailable)
	}
	stamp := c.pathID
	current := mailboxSettings{Address: j.Target, QuotaMB: plan.After.QuotaMB}
	verify := func() bool {
		state, err := t.liveMailboxes(finish, j.UID)
		if err != nil || state.users[j.Target].mailboxSettings != current || !t.liveGrant(*j) || !t.restrictionAccess(j.UID, t.view()) {
			return false
		}
		id, err := t.repo.ownedDirectory(mailboxDir(j.Target), false)
		if err != nil || stamp != "" && stamp != id || t.repo.checkMailboxUser(finish, j.Target, false) != nil {
			return false
		}
		stamp = id
		return true
	}
	if create {
		if err := t.repo.checkMailboxUser(finish, j.Target, true); err != nil {
			return abortBeforeWrite(err)
		}
		user, domain, _ := strings.Cut(j.Target, "@")
		args := map[string]string{"email": user, "domain": domain, "quota": strconv.FormatInt(current.QuotaMB, 10)}
		prepareNewMailbox(args)
		err = t.repo.uapi(finish, "Email", "add_pop", args, nil)
		clear(args)
		stamp = ""
		if err != nil || !verify() {
			return mailboxUnverified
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
		if t.repo.uapi(finish, "Email", step.fn, map[string]string{"email": j.Target}, nil) != nil || !verify() {
			return mailboxUnverified
		}
	}
	if current != plan.After {
		return mailboxUnverified
	}
	if plan.Guarded && (!current.Incoming || !verify() || guard.clear() != nil) {
		return mailboxUnverified
	}
	j.MailboxCreated = create
	j.RestrictionsApplied = true
	return nil
}
