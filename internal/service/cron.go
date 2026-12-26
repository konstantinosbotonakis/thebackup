package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"thebackup/internal/cron"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func (t *Tenant) cronAccess(uid uint32, s job.State) bool {
	return t.permits(uid, "cron", s.CronRecovery)
}

// A root worker must also verify the account generation. Only a current
// account or explicitly authorised reseller may proceed under the account UID.
func (t *Tenant) authorizeCron(ctx context.Context, uid uint32) error {
	if !t.cronAccess(uid, t.view()) {
		return refuse.Denied
	}
	if uid != 0 {
		if !t.repo.HasFeature(ctx, "cron") {
			return refuse.Denied
		}
		for _, name := range []string{"cron.allow", "cron.deny"} {
			data, err := os.ReadFile("/etc/" + name)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return refuse.Denied
			}
			listed := false
			for line := range strings.SplitSeq(string(data), "\n") {
				if strings.TrimSpace(line) == t.repo.Name {
					listed = true
					break
				}
			}
			if listed != (name == "cron.allow") {
				return refuse.Denied
			}
			return cron.Identity(t.repo.Account)
		}
		return refuse.Denied
	}
	return cron.Identity(t.repo.Account)
}

func (t *Tenant) cronPreview(ctx context.Context, uid uint32, point string) (cron.Review, error) {
	pt, ok := storage.FindPoint(t.view().Points, point)
	if !ok || !pt.Supports("cron") {
		return cron.Review{}, refuse.Denied
	}
	if err := t.authorizeCron(ctx, uid); err != nil {
		return cron.Review{}, err
	}
	backup, err := cron.SavedCron(ctx, t.repo, point)
	if err != nil {
		return cron.Review{}, err
	}
	live, err := cron.Crontab(ctx, t.repo, nil)
	if err != nil {
		return cron.Review{}, err
	}
	review, err := cron.CompareCron(t.repo.ID, point, uid, live, backup)
	if err == nil && uid != 0 {
		login, e := cron.LoginShell(t.repo.Name)
		if e != nil {
			return cron.Review{}, e
		}
		review.Restrict(login)
	}
	return review, err
}

func (t *Tenant) cronUndo(s job.State, id string, uid uint32, now time.Time) (job.Job, error) {
	i := s.JobIndex(id)
	if i < 0 || !system.Digest.MatchString(id) || !t.cronAccess(uid, s) {
		return job.Job{}, refuse.Denied
	}
	j := s.Jobs[i]
	if !t.ownsJob(uid, j) || j.Action != "restoreCron" || j.State != "Completed" || !now.Before(j.Finished.Add(cron.UndoLifetime)) {
		return job.Job{}, refuse.Missing
	}
	if _, err := os.Stat(filepath.Join(t.repo.Work, "cronundo-"+id)); err != nil {
		return job.Job{}, refuse.Missing
	}
	return j, nil
}

func (t *Tenant) restoreCron(ctx context.Context, j *job.Job) error {
	r := t.repo
	var next cron.Table
	var before string
	var err error
	if j.Action == "undoCron" {
		if _, err = t.cronUndo(t.view(), j.Parent, j.UID, time.Now()); err != nil {
			return err
		}
		history, err := cron.LoadCronUndo(r, j.Parent)
		if err != nil {
			return err
		}
		before, next = history.After, history.Before
	} else {
		review, err := t.cronPreview(ctx, j.UID, j.Point)
		if err != nil {
			return err
		}
		next, err = review.Selected(j.Cron, j.Overwrite)
		if err != nil {
			return err
		}
		before = system.ReviewDigest(review.Current)
		if err = cron.SaveCronUndo(r, j.ID, review.Current, next); err != nil {
			return err
		}
	}
	if err = t.authorizeCron(ctx, j.UID); err != nil {
		return err
	}
	j.Stage = "applyCron"
	if err = t.checkpoint(*j); err != nil {
		return err
	}
	// External editors do not participate in our queue. Re-read immediately
	// before installation. Cronie has no compare-and-swap operation.
	live, err := cron.Crontab(ctx, r, nil)
	if err != nil {
		return err
	}
	if system.ReviewDigest(live) != before {
		return cron.Changed
	}
	if j.Action == "undoCron" && j.UID != 0 {
		login, err := cron.LoginShell(r.Name)
		if err != nil {
			return err
		}
		if cron.LeavesJail(live, next, login) {
			return cron.Shell
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	_, writeErr := cron.Crontab(finish, r, &next)
	actual, err := cron.Crontab(finish, r, nil)
	if err != nil {
		return cron.Unverified
	}
	if writeErr != nil && actual == live {
		return writeErr
	}
	if actual != next {
		return cron.Unverified
	}
	if j.Action == "undoCron" {
		if err = os.Remove(filepath.Join(r.Work, "cronundo-"+j.Parent)); err != nil {
			return cron.Unverified
		}
	}
	return nil
}
