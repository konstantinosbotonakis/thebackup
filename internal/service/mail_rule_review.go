package service

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func (t *Tenant) routeGranted(uid uint32, k plan.RouteKind) bool {
	return t.routeAccess(uid, t.view(), k) && t.storageRepo().Role(uid) != ""
}

// routeAllowed also asks cPanel for the feature of the hosting plan.
func (t *Tenant) routeAllowed(ctx context.Context, uid uint32, k plan.RouteKind) bool {
	if !t.routeGranted(uid, k) {
		return false
	}
	if uid == 0 {
		return true
	}
	var app struct{ Feature string }
	return t.repo.UAPI(ctx, "Branding", "get_application_information", map[string]string{"app_key": mail.App(k)}, &app) == nil && mail.FeatureName.MatchString(app.Feature) && t.repo.UAPI(ctx, "Features", "has_feature", map[string]string{"name": app.Feature}, nil) == nil
}

func (t *Tenant) routeUndo(s job.State, id string, uid uint32, now time.Time) (job.Job, error) {
	i := s.JobIndex(id)
	if i < 0 || !system.Digest.MatchString(id) {
		return job.Job{}, refuse.Missing
	}
	j := s.Jobs[i]
	if !t.ownsJob(uid, j) || !t.routeAccess(uid, s, j.RouteKind) {
		return job.Job{}, refuse.Denied
	}
	if j.Action != "restoreMailRules" || j.Unconfirmed || j.Routes < 1 || j.State != "Completed" && j.State != "Partial" || !now.Before(j.Finished.Add(mail.RouteLifetime)) {
		return job.Job{}, refuse.Missing
	}
	for _, child := range s.Jobs {
		if child.Parent == id && child.Action == "undoMailRules" && (child.Unconfirmed || child.State == "Completed") {
			return job.Job{}, refuse.Missing
		}
	}
	if _, err := os.Stat(filepath.Join(t.repo.Work, "routingundo-"+id)); err != nil {
		return job.Job{}, refuse.Missing
	}
	return j, nil
}

func (t *Tenant) planRouting(ctx context.Context, uid uint32, id string, k plan.RouteKind, undo bool) (mail.RoutePlan, error) {
	p := mail.RoutePlan{Undo: undo}
	if !system.Digest.MatchString(id) || !t.routeGranted(uid, k) {
		return p, refuse.Denied
	}
	allowed := func() error {
		if !t.routeAllowed(ctx, uid, k) {
			return refuse.Denied
		}
		return nil
	}
	var idx mail.RouteIndex
	var expected string
	s := t.view()
	if undo {
		if err := allowed(); err != nil {
			return p, err
		}
		job, err := t.routeUndo(s, id, uid, time.Now())
		if err != nil || job.RouteKind != k {
			return p, refuse.Denied
		}
		var h mail.RouteHistory
		if t.repo.LoadUndo("routing", id, &h) != nil || h.Kind != k || !system.Digest.MatchString(h.After) || len(h.Reverse) < 1 || len(h.Reverse) > mail.MaxRouteChanges {
			return p, refuse.Invalid
		}
		for _, r := range h.Reverse {
			if !r.Valid(k, t.repo.Name) {
				return p, refuse.Invalid
			}
		}
		idx.Kind, idx.Entries, expected = k, h.Reverse, h.After
	} else {
		point, ok := storage.FindPoint(s.Points, id)
		if !ok || !mail.Has(point.MailRules, k) || !point.Supports(string(k)) {
			return p, refuse.Missing
		}
		if err := system.Together(allowed, func() (err error) { idx, err = mail.SavedMailRules(ctx, t.repo, id, k); return }); err != nil {
			return p, err
		}
	}
	lookups := mail.RouteLookups(k, idx.Entries, undo)
	live, err := mail.RouteInventory(ctx, t.repo.Account, k, lookups)
	if err != nil {
		return p, err
	}
	if !t.routeGranted(uid, k) {
		return p, refuse.Denied
	}
	p.Live = live
	p.Review = live.CompareRouting(idx, undo)
	if undo && (live.Stamp(mail.RouteScopes(idx.Entries)) != expected || len(p.Review.Rows) != len(idx.Entries)) {
		return p, mail.RouteChanged
	}
	p.Review.Revision = system.ReviewDigest([]any{t.repo.ID, t.repo.Identity, uid, t.grantStamp(uid), s.RoutingEpoch[k], id, undo, live.Stamp(lookups), p.Review})
	return p, nil
}
