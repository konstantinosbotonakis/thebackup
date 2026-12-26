package service

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"thebackup/internal/files"
	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func (t *Tenant) fileAccess(uid uint32, s job.State) bool {
	return t.permits(uid, "original", s.OriginalRestore)
}

// A browser may reference a previously reviewed job. All target and
// snapshot fields come from the server's own job history.
func (t *Tenant) fileSource(s job.State, id string, uid uint32, undo bool, now time.Time) (job.Job, error) {
	if !system.Digest.MatchString(id) || !t.fileAccess(uid, s) {
		return job.Job{}, refuse.Denied
	}
	for _, j := range s.Jobs {
		if j.ID != id {
			continue
		}
		if !t.ownsJob(uid, j) && !(undo && uid == 0) {
			return job.Job{}, refuse.Denied
		}
		if undo {
			if j.Action != "applyFiles" || j.Finished.IsZero() || !now.Before(j.Finished.Add(files.UndoLifetime)) {
				break
			}
			if _, err := os.Stat(filepath.Join(t.repo.Work, "undo-"+id)); err != nil {
				break
			}
		} else {
			if j.Action != "previewFiles" || j.State != "Completed" || !now.Before(j.Finished.Add(job.Lifetime)) || !storage.HasPoint(s.Points, j.Point) {
				break
			}
			if _, err := os.Stat(filepath.Join(t.repo.Work, "plan-"+id)); err != nil {
				break
			}
		}
		return j, nil
	}
	return job.Job{}, refuse.Missing
}

func (t *Tenant) review(id string, uid uint32) (files.Review, error) {
	if _, err := t.fileSource(t.view(), id, uid, false, time.Now()); err != nil {
		return files.Review{}, err
	}
	f, err := os.Open(filepath.Join(t.repo.Work, "plan-"+id))
	if err != nil {
		return files.Review{}, refuse.Missing
	}
	defer f.Close()
	var p files.Plan
	if err = system.ReadJSON(f, &p); err != nil {
		return files.Review{}, err
	}
	return p.Review(), nil
}

func (t *Tenant) commitFiles(ctx context.Context, j job.Job) error {
	r := t.repo
	if !t.fileAccess(j.UID, t.view()) || !system.Digest.MatchString(j.Parent) || !system.Digest.MatchString(j.ID) {
		return refuse.Denied
	}
	if j.Action == "undoFiles" {
		if j.Result != files.UndoPrefix+j.Parent {
			return refuse.Invalid
		}
		path := filepath.Join(r.Work, "undo-"+j.Parent)
		manifest, err := os.Open(path)
		if err != nil {
			return refuse.Missing
		}
		defer manifest.Close()
		if err = files.Worker(ctx, r, j, manifest, nil, nil); err != nil {
			return err
		}
		return os.Remove(path)
	}
	if j.Result != files.UndoPrefix+j.ID {
		return refuse.Invalid
	}
	pts, err := r.Snapshots(ctx)
	if err != nil {
		return err
	}
	if !storage.HasPoint(pts, j.Point) {
		return refuse.Missing
	}
	data := filepath.Join(r.Work, "payload-"+j.Parent)
	src, err := os.Open(data)
	if err != nil {
		return refuse.Missing
	}
	defer src.Close()
	preview := filepath.Join(r.Work, "plan-"+j.Parent)
	manifest, err := os.Open(preview)
	if err != nil {
		return refuse.Missing
	}
	defer manifest.Close()
	// Persist the rollback manifest before the child can exchange any file.
	if err = os.Rename(preview, filepath.Join(r.Work, "undo-"+j.ID)); err != nil {
		return err
	}
	defer os.Remove(data)
	now := time.Now()
	if err = os.Chtimes(filepath.Join(r.Work, "undo-"+j.ID), now, now); err != nil {
		return err
	}
	dir, err := os.Open(r.Work)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err = dir.Sync(); err != nil {
		return err
	}
	if j.Grant != "" && !t.liveGrant(j) {
		return refuse.Denied
	}
	if err = files.Worker(ctx, r, j, manifest, src, nil); err != nil {
		return err
	}
	var plan files.Plan
	if _, err = manifest.Seek(0, io.SeekStart); err == nil {
		err = system.ReadJSON(manifest, &plan)
	}
	if err == nil {
		err = files.OpenToWeb(ctx, r.Account, plan)
	}
	if err != nil {
		log.Printf("%s: the web server may not read the folders of job %s: %v", r.Name, j.ID, err)
		return files.WebClosed
	}
	if j.Totals != nil && j.Totals.Skipped > 0 {
		return system.Omitted
	}
	return nil
}
