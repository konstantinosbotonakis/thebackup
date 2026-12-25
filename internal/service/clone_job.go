package service

import (
	"context"
	"errors"
	"os"

	"thebackup/internal/account"
	"thebackup/internal/clone"
	"thebackup/internal/groups"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/system"
)

func (t *Tenant) cloneSource(ctx context.Context, j job.Job) (groups.GroupJob, clone.Request, error) {
	var q clone.Request
	if t.groups == nil || t.repo.Held != nil || t.repo.Directory != "" || j.UID != 0 || j.Attempt != 1 || !system.Digest.MatchString(j.ID) {
		return groups.GroupJob{}, q, refuse.Denied
	}
	if _, err := t.liveGroup(ctx, j); err != nil {
		return groups.GroupJob{}, q, refuse.GroupChanged
	}
	g, err := groups.FindGroup(t.groups.snapshot(), j.PlanID)
	if err != nil || g.Version != j.GroupVersion || g.Plan.Disabled || g.Clone == nil || g.Clone.Peer != j.Target {
		return g, q, refuse.GroupChanged
	}
	p, err := clone.Destination(g)
	if err != nil {
		return g, q, err
	}
	who, details, err := account.Metadata(t.repo.Name)
	if err != nil || who != t.repo.Identity || !plan.ZoneName(details.Domain) || j.CloneBinding != system.ReviewDigest([]any{who, details}) {
		return g, q, groups.CloneChanged
	}
	q = clone.Request{Account: who.Name, Source: system.ReviewDigest([]any{t.repo.ID, who, details.Owner}), Receiver: p.Receiver, Run: j.ID, Domain: details.Domain, Refresh: g.Clone.Refresh, Suspend: g.Clone.Suspend || details.Suspended, Owner: g.Clone.Owner, Package: g.Clone.Package}
	return g, q, nil
}

func (t *Tenant) cloneAccount(ctx context.Context, j *job.Job) error {
	g, q, err := t.cloneSource(ctx, *j)
	if err != nil {
		return err
	}
	if err = t.beforeHooks(ctx, j); err != nil {
		return err
	}
	check := func() error {
		_, now, e := t.cloneSource(ctx, *j)
		if e != nil {
			return e
		}
		if q != now {
			return groups.CloneChanged
		}
		return ctx.Err()
	}
	if err = check(); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(t.repo.Work, "capture-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	var stats job.CloneStats
	f, m, err := clone.MakeClonePackage(ctx, g, q, dir, &stats)
	if err != nil {
		return err
	}
	defer f.Close()
	if err = check(); err != nil {
		return err
	}
	p, err := clone.Destination(g)
	if err != nil {
		return err
	}
	j.Stage = "sendClone"
	if err = t.checkpoint(*j); err != nil {
		return err
	}
	err = clone.WithClonePeer(ctx, p.Alias, func(w clone.Wire, h clone.Hello) error {
		if h.Receiver != q.Receiver || q.Refresh && !h.Refresh {
			return groups.CloneChanged
		}
		if w.Send(q) != nil {
			return clone.Unavailable
		}
		if err := w.Expect(j.ID, "accepted"); err != nil {
			return err
		}
		if w.Send(m) != nil {
			return clone.Unavailable
		}
		if err := w.Expect(j.ID, "ready"); err != nil {
			return err
		}
		if err := w.SendBlocks(ctx, f, &stats); err != nil {
			return clone.Unavailable
		}
		if err := w.Expect(j.ID, "verified"); err != nil {
			return err
		}
		if err := check(); err != nil {
			return err
		}
		sent := stats
		j.Clone = &sent
		j.Stage = "applyClone"
		if err := t.checkpoint(*j); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if w.Send(clone.Reply{State: "apply", Run: j.ID}) != nil {
			return clone.Unconfirmed
		}
		var ack clone.Reply
		if w.Receive(&ack) != nil || ack.Run != j.ID {
			return clone.Unconfirmed
		}
		switch ack.State {
		case "refused":
			return clone.Conflict
		case "created", "refreshed":
			stats.Refresh = ack.State == "refreshed"
			return nil
		default:
			return clone.Unconfirmed
		}
	})
	// Checkpointed jobs are immutable snapshots. Publish the final counters
	// separately, including bytes sent before a failed transfer.
	final := stats
	j.Clone = &final
	if err != nil && ctx.Err() != nil && !errors.Is(err, clone.Unconfirmed) {
		return ctx.Err()
	}
	return err
}
