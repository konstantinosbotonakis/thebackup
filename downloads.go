package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func (r Repository) prepareArchive(ctx context.Context, j *Job, pt Point) error {
	tmp, err := os.CreateTemp(r.Work, "export-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	j.Result, err = r.archiveTo(ctx, pt, j.Format, j.Path == "homedir", tmp)
	if err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return os.Rename(tmp.Name(), filepath.Join(r.Work, "download-"+j.ID))
}

func (t *Tenant) download(id string, uid uint32, now time.Time) (*os.File, string, error) {
	if !digest.MatchString(id) {
		return nil, "", invalid
	}
	state := t.view()
	for _, j := range state.Jobs {
		if j.ID == id && (j.Action == "download" || j.Action == "downloadArchive" && (j.Target == "" || uid == 0) || j.Action == "downloadDatabase") && j.State == "Completed" && t.ownsJob(uid, j) && t.allowsExport(uid, state, j.Action, j.Path) && now.Before(j.Finished.Add(lifetime)) {
			f, err := os.Open(filepath.Join(t.repo.Work, "download-"+id))
			return f, j.Result, err
		}
	}
	return nil, "", missing
}

func (t *Tenant) expire(now time.Time) {
	files, err := os.ReadDir(t.repo.Work)
	if err != nil {
		log.Printf("download cleanup: %v", err)
		return
	}
	for _, f := range files {
		kind, id, ok := strings.Cut(f.Name(), "-")
		if !ok || !digest.MatchString(id) {
			continue
		}
		ttl := lifetime
		switch kind {
		case "routingundo":
			ttl = routeLifetime
		case "forwardundo":
			ttl = forwardUndoLifetime
		case "mailboxundo":
			ttl = mailboxUndoLifetime
		case "dbundo":
			ttl = dbUndoLifetime
		case "ftpundo":
			ttl = ftpUndoLifetime
		case "sslundo":
			ttl = sslUndoLifetime
		case "cronundo":
			ttl = cronUndoLifetime
		case "dnsundo":
			ttl = dnsUndoLifetime
		case "undo":
			ttl = undoLifetime
		case "plan", "payload", "download", "mailplan", "maildata":
		default:
			continue
		}
		state := t.view()
		if slices.ContainsFunc(state.Jobs, func(j Job) bool { return j.active() && (j.Parent == id || j.ID == id) }) {
			continue
		}
		info, err := f.Info()
		if err == nil && now.Sub(info.ModTime()) >= ttl {
			if err = os.Remove(filepath.Join(t.repo.Work, f.Name())); err != nil {
				log.Printf("download cleanup: %v", err)
			}
		}
	}
}
