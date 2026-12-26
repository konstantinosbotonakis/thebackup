package service

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// historyPlace names one earlier generation of an account and its copy.
type historyPlace struct{ HistoryID, Target, Approval string }

// readHistory opens a pinned generation without selecting it for ordinary
// account work. The live identity is checked again after read.
func (s *Service) readHistory(ctx context.Context, name string, q historyPlace, read func(storage.Repository, []storage.Point) error) error {
	t := s.registry()[name]
	if t == nil || t.repo.Directory != "" || !system.Digest.MatchString(q.HistoryID) || !system.Digest.MatchString(q.Approval) {
		return refuse.Denied
	}
	if !t.startRead() {
		return refuse.Busy
	}
	defer func() { <-t.browsing }()
	select {
	case s.reads <- struct{}{}:
		defer func() { <-s.reads }()
	default:
		return refuse.Busy
	}
	current := func() bool {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.retired || t.managing || t.orphanID == q.HistoryID || s.registry()[name] != t {
			return false
		}
		v, err := historySummary(t.storageRepo().Account, t.state)
		return err == nil && v.Revision == q.Approval
	}
	if !current() {
		return refuse.AccountChanged
	}
	generations := t.storageRepo().Generations()
	i := slices.IndexFunc(generations, func(a account.Account) bool { return a.ID == q.HistoryID })
	if i < 0 {
		return refuse.Missing
	}
	r, err := storage.For(generations[i])
	if err != nil {
		return refuse.StorageUnknown
	}
	r.HistoryOnly = true
	if q.Target != "" {
		if r, err = r.NamedCopy(q.Target); err != nil {
			return err
		}
	}
	if r.ExpectedID() == "" || system.Private(r.Key, false) != nil {
		return refuse.StorageUnknown
	}
	if err = r.VerifyIdentity(ctx); err != nil {
		return err
	}
	points, err := r.ReadPoints(ctx, true)
	if err != nil {
		return err
	}
	if err = read(r, points); err != nil {
		return err
	}
	if !current() {
		return refuse.AccountChanged
	}
	return nil
}

func (s *Service) pointsOf(ctx context.Context, name string, q historyPlace) ([]storage.Point, error) {
	var found []storage.Point
	err := s.readHistory(ctx, name, q, func(_ storage.Repository, points []storage.Point) error {
		found = points
		return nil
	})
	if err != nil {
		return nil, err
	}
	return found, nil
}

func historyExport(ctx context.Context, r storage.Repository, point storage.Point, path string) (*os.File, string, error) {
	if !r.HistoryOnly {
		return nil, "", refuse.Denied
	}
	f, err := os.CreateTemp(r.Work, "export-")
	if err != nil {
		return nil, "", err
	}
	defer os.Remove(f.Name())
	var name string
	if path == "" {
		format := plan.GzipTar
		if point.Archive != nil {
			format = point.Archive.Format
		}
		name, err = r.ArchiveTo(ctx, point, format, false, f)
	} else {
		var node storage.Node
		node, err = r.Export(ctx, point.ID, path, f)
		name = filepath.Base(path)
		if node.Type == "dir" {
			name += ".tar"
		}
	}
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		f.Close()
		return nil, "", err
	}
	return f, name, nil
}

func (s *Service) showHistories(_ context.Context, c *call, _ noInput) (Result, error) {
	t := s.registry()[c.account]
	if t == nil || t.repo.Directory != "" {
		return Result{}, refuse.Denied
	}
	a, state := t.storageRepo().Account, t.view()
	v, err := historySummary(a, state)
	if err != nil {
		return Result{}, err
	}
	if err = v.ReadDestinations(); err != nil {
		return Result{}, err
	}
	if rules, e := s.orphans.snapshot(); e == nil {
		for i, entry := range v.Entries {
			src, err := disconnected(a, state, v, entry.ID)
			v.Entries[i].CanExpire = err == nil && (!v.Missing || a.Vacant() == nil && src.account.Vacant() == nil)
			if r, ok := rules[entry.ID]; ok && r.Account == v.Name {
				v.Entries[i].Orphan = &r.OrphanStatus
			}
		}
	}
	return Result{Histories: &v}, nil
}

func (s *Service) separateHistory(ctx context.Context, c *call, in historySwitch) (Result, error) {
	t := s.registry()[c.account]
	if t == nil || t.repo.Directory != "" {
		return Result{}, refuse.Denied
	}
	return Result{}, s.switchHistory(ctx, t, in, true)
}

type historyChoose struct{ ID, Confirmation, Approval string }

func (s *Service) selectHistory(ctx context.Context, c *call, in historyChoose) (Result, error) {
	t := s.registry()[c.account]
	if t == nil || t.repo.Directory != "" {
		return Result{}, refuse.Denied
	}
	return Result{}, s.switchHistory(ctx, t, historySwitch{ID: in.ID, Confirmation: in.Confirmation, Approval: in.Approval}, false)
}

func (s *Service) showHistoryPoints(ctx context.Context, c *call, in historyPlace) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	points, err := s.pointsOf(ctx, c.account, in)
	return Result{HistoryPoints: points}, err
}

type historyFile struct{ HistoryID, Target, Approval, ID, Path string }

func (in historyFile) place() historyPlace {
	return historyPlace{HistoryID: in.HistoryID, Target: in.Target, Approval: in.Approval}
}

func (s *Service) browseHistory(ctx context.Context, c *call, in historyFile) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var res Result
	err := s.readHistory(ctx, c.account, in.place(), func(r storage.Repository, points []storage.Point) error {
		point, ok := storage.FindPoint(points, in.ID)
		if !ok {
			return refuse.Missing
		}
		node, entries, err := r.Browse(ctx, point.ID, in.Path)
		if err == nil && node.Type != "dir" {
			err = refuse.Invalid
		}
		res.Entries = entries
		return err
	})
	return res, err
}

// downloadHistory builds the file first, so that an error has a status.
func (s *Service) downloadHistory(ctx context.Context, c *call, in historyFile) (*os.File, string, error) {
	if c.uid != 0 || s.registry()[c.account] == nil {
		return nil, "", noEntry
	}
	var file *os.File
	var name string
	err := s.readHistory(ctx, c.account, in.place(), func(r storage.Repository, points []storage.Point) error {
		point, ok := storage.FindPoint(points, in.ID)
		if !ok {
			return refuse.Missing
		}
		if in.Path != "" && !system.ExactPath(in.Path) {
			return refuse.Invalid
		}
		var err error
		file, name, err = historyExport(ctx, r, point, in.Path)
		return err
	})
	if err != nil {
		if file != nil {
			file.Close()
		}
		log.Printf("download from the history of %s: %v", c.account, err)
		return nil, "", noDownload
	}
	return file, name, nil
}
