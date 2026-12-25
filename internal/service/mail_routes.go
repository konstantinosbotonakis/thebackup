package service

import (
	"context"
	"slices"
	"time"

	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// Messages.

func (s *Service) listMailboxes(ctx context.Context, c *call, in pointInput) (Result, error) {
	t := c.tenant
	state := t.view()
	if !t.mailAccess(c.uid, state) {
		return Result{}, refuse.Denied
	}
	if p, ok := storage.FindPoint(t.visiblePoints(c.uid, state), in.ID); !ok || !p.Supports("mail") {
		return Result{}, refuse.Invalid
	}
	boxes, err := mail.Mailboxes(ctx, t.repo, in.ID)
	return Result{Mailboxes: boxes}, err
}

func (s *Service) reviewMessages(ctx context.Context, c *call, in jobInput) (Result, error) {
	review, err := c.tenant.reviewMail(ctx, in.ID, c.uid)
	return Result{Mail: &review}, err
}

type messageSearch struct {
	ID, Folder, Search string
	Cursor             uint32
}

func (s *Service) listMessages(ctx context.Context, c *call, in messageSearch) (Result, error) {
	page, err := c.tenant.mailMessages(ctx, in, c.uid)
	return Result{Page: &page}, err
}

type messageRestore struct {
	ID, Target, Folder, MessageKey string
	Merge                          bool
}

func (s *Service) restoreMessages(ctx context.Context, c *call, in messageRestore) (Result, error) {
	review, err := c.tenant.reviewMail(ctx, in.ID, c.uid)
	if err != nil {
		return Result{}, err
	}
	if !slices.Contains(review.Targets, in.Target) {
		return Result{}, refuse.Denied
	}
	if in.Folder != "" && !slices.ContainsFunc(review.Folders, func(f mail.Folder) bool { return f.Name == in.Folder }) {
		return Result{}, refuse.Invalid
	}
	return s.done(c, c.queueMessages(in))
}

func (c *call) queueMessages(in messageRestore) error {
	j := job.Job{Target: in.Target, Folder: in.Folder, Merge: in.Merge, MessageKey: in.MessageKey}
	return c.queue(in, j, func(s *job.State, j *job.Job, now time.Time) error {
		source, err := c.tenant.mailSource(*s, in.ID, c.uid, now)
		if err != nil {
			return err
		}
		if in.MessageKey != "" && (in.Folder == "" || !system.Digest.MatchString(in.MessageKey)) {
			return refuse.Invalid
		}
		if in.Merge && in.Target != mail.Address(source.Path) {
			return refuse.Denied
		}
		if !mail.ValidMailbox(in.Target) || in.Folder != "" && !mail.SafeFolder(in.Folder) {
			return refuse.Invalid
		}
		follows(j, source)
		return nil
	})
}

// Mailboxes with their quota and restrictions.

type mailboxSearch struct {
	ID, Target, Search string
	Paged              bool
	Cursor             uint32
}

func (s *Service) reviewMailbox(ctx context.Context, c *call, in mailboxSearch) (Result, error) {
	review, _, err := c.tenant.planMailbox(ctx, c.uid, in, &s.mailPages)
	return Result{Mailbox: &review}, err
}

type mailboxRestore struct {
	ID, Target string
	Mailbox    *job.MailboxSelection
}

func (s *Service) restoreAddress(ctx context.Context, c *call, in mailboxRestore) (Result, error) {
	_, change, err := c.tenant.planMailbox(ctx, c.uid, mailboxSearch{ID: in.ID, Target: in.Target}, nil)
	if err != nil {
		return Result{}, err
	}
	if err = change.Approve(in.Mailbox); err != nil {
		return Result{}, err
	}
	if err = mail.CheckMailboxUser(ctx, c.tenant.repo.Account, in.Target, change.Current == nil); err != nil {
		return Result{}, err
	}
	return s.done(c, c.queueMailbox(in))
}

func (c *call) queueMailbox(in mailboxRestore) error {
	t := c.tenant
	return c.queue(in, job.Job{Point: in.ID, Target: in.Target, Mailbox: in.Mailbox}, func(s *job.State, _ *job.Job, _ time.Time) error {
		if !t.mailboxAccess(c.uid, *s) || in.Mailbox != nil && in.Mailbox.Restrictions && !t.restrictionAccess(c.uid, *s) {
			return refuse.Denied
		}
		p, err := restorable(s, in.ID, "mailboxes")
		if err != nil {
			return err
		}
		if !p.MailboxIndex || !mail.MailboxName(in.Target) || in.Mailbox == nil || !in.Mailbox.Confirm || !system.Digest.MatchString(in.Mailbox.Revision) {
			return refuse.Invalid
		}
		return nil
	})
}

func (s *Service) undoAddress(_ context.Context, c *call, in jobInput) (Result, error) {
	return s.done(c, c.queueUndo(in, c.tenant.mailboxUndo))
}

// Forwarders. An undo gets a review of its own.

func (s *Service) reviewForwarders(undo bool) func(context.Context, *call, pointInput) (Result, error) {
	return func(ctx context.Context, c *call, in pointInput) (Result, error) {
		p, err := c.tenant.planForwarders(ctx, c.uid, in.ID, undo)
		return Result{Forward: &p.Review}, err
	}
}

type forwardChange struct {
	ID      string
	Forward *job.ForwardSelection
}

func (s *Service) changeForwarders(undo bool) func(context.Context, *call, forwardChange) (Result, error) {
	return func(ctx context.Context, c *call, in forwardChange) (Result, error) {
		p, err := c.tenant.planForwarders(ctx, c.uid, in.ID, undo)
		if err != nil {
			return Result{}, err
		}
		if _, err = p.SelectRules(in.Forward); err != nil {
			return Result{}, err
		}
		return s.done(c, c.queueForwarders(in, undo))
	}
}

func (c *call) queueForwarders(in forwardChange, undo bool) error {
	return c.queue(in, job.Job{Point: in.ID, Forward: in.Forward}, func(s *job.State, j *job.Job, now time.Time) error {
		if c.tenant.forwardAccess(c.uid, *s) == (job.ForwardGrants{}) {
			return refuse.Denied
		}
		if in.Forward == nil || !in.Forward.Confirm || !system.Digest.MatchString(in.Forward.Revision) || len(in.Forward.Selected) == 0 || len(in.Forward.Selected) > mail.MaxForwardChanges {
			return refuse.Invalid
		}
		if undo {
			return c.reverses(j, in.ID, c.tenant.forwardUndo, s, now)
		}
		if p, err := restorable(s, in.ID, "forwarders"); err != nil || !p.ForwardIndex {
			return refuse.Missing
		}
		return nil
	})
}

// Default addresses and filters.

type ruleReview struct {
	ID      string
	Routing *job.RouteSelection
}

func (s *Service) reviewMailRules(undo bool) func(context.Context, *call, ruleReview) (Result, error) {
	return func(ctx context.Context, c *call, in ruleReview) (Result, error) {
		if in.Routing == nil {
			return Result{}, refuse.Invalid
		}
		p, err := c.tenant.planRouting(ctx, c.uid, in.ID, in.Routing.Kind, undo)
		return Result{Routing: &p.Review}, err
	}
}

func (s *Service) changeMailRules(undo bool) func(context.Context, *call, ruleReview) (Result, error) {
	return func(ctx context.Context, c *call, in ruleReview) (Result, error) {
		if in.Routing == nil {
			return Result{}, refuse.Invalid
		}
		p, err := c.tenant.planRouting(ctx, c.uid, in.ID, in.Routing.Kind, undo)
		if err != nil {
			return Result{}, err
		}
		if _, err = p.SelectRoutes(in.Routing); err != nil {
			return Result{}, err
		}
		return s.done(c, c.queueMailRules(in, undo))
	}
}

func (c *call) queueMailRules(in ruleReview, undo bool) error {
	pick := in.Routing
	if pick == nil {
		return refuse.Invalid
	}
	return c.queue(in, job.Job{Point: in.ID, Routing: pick, RouteKind: pick.Kind}, func(s *job.State, j *job.Job, now time.Time) error {
		if !pick.Confirm || !system.Digest.MatchString(pick.Revision) || len(pick.Selected) == 0 || len(pick.Selected) > mail.MaxRouteChanges {
			return refuse.Invalid
		}
		if !c.tenant.routeAccess(c.uid, *s, pick.Kind) {
			return refuse.Denied
		}
		if undo {
			return c.reverses(j, in.ID, func(s job.State, id string, uid uint32, now time.Time) (job.Job, error) {
				source, err := c.tenant.routeUndo(s, id, uid, now)
				if err == nil && source.RouteKind != pick.Kind {
					err = refuse.Denied
				}
				return source, err
			}, s, now)
		}
		if p, err := restorable(s, in.ID, string(pick.Kind)); err != nil || !mail.Has(p.MailRules, pick.Kind) {
			return refuse.Missing
		}
		return nil
	})
}
