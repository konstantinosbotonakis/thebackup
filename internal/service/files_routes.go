package service

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"thebackup/internal/database"
	"thebackup/internal/files"
	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

type pointInput struct{ ID string }
type jobInput struct{ ID string }
type pathInput struct{ ID, Path string }

func (s *Service) browse(ctx context.Context, c *call, in pathInput) (Result, error) {
	t := c.tenant
	if _, ok := storage.FindPoint(t.visiblePoints(c.uid, t.view()), in.ID); !ok || !storage.AllowedPath(c.uid, "browse", in.Path) {
		return Result{}, refuse.Invalid
	}
	_, nodes, err := t.repo.Browse(ctx, in.ID, in.Path)
	return Result{Entries: nodes}, err
}

type comparison struct{ ID, Before string }

func (s *Service) compare(ctx context.Context, c *call, in comparison) (Result, error) {
	t := c.tenant
	points := t.visiblePoints(c.uid, t.view())
	point, found := storage.FindPoint(points, in.ID)
	previous, known := storage.FindPoint(points, in.Before)
	if !found || !known || !point.Comparable(previous) {
		return Result{}, refuse.Invalid
	}
	changes, err := t.repo.Compare(ctx, in.Before, in.ID)
	return Result{Changes: changes}, err
}

var exportLimit = refuse.New(http.StatusConflict, "three downloads or previews are queued or ready. Cancel a waiting job or let an export expire")
var rateLimit = refuse.New(http.StatusConflict, "on-demand backups are limited to one per hour")

// exportFiles names the file that keeps the result of each export.
var exportFiles = map[string]string{"download": "download", "downloadArchive": "download", "downloadDatabase": "download", "prepareMail": "maildata", "previewFiles": "payload"}

// roomForExport limits the exports of one account that take space.
func (t *Tenant) roomForExport(s *job.State, now time.Time) error {
	count := 0
	for _, j := range s.Jobs {
		file, export := exportFiles[j.Action]
		if !export {
			continue
		}
		if j.Active() {
			count++
		} else if j.State == "Completed" && now.Sub(j.Finished) < job.Lifetime {
			_, err := os.Stat(filepath.Join(t.repo.Work, file+"-"+j.ID))
			// A download that cannot be checked still counts.
			if err == nil || file == "download" && !errors.Is(err, os.ErrNotExist) {
				count++
			}
		}
	}
	if count >= 3 {
		return exportLimit
	}
	return nil
}

func (t *Tenant) allowsExport(uid uint32, s job.State, action, p string) bool {
	switch action {
	case "downloadArchive":
		return uid == 0 && p == "" || p == "homedir" && t.permits(uid, "download", true)
	case "prepareMail":
		return t.mailAccess(uid, s) && mail.Address(p) != ""
	case "previewFiles":
		return t.fileAccess(uid, s) && system.ExactPath(p) && system.HomePath(p) && !files.ManagedMailPath(strings.TrimPrefix(p, "homedir/"))
	case "restoreDatabase", "downloadDatabase":
		return t.databasePermission(uid, s, database.DumpEngine(p), action == "downloadDatabase")
	}
	return !(action == "copy" && t.repo.Directory != "") && storage.AllowedPath(uid, action, p) && (uid == 0 || t.permits(uid, action, true))
}

// allowed checks an export of one path. It is the same for every kind.
func (c *call) allowed(s *job.State, path string, now time.Time) error {
	if _, export := exportFiles[c.action]; export {
		if err := c.tenant.roomForExport(s, now); err != nil {
			return err
		}
	}
	if !c.tenant.allowsExport(c.uid, *s, c.action, path) {
		return refuse.Denied
	}
	return nil
}

type exportInput struct {
	ID, Path    string
	PrepareSwap bool // Only a database can be replaced in place.
}

// export copies or downloads one path of a backup, or prepares its restore.
func (s *Service) export(_ context.Context, c *call, in exportInput) (Result, error) {
	return s.done(c, c.queue(in, job.Job{Point: in.ID, Path: in.Path}, func(state *job.State, _ *job.Job, now time.Time) error {
		if in.PrepareSwap {
			return refuse.Denied
		}
		if err := c.allowed(state, in.Path, now); err != nil {
			return err
		}
		if !storage.HasPoint(state.Points, in.ID) {
			return refuse.Invalid
		}
		return nil
	}))
}

type archiveInput struct {
	ID, Path, Target, LockSet, Approval string
	Format                              plan.ArchiveFormat
}

func (s *Service) downloadArchive(ctx context.Context, c *call, in archiveInput) (Result, error) {
	if in.LockSet != "" {
		if err := s.lockedArchive(ctx, c, in); err != nil {
			return Result{}, err
		}
	}
	return s.done(c, c.queueArchive(in))
}

// lockedArchive looks up a protected version that the ordinary list no longer has.
func (s *Service) lockedArchive(ctx context.Context, c *call, in archiveInput) error {
	if c.uid != 0 || !system.Digest.MatchString(in.LockSet) || !system.Digest.MatchString(in.ID) {
		return refuse.Denied
	}
	report, err := s.lockedSet(ctx, c.tenant, lockQuery{Target: in.Target, Approval: in.Approval, ID: in.LockSet})
	if err != nil {
		return err
	}
	if p, ok := storage.FindPoint(report.Set.Points, in.ID); !ok || in.Path == "homedir" && !p.HasFiles() {
		return refuse.Missing
	}
	return nil
}

func (c *call) queueArchive(in archiveInput) error {
	j := job.Job{Point: in.ID, Path: in.Path, Format: in.Format, Target: in.Target, LockSet: in.LockSet}
	return c.queue(in, j, func(state *job.State, _ *job.Job, now time.Time) error {
		if in.Format == "" || !in.Format.Valid() {
			return refuse.Invalid
		}
		if err := c.allowed(state, in.Path, now); err != nil {
			return err
		}
		if in.LockSet != "" && (c.uid != 0 || !system.Digest.MatchString(in.LockSet) || !system.Digest.MatchString(in.ID)) || in.Target != "" && c.uid != 0 {
			return refuse.Denied
		}
		if in.Target != "" {
			if !system.Digest.MatchString(in.ID) {
				return refuse.Invalid
			}
			if _, err := c.tenant.storageRepo().NamedCopy(in.Target); err != nil {
				return err
			}
		}
		if in.Target != "" || in.LockSet != "" {
			return nil
		}
		if p, ok := storage.FindPoint(state.Points, in.ID); !ok || in.Path == "homedir" && !p.HasFiles() {
			return refuse.Invalid
		}
		return nil
	})
}

func (s *Service) reviewFiles(_ context.Context, c *call, in jobInput) (Result, error) {
	review, err := c.tenant.review(in.ID, c.uid)
	return Result{Review: &review}, err
}

type filesChoice struct {
	ID        string
	Overwrite bool
}

// applyFiles puts reviewed files back into the home folder.
func (s *Service) applyFiles(_ context.Context, c *call, in filesChoice) (Result, error) {
	return s.done(c, c.queue(in, job.Job{Overwrite: in.Overwrite}, func(state *job.State, j *job.Job, now time.Time) error {
		source, err := c.tenant.fileSource(*state, in.ID, c.uid, false, now)
		if err != nil {
			return err
		}
		if n := source.Totals; n == nil || n.Create+n.Folders == 0 && (!in.Overwrite || n.Replace == 0) {
			return refuse.Invalid
		}
		follows(j, source)
		j.Result = files.UndoPrefix + j.ID
		return nil
	}))
}

func (s *Service) undoFiles(_ context.Context, c *call, in jobInput) (Result, error) {
	return s.done(c, c.queue(in, job.Job{}, func(state *job.State, j *job.Job, now time.Time) error {
		source, err := c.tenant.fileSource(*state, in.ID, c.uid, true, now)
		if err != nil {
			return err
		}
		follows(j, source)
		j.Overwrite, j.Result = source.Overwrite, source.Result
		return nil
	}))
}

// fetch hands over a finished download, also after its account was put on hold.
func (s *Service) fetch(_ context.Context, c *call, in jobInput) (*os.File, string, error) {
	t := s.registry()[c.account]
	if t == nil || t.storageRepo().Role(c.uid) == "" {
		return nil, "", noEntry
	}
	c.tenant, c.grant = t, t.grantStamp(c.uid)
	file, name, err := t.download(in.ID, c.uid, c.now())
	if err != nil {
		return nil, "", noDownload
	}
	return file, name, nil
}

// lockedSet reads the protected versions of one repository.
type lockQuery struct{ Target, Approval, ID string }

func (s *Service) lockedSet(ctx context.Context, t *Tenant, in lockQuery) (*storage.LockReport, error) {
	res, err := s.storageAction(ctx, Request{Action: "lockedSets", Account: t.repo.Name, Target: in.Target, Approval: in.Approval, ID: in.ID}, 0)
	return res.Protected, err
}
