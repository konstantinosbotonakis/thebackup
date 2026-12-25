package service

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"

	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
)

func (t *Tenant) restoreRouting(ctx context.Context, j *job.Job) error {
	undo := j.Action == "undoMailRules"
	id := j.Point
	if undo {
		id = j.Parent
	}
	k := j.RouteKind
	p, err := t.planRouting(ctx, j.UID, id, k, undo)
	if err != nil {
		return err
	}
	changes, err := p.SelectRoutes(j.Routing)
	if err != nil {
		return err
	}
	scopes := mail.RouteLookups(k, changes, undo)
	live := p.Live
	if !t.liveGrant(*j) {
		return refuse.Denied
	}
	if err = t.checkConditions(*j); err != nil {
		return err
	}
	j.Stage = "applyRouting"
	if err = t.checkpoint(*j); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	deadline, _ := finish.Deadline()
	pace := pace{deadline: deadline}
	var applied []mail.Route
	for _, change := range changes {
		if !t.liveGrant(*j) || !t.routeGranted(j.UID, k) || t.checkConditions(*j) != nil || !pace.next(time.Now()) {
			if len(applied) == 0 {
				return refuse.Denied
			}
			break
		}
		if k == plan.DefaultAddresses {
			err = mail.VerifyDefault(finish, t.repo.Account, change.Scope, live)
		} else if undo {
			err = mail.VerifyFilterRemoval(finish, t.repo.Account, k, change, live)
		}
		if err != nil {
			if len(applied) == 0 {
				return err
			}
			break
		}
		fn, params, err := change.Params(k, t.repo.Name, undo)
		if err != nil {
			return err
		}
		before := live.Stamp(scopes)
		want, reverse, err := live.Changed(k, change, undo)
		if err != nil {
			return err
		}
		writeErr := t.repo.UAPI(finish, "Email", fn, params, nil)
		after, readErr := mail.RouteInventory(finish, t.repo.Account, k, scopes)
		if readErr != nil || !t.liveGrant(*j) || !t.routeGranted(j.UID, k) {
			return mail.RouteUnverified
		}
		now := after.Stamp(scopes)
		if writeErr != nil && now == before {
			if len(applied) == 0 {
				return mail.RouteRejected
			}
			live = after
			break
		}
		// A default address is read from the list that the mail server uses.
		// For filters, cPanel writes a second file, so only its answer counts.
		if writeErr != nil && k != plan.DefaultAddresses || now != want.Stamp(scopes) {
			return mail.RouteUnverified
		}
		applied = append(applied, reverse)
		j.Routes = len(applied)
		live = after
	}
	if undo && len(applied) == len(changes) {
		if os.Remove(filepath.Join(t.repo.Work, "routingundo-"+id)) != nil {
			return mail.RouteUnverified
		}
		return nil
	}
	historyID := j.ID
	reverse := applied
	if undo {
		historyID = id
		reverse = changes[len(applied):]
	} else {
		slices.Reverse(reverse)
	}
	h := mail.RouteHistory{Kind: k, After: live.Stamp(mail.RouteScopes(reverse)), Reverse: reverse}
	if t.repo.SaveUndo("routing", historyID, h) != nil {
		return mail.RouteUnverified
	}
	if len(applied) != len(changes) {
		return mail.RoutePartial
	}
	return nil
}
