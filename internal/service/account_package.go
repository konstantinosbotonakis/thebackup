package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"thebackup/internal/job"
	"thebackup/internal/recovery"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func (t *Tenant) createAccount(ctx context.Context, j *job.Job) error {
	if t.repo.Held == nil || j.UID != 0 || !system.Digest.MatchString(j.ID) || !system.Digest.MatchString(j.Point) || j.Attempt != 1 {
		return refuse.Denied
	}
	r, err := accountSource(t.repo, j.Target)
	if err != nil {
		return err
	}
	if err = r.Vacant(); err != nil {
		return err
	}
	if err = t.checkConditions(*j); err != nil {
		return err
	}
	points, err := r.Snapshots(ctx)
	if err != nil {
		return err
	}
	pt, ok := storage.FindPoint(points, j.Point)
	if !ok || !fullPackage(r, pt) {
		return refuse.Missing
	}
	dest, err := r.StageAccount(ctx, pt, j.ID)
	if err != nil {
		return err
	}
	// A failed handoff can leave work in cPanel's own queue. Keep that
	// private package for inspection rather than racing the transfer.
	uncertain := false
	defer func() {
		if !uncertain {
			os.RemoveAll(filepath.Dir(dest))
		}
	}()
	if err = t.beforeHooks(ctx, j); err != nil {
		return err
	}
	lock, err := system.Acquire("restorepkg.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = r.Vacant(); err != nil {
		return err
	}
	if err = t.checkConditions(*j); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	j.Stage = "applyAccount"
	if err = t.checkpoint(*j); err != nil {
		return err
	}
	if err = r.Vacant(); err != nil {
		return err
	}
	if err = t.checkConditions(*j); err != nil {
		return err
	}
	who, err := recovery.RestorePackage(ctx, r.Name, dest)
	if err != nil {
		uncertain = true
		return errors.Join(refuse.AccountUnconfirmed, err)
	}
	j.Result = system.ReviewDigest(who)
	return nil
}
