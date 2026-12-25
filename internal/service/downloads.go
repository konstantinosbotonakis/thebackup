package service

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"thebackup/internal/cron"
	"thebackup/internal/database"
	"thebackup/internal/dns"
	"thebackup/internal/files"
	"thebackup/internal/ftp"
	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/refuse"
	"thebackup/internal/ssl"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func prepareArchive(ctx context.Context, r storage.Repository, j *job.Job, pt storage.Point) error {
	tmp, err := os.CreateTemp(r.Work, "export-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	j.Result, err = r.ArchiveTo(ctx, pt, j.Format, j.Path == "homedir", tmp)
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
	if !system.Digest.MatchString(id) {
		return nil, "", refuse.Invalid
	}
	state := t.view()
	for _, j := range state.Jobs {
		if j.ID == id && (j.Action == "download" || j.Action == "downloadArchive" && (j.Target == "" || uid == 0) || j.Action == "downloadDatabase") && j.State == "Completed" && t.ownsJob(uid, j) && t.allowsExport(uid, state, j.Action, j.Path) && now.Before(j.Finished.Add(job.Lifetime)) {
			f, err := os.Open(filepath.Join(t.repo.Work, "download-"+id))
			return f, j.Result, err
		}
	}
	return nil, "", refuse.Missing
}

func (t *Tenant) expire(now time.Time) {
	list, err := os.ReadDir(t.repo.Work)
	if err != nil {
		log.Printf("download cleanup: %v", err)
		return
	}
	for _, f := range list {
		kind, id, ok := strings.Cut(f.Name(), "-")
		if !ok || !system.Digest.MatchString(id) {
			continue
		}
		ttl := job.Lifetime
		switch kind {
		case "routingundo":
			ttl = mail.RouteLifetime
		case "forwardundo":
			ttl = mail.ForwardUndoLifetime
		case "mailboxundo":
			ttl = mail.MailboxUndoLifetime
		case "dbundo":
			ttl = database.UndoLifetime
		case "ftpundo":
			ttl = ftp.UndoLifetime
		case "sslundo":
			ttl = ssl.UndoLifetime
		case "cronundo":
			ttl = cron.UndoLifetime
		case "dnsundo":
			ttl = dns.UndoLifetime
		case "undo":
			ttl = files.UndoLifetime
		case "plan", "payload", "download", "mailplan", "maildata":
		default:
			continue
		}
		state := t.view()
		if slices.ContainsFunc(state.Jobs, func(j job.Job) bool { return j.Active() && (j.Parent == id || j.ID == id) }) {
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
