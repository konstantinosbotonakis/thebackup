package mail

import (
	"strings"

	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// Separate consent from a quota edit. The service derives the changes from
// the encrypted inventory and live account, never from client-supplied flags.
type restrictionPlan struct {
	After            MailboxSettings
	Revision         string
	Guarded, Pending bool
	Maximum          int64 `json:"-"`
}

func PlanRestrictions(r storage.Repository, c *MailboxComparison, live MailboxState, uid uint32, point string) {
	saved := c.Saved
	if c.PathID == "" || !saved.restricted() {
		return
	}
	pending, err := IncomingGuard(r, saved).pending()
	if err != nil || pending && !saved.Incoming {
		if c.Current == nil {
			c.Issue = "Ask the administrator to check the pending delivery block"
		}
		return
	}
	p := restrictionPlan{After: saved, Pending: pending, Guarded: pending, Maximum: live.Maximum}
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
	p.Revision = system.ReviewDigest([]any{"restrict", r.ID, r.Identity, uid, point, saved, c.Current, c.PathID, live.Maximum, p})
	c.Restrictions = &p
}

func PrepareNewMailbox(args map[string]string) {
	args["send_welcome_email"] = "0"
	args["skip_update_db"] = "0"
	args["password"] = "Tb8!" + system.Token()[:36]
}
