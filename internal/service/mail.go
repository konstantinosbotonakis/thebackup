package service

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func (t *Tenant) mailAccess(uid uint32, s job.State) bool {
	return t.permits(uid, "mail", s.MailRecovery)
}

func (t *Tenant) mailSource(s job.State, id string, uid uint32, now time.Time) (job.Job, error) {
	if !system.Digest.MatchString(id) || !t.mailAccess(uid, s) {
		return job.Job{}, refuse.Denied
	}
	for _, j := range s.Jobs {
		if j.ID != id {
			continue
		}
		if !t.ownsJob(uid, j) {
			return job.Job{}, refuse.Denied
		}
		if j.Action == "prepareMail" && j.State == "Completed" && now.Before(j.Finished.Add(job.Lifetime)) && storage.HasPoint(s.Points, j.Point) {
			return j, nil
		}
		break
	}
	return job.Job{}, refuse.Missing
}

func (t *Tenant) reviewMail(ctx context.Context, id string, uid uint32) (mail.Review, error) {
	var m mail.Review
	if _, err := t.mailSource(t.view(), id, uid, time.Now()); err != nil {
		return m, err
	}
	f, err := os.Open(filepath.Join(t.repo.Work, "mailplan-"+id))
	if err != nil {
		return m, refuse.Missing
	}
	defer f.Close()
	if err = system.ReadJSON(f, &m); err != nil {
		return m, err
	}
	m.Targets, err = mail.Targets(ctx, t.repo.Account)
	return m, err
}
