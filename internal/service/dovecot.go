package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"thebackup/internal/job"
	"thebackup/internal/mail"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

func (t *Tenant) restoreMail(ctx context.Context, j *job.Job) error {
	r := t.repo
	if !t.mailAccess(j.UID, t.view()) || !system.Digest.MatchString(j.Parent) || mail.Address(j.Path) == "" {
		return refuse.Denied
	}
	pts, err := r.Snapshots(ctx)
	if err != nil {
		return err
	}
	if !storage.HasPoint(pts, j.Point) {
		return refuse.Missing
	}
	f, err := os.Open(filepath.Join(r.Work, "maildata-"+j.Parent))
	if err != nil {
		return refuse.Missing
	}
	defer f.Close()
	dir, err := os.MkdirTemp("", "thebackup-mail-")
	if err != nil {
		return err
	}
	defer mail.DiscardTree(dir)
	format, err := mail.StageMail(ctx, r, f, j.Path, dir)
	if err != nil {
		return err
	}
	dir = filepath.Join(dir, "source")
	source, err := mail.InspectMail(ctx, r, dir, format, j.Folder, j.Merge || j.MessageKey != "")
	if err != nil {
		return err
	}
	if j.MessageKey != "" {
		source, err = source.SelectMessage(j.MessageKey)
		if err != nil {
			return err
		}
	}
	if source.Count == 0 {
		return refuse.Missing
	}
	parent, sep, err := mail.Destination(ctx, r, *j)
	if err != nil {
		return err
	}
	if j.Grant != "" && !t.liveGrant(*j) {
		return refuse.Denied
	}
	if j.Merge {
		if j.Target != mail.Address(j.Path) {
			return refuse.Denied
		}
		return mail.MergeMail(ctx, j, source, dir, format, parent, sep)
	}
	j.Result = parent
	j.Messages = source.Count
	exists, err := mail.CheckImported(ctx, j.Target, parent, sep, source)
	if err != nil {
		return err
	}
	if exists {
		j.Reused = true
		return nil
	}
	// Claim a fresh parent before importing. A concurrent change is
	// never a reason to append another copy to an unverified folder.
	if err = mail.Command(ctx, mail.Doveadm, "mailbox", "create", "-u", j.Target, "-s", parent).Run(); err != nil {
		return errors.New("could not create the recovery folder")
	}
	args := []string{"import", "-u", j.Target, "-s", "-p", "mailbox_list_layout=" + mail.LayoutFor(format), format + ":" + dir, parent}
	if j.Folder == "" {
		args = append(args, "ALL")
	} else {
		args = append(args, source.Only(j.Folder)...)
		if j.MessageKey != "" {
			args = append(args, "UID", source.Messages[0].UID)
		}
	}
	if err = mail.Command(ctx, mail.Doveadm, args...).Run(); err != nil {
		return errors.New("Dovecot import failed")
	}
	ok, err := mail.CheckImported(ctx, j.Target, parent, sep, source)
	if err != nil || !ok {
		return errors.New("could not verify imported messages")
	}
	return nil
}
