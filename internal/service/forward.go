package service

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func (t *Tenant) forwardAccess(uid uint32, s job.State) job.ForwardGrants {
	return job.ForwardGrants{Address: t.permits(uid, "forwarders", s.ForwardRecovery), Domain: t.permits(uid, "domainForwarders", s.DomainForwardRecovery)}
}

// cPanel has a feature for the forwarders of addresses and one for those of
// whole domains. A hosting plan can include only one of them.
func (t *Tenant) liveForwarders(ctx context.Context, uid uint32) (mail.ForwardLive, job.ForwardGrants, error) {
	g := t.forwardAccess(uid, t.view())
	if g == (job.ForwardGrants{}) {
		return mail.ForwardLive{}, g, refuse.Denied
	}
	included := func(grant *bool, feature string) func() error {
		return func() error {
			*grant = *grant && (uid == 0 || t.repo.HasFeature(ctx, feature))
			return nil
		}
	}
	var v mail.ForwardLive
	err := system.Together(
		included(&g.Address, "forwarders"),
		included(&g.Domain, "emaildomainfwd"),
		func() (err error) { v, err = mail.ForwardInventory(ctx, t.repo.Account); return },
	)
	if g == (job.ForwardGrants{}) {
		err = refuse.Denied
	}
	if err != nil {
		return mail.ForwardLive{}, g, err
	}
	return v, g, nil
}

func (t *Tenant) planForwarders(ctx context.Context, uid uint32, id string, undo bool) (mail.ForwardPlan, error) {
	p := mail.ForwardPlan{Undo: undo}
	s := t.view()
	if t.forwardAccess(uid, s) == (job.ForwardGrants{}) {
		return p, refuse.Denied
	}
	var saved mail.ForwardIndex
	var after string
	if undo {
		if _, err := t.forwardUndo(s, id, uid, time.Now()); err != nil {
			return p, err
		}
		h, err := mail.LoadForwardUndo(t.repo, id)
		if err != nil {
			return p, err
		}
		saved.Rules, after = h.Rules, h.After
	} else {
		point, ok := storage.FindPoint(s.Points, id)
		if !ok || !point.ForwardIndex || !point.Supports("forwarders") {
			return p, refuse.Missing
		}
		var err error
		saved, err = mail.SavedForwarders(ctx, t.repo, id)
		if err != nil {
			return p, err
		}
	}
	live, g, err := t.liveForwarders(ctx, uid)
	if err != nil {
		return p, err
	}
	p.Live, p.Grants = live, g
	p.Review = live.Compare(saved, g, undo)
	if undo && (len(p.Review.Rows) != len(saved.Rules) || after != live.Fingerprint()) {
		return p, mail.ForwardChanged
	}
	p.Review.Revision = system.ReviewDigest([]any{t.repo.ID, t.repo.Identity, uid, id, undo, g, live.Fingerprint(), p.Review})
	return p, nil
}

func (t *Tenant) forwardUndo(s job.State, id string, uid uint32, now time.Time) (job.Job, error) {
	i := s.JobIndex(id)
	if i < 0 || !system.Digest.MatchString(id) {
		return job.Job{}, refuse.Missing
	}
	j := s.Jobs[i]
	g := t.forwardAccess(uid, s)
	if !t.ownsJob(uid, j) || j.ForwardKinds.Address && !g.Address || j.ForwardKinds.Domain && !g.Domain || g == (job.ForwardGrants{}) {
		return job.Job{}, refuse.Denied
	}
	if j.Action != "restoreForwarders" || j.Unconfirmed || j.State != "Completed" && j.State != "Partial" || !now.Before(j.Finished.Add(mail.ForwardUndoLifetime)) {
		return job.Job{}, refuse.Missing
	}
	if _, err := os.Stat(filepath.Join(t.repo.Work, "forwardundo-"+id)); err != nil {
		return job.Job{}, refuse.Missing
	}
	return j, nil
}

func (t *Tenant) restoreForwarders(ctx context.Context, j *job.Job) error {
	undo := j.Action == "undoForwarders"
	id := j.Point
	if undo {
		id = j.Parent
	}
	p, err := t.planForwarders(ctx, j.UID, id, undo)
	if err != nil {
		return err
	}
	changes, err := p.SelectRules(j.Forward)
	if err != nil {
		return err
	}
	j.Stage = "applyForwarders"
	if err = t.checkpoint(*j); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	live := p.Live
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	deadline, _ := finish.Deadline()
	pace := pace{deadline: deadline}
	var applied []mail.ForwardRule
	var stop error
	for _, r := range changes {
		if !mail.Allows(p.Grants, r) || !live.Domains[mail.RoutingDomain(r.From)] || live.Protected[r.From] {
			return mail.ForwardUnverified
		}
		// The verified changes keep their undo when the permission or the time ends here.
		if stop = pace.next(mail.Allows(t.forwardAccess(j.UID, t.view()), r), time.Now()); stop != nil {
			if len(applied) == 0 {
				return refuse.Denied
			}
			break
		}
		want := live.Changed(r, undo)
		writeErr := mail.ApplyForward(finish, t.repo.Account, r, undo)
		after, readErr := mail.ForwardInventory(finish, t.repo.Account)
		if readErr != nil || !maps.Equal(live.Domains, after.Domains) {
			return mail.ForwardUnverified
		}
		now := after.Fingerprint()
		if writeErr != nil && now == live.Fingerprint() {
			if len(applied) == 0 {
				return errors.Join(mail.ForwardRejected, writeErr)
			}
			stop = mail.StopRefused
			break
		}
		// cPanel reads the list that the mail server uses. If exactly this
		// change is there, a lost answer does not matter.
		if now != want.Fingerprint() {
			return mail.ForwardUnverified
		}
		applied = append(applied, r)
		j.Forwarded = len(applied)
		if r.Domain() {
			j.ForwardKinds.Domain = true
		} else {
			j.ForwardKinds.Address = true
		}
		live = after
	}
	if undo {
		if stop != nil {
			if err = mail.SaveForwardUndo(t.repo, j.Parent, mail.ForwardHistory{After: live.Fingerprint(), Rules: changes[len(applied):]}); err != nil {
				return mail.ForwardUnverified
			}
			return stop
		}
		if err = os.Remove(filepath.Join(t.repo.Work, "forwardundo-"+j.Parent)); err != nil {
			return mail.ForwardUnverified
		}
	} else {
		slices.Reverse(applied)
		if err = mail.SaveForwardUndo(t.repo, j.ID, mail.ForwardHistory{After: live.Fingerprint(), Rules: applied}); err != nil {
			return mail.ForwardUnverified
		}
	}
	return stop
}

// pace ends a series of changes while there is still time to confirm the next
// one. A change that runs out of time would leave everything without an undo.
type pace struct {
	deadline, started time.Time
	longest           time.Duration
}

// next returns the reason if no other change may start.
func (p *pace) next(allowed bool, now time.Time) error {
	if !allowed {
		return mail.StopDenied
	}
	if !p.started.IsZero() {
		p.longest = max(p.longest, now.Sub(p.started))
	}
	p.started = now
	if p.deadline.Sub(now) <= 2*p.longest {
		return mail.StopTime
	}
	return nil
}
