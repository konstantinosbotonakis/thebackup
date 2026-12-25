package service

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// Read a pinned generation without selecting it for ordinary account work.
// Recheck the live identity after expensive reads, including before export.
func (s *Service) historyRead(ctx context.Context, t *Tenant, q Request, uid uint32) (Result, *os.File, string, error) {
	var res Result
	if uid != 0 || t == nil || t.repo.Directory != "" || !system.Digest.MatchString(q.HistoryID) || !system.Digest.MatchString(q.Approval) {
		return res, nil, "", refuse.Denied
	}
	if !t.beginRead(ctx, q.Action) {
		return res, nil, "", refuse.Busy
	}
	defer func() { <-t.browsing }()
	select {
	case s.reads <- struct{}{}:
		defer func() { <-s.reads }()
	default:
		return res, nil, "", refuse.Busy
	}
	current := func() bool {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.retired || t.managing || t.orphanID == q.HistoryID || s.registry()[q.Account] != t {
			return false
		}
		v, err := historySummary(t.storageRepo().Account, t.state)
		return err == nil && v.Revision == q.Approval
	}
	if !current() {
		return res, nil, "", refuse.AccountChanged
	}
	var selected account.Account
	for _, a := range t.storageRepo().Generations() {
		if a.ID == q.HistoryID {
			selected = a
			break
		}
	}
	if selected.ID == "" {
		return res, nil, "", refuse.Missing
	}
	r, err := storage.For(selected)
	if err != nil {
		return res, nil, "", refuse.StorageUnknown
	}
	r.HistoryOnly = true
	if q.Target != "" {
		r, err = r.NamedCopy(q.Target)
		if err != nil {
			return res, nil, "", err
		}
	}
	if r.ExpectedID() == "" || system.Private(r.Key, false) != nil {
		return res, nil, "", refuse.StorageUnknown
	}
	if err = r.VerifyIdentity(ctx); err != nil {
		return res, nil, "", err
	}
	points, err := r.ReadPoints(ctx, true)
	if err != nil {
		return res, nil, "", err
	}
	if q.Action == "historyPoints" {
		if !current() {
			return res, nil, "", refuse.AccountChanged
		}
		res.HistoryPoints = points
		return res, nil, "", nil
	}
	point, ok := storage.FindPoint(points, q.ID)
	if !ok {
		return res, nil, "", refuse.Missing
	}
	if q.Action == "historyBrowse" {
		node, entries, err := r.Browse(ctx, point.ID, q.Path)
		if err != nil {
			return res, nil, "", err
		}
		if node.Type != "dir" {
			return res, nil, "", refuse.Invalid
		}
		if !current() {
			return res, nil, "", refuse.AccountChanged
		}
		res.Entries = entries
		return res, nil, "", nil
	}
	if q.Action != "historyDownload" || q.Path != "" && !system.ValidPath(q.Path) {
		return res, nil, "", refuse.Invalid
	}
	file, name, err := historyExport(ctx, r, point, q.Path)
	if err != nil {
		return res, nil, "", err
	}
	if !current() {
		file.Close()
		return res, nil, "", refuse.AccountChanged
	}
	return res, file, name, nil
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

func (s *Service) historyAction(ctx context.Context, q Request, uid uint32) (Result, error) {
	var res Result
	if uid != 0 {
		return res, refuse.Denied
	}
	t := s.registry()[q.Account]
	if t == nil || t.repo.Directory != "" {
		return res, refuse.Denied
	}
	switch q.Action {
	case "histories":
		a, state := t.storageRepo().Account, t.view()
		v, err := historySummary(a, state)
		if err != nil {
			return res, err
		}
		if err = v.ReadDestinations(); err != nil {
			return res, err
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
		res.Histories = &v
		return res, nil
	case "separateHistory", "selectHistory":
		return res, s.switchHistory(ctx, t, q)
	case "historyPoints", "historyBrowse":
		read, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		result, _, _, err := s.historyRead(read, t, q, uid)
		return result, err
	}
	return res, refuse.Invalid
}
