package main

import (
	"context"
	"errors"
	"os"
)

func (g GroupJob) destination() (clonePeer, error) {
	if g.Clone == nil || !g.validClone() {
		return clonePeer{}, cloneInvalid
	}
	p, err := peerFor(g.Clone.Peer)
	if err != nil || p.Version != g.Clone.Version || g.Clone.Refresh && !p.Refresh {
		return clonePeer{}, cloneChanged
	}
	return p, nil
}

func (t *Tenant) cloneSource(ctx context.Context, j Job) (GroupJob, cloneRequest, error) {
	var q cloneRequest
	if t.groups == nil || t.repo.Held != nil || t.repo.Directory != "" || j.UID != 0 || j.Attempt != 1 || !digest.MatchString(j.ID) {
		return GroupJob{}, q, denied
	}
	if _, err := t.liveGroup(ctx, j); err != nil {
		return GroupJob{}, q, groupChanged
	}
	g, err := findGroup(t.groups.snapshot(), j.PlanID)
	if err != nil || g.Version != j.GroupVersion || g.Plan.Disabled || g.Clone == nil || g.Clone.Peer != j.Target {
		return g, q, groupChanged
	}
	p, err := g.destination()
	if err != nil {
		return g, q, err
	}
	who, details, err := accountMetadata(t.repo.Name)
	if err != nil || who != t.repo.Identity || !zoneName(details.Domain) || j.CloneBinding != reviewDigest([]any{who, details}) {
		return g, q, cloneChanged
	}
	q = cloneRequest{Account: who.Name, Source: reviewDigest([]any{t.repo.ID, who, details.Owner}), Receiver: p.Receiver, Run: j.ID, Domain: details.Domain, Refresh: g.Clone.Refresh, Suspend: g.Clone.Suspend || details.Suspended, Owner: g.Clone.Owner, Package: g.Clone.Package}
	return g, q, nil
}

func (t *Tenant) cloneAccount(ctx context.Context, j *Job) error {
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
			return cloneChanged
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
	var stats cloneStats
	f, m, err := makeClonePackage(ctx, g, q, dir, &stats)
	if err != nil {
		return err
	}
	defer f.Close()
	if err = check(); err != nil {
		return err
	}
	p, err := g.destination()
	if err != nil {
		return err
	}
	j.Stage = "sendClone"
	if err = t.checkpoint(*j); err != nil {
		return err
	}
	err = withClonePeer(ctx, p.Alias, func(w cloneWire, h cloneHello) error {
		if h.Receiver != q.Receiver || q.Refresh && !h.Refresh {
			return cloneChanged
		}
		if w.send(q) != nil {
			return cloneUnavailable
		}
		if err := w.expect(j.ID, "accepted"); err != nil {
			return err
		}
		if w.send(m) != nil {
			return cloneUnavailable
		}
		if err := w.expect(j.ID, "ready"); err != nil {
			return err
		}
		if err := w.sendBlocks(ctx, f, &stats); err != nil {
			return cloneUnavailable
		}
		if err := w.expect(j.ID, "verified"); err != nil {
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
		if w.send(cloneReply{"apply", j.ID}) != nil {
			return cloneUnconfirmed
		}
		var ack cloneReply
		if w.read(&ack) != nil || ack.Run != j.ID {
			return cloneUnconfirmed
		}
		switch ack.State {
		case "refused":
			return cloneConflict
		case "created", "refreshed":
			stats.Refresh = ack.State == "refreshed"
			return nil
		default:
			return cloneUnconfirmed
		}
	})
	// Checkpointed jobs are immutable snapshots. Publish the final counters
	// separately, including bytes sent before a failed transfer.
	final := stats
	j.Clone = &final
	if err != nil && ctx.Err() != nil && !errors.Is(err, cloneUnconfirmed) {
		return ctx.Err()
	}
	return err
}
