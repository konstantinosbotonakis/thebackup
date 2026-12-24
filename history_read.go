package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"time"
)

// Read a pinned generation without selecting it for ordinary account work.
// Recheck the live identity after expensive reads, including before export.
func (s *Service) historyRead(ctx context.Context, t *Tenant, q Request, uid uint32) (Result, *os.File, string, error) {
	var res Result
	if uid != 0 || t == nil || t.repo.Directory != "" || !digest.MatchString(q.HistoryID) || !digest.MatchString(q.Approval) {
		return res, nil, "", denied
	}
	if !t.beginRead(ctx, q.Action) {
		return res, nil, "", busy
	}
	defer func() { <-t.browsing }()
	select {
	case s.reads <- struct{}{}:
		defer func() { <-s.reads }()
	default:
		return res, nil, "", busy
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
		return res, nil, "", accountChanged
	}
	var selected Account
	for _, a := range t.storageRepo().generations() {
		if a.ID == q.HistoryID {
			selected = a
			break
		}
	}
	if selected.ID == "" {
		return res, nil, "", missing
	}
	r, err := repository(selected)
	if err != nil {
		return res, nil, "", storageUnknown
	}
	r.historyOnly = true
	if q.Target != "" {
		r, err = r.namedCopy(q.Target)
		if err != nil {
			return res, nil, "", err
		}
	}
	if r.expectedID() == "" || private(r.Key, false) != nil {
		return res, nil, "", storageUnknown
	}
	if err = r.verifyIdentity(ctx); err != nil {
		return res, nil, "", err
	}
	points, err := r.readPoints(ctx, true)
	if err != nil {
		return res, nil, "", err
	}
	if q.Action == "historyPoints" {
		if !current() {
			return res, nil, "", accountChanged
		}
		res.HistoryPoints = points
		return res, nil, "", nil
	}
	point, ok := findPoint(points, q.ID)
	if !ok {
		return res, nil, "", missing
	}
	if q.Action == "historyBrowse" {
		node, entries, err := r.browse(ctx, point.ID, q.Path)
		if err != nil {
			return res, nil, "", err
		}
		if node.Type != "dir" {
			return res, nil, "", invalid
		}
		if !current() {
			return res, nil, "", accountChanged
		}
		res.Entries = entries
		return res, nil, "", nil
	}
	if q.Action != "historyDownload" || q.Path != "" && !validPath(q.Path) {
		return res, nil, "", invalid
	}
	file, name, err := r.historyExport(ctx, point, q.Path)
	if err != nil {
		return res, nil, "", err
	}
	if !current() {
		file.Close()
		return res, nil, "", accountChanged
	}
	return res, file, name, nil
}

func (r Repository) historyExport(ctx context.Context, point Point, path string) (*os.File, string, error) {
	if !r.historyOnly {
		return nil, "", denied
	}
	f, err := os.CreateTemp(r.Work, "export-")
	if err != nil {
		return nil, "", err
	}
	defer os.Remove(f.Name())
	var name string
	if path == "" {
		format := gzipTar
		if point.Archive != nil {
			format = point.Archive.Format
		}
		name, err = r.archiveTo(ctx, point, format, false, f)
	} else {
		var node Node
		node, err = r.export(ctx, point.ID, path, f)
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
		return res, denied
	}
	t := s.registry()[q.Account]
	if t == nil || t.repo.Directory != "" {
		return res, denied
	}
	switch q.Action {
	case "histories":
		a, state := t.storageRepo().Account, t.view()
		v, err := historySummary(a, state)
		if err != nil {
			return res, err
		}
		if err = v.destinations(); err != nil {
			return res, err
		}
		if rules, e := s.orphans.snapshot(); e == nil {
			for i, entry := range v.Entries {
				src, err := disconnected(a, state, v, entry.ID)
				v.Entries[i].CanExpire = err == nil && (!v.Missing || a.vacant() == nil && src.account.vacant() == nil)
				if r, ok := rules[entry.ID]; ok && r.Account == v.Name {
					v.Entries[i].Orphan = &r.orphanStatus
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
	return res, invalid
}
