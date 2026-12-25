package service

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"thebackup/internal/mail"
	"thebackup/internal/refuse"
)

// Keep only the newest page of matching headers. Do not write subjects,
// senders or search terms to the job history or to the application log.
func add(p *mail.MessagePage, row mail.DoveMessage, q messageSearch, sep string) error {
	uid, e := strconv.ParseUint(row.UID, 10, 32)
	size, err := strconv.ParseInt(row.Size, 10, 64)
	if e != nil || uid == 0 || err != nil || size < 0 || row.GUID == "" {
		return refuse.Invalid
	}
	if row.Mailbox != q.Folder {
		return nil
	}
	if q.Cursor != 0 && uint32(uid) >= q.Cursor {
		return nil
	}
	h := mail.MessageHeader{UID: uint32(uid), Subject: mail.ReadableHeader(row.SubjectText, row.Subject), From: mail.ReadableHeader(row.FromText, row.From), Bytes: size}
	if q.Search != "" && !strings.Contains(strings.ToLower(h.Subject+" "+h.From), q.Search) {
		return nil
	}
	if received, err := strconv.ParseInt(row.Received, 10, 64); err == nil && received > 0 && received < 253402300800 {
		h.Received = received
	}
	h.Key = (mail.Message{Folder: row.Mailbox, UID: row.UID, Key: row.Signature(row.Mailbox, sep)}).Selector()
	// Dovecot normally streams by ascending UID. Retain the newest 50
	// even on backends that return a different order.
	index, _ := slices.BinarySearchFunc(p.Messages, h.UID, func(m mail.MessageHeader, u uint32) int { return int(u) - int(m.UID) })
	p.Messages = slices.Insert(p.Messages, index, h)
	if len(p.Messages) > 50 {
		p.Messages = p.Messages[:50]
		p.Next = p.Messages[49].UID
	}
	return nil
}

func (t *Tenant) mailMessages(ctx context.Context, q messageSearch, uid uint32) (mail.MessagePage, error) {
	var page mail.MessagePage
	if !mail.SafeFolder(q.Folder) || len(q.Search) > 256 {
		return page, refuse.Invalid
	}
	j, err := t.mailSource(t.view(), q.ID, uid, time.Now())
	if err != nil {
		return page, err
	}
	f, err := os.Open(filepath.Join(t.repo.Work, "maildata-"+q.ID))
	if err != nil {
		return page, refuse.Missing
	}
	defer f.Close()
	dir, err := os.MkdirTemp("", "thebackup-mail-")
	if err != nil {
		return page, err
	}
	defer mail.DiscardTree(dir)
	format, err := mail.StageMail(ctx, t.repo, f, j.Path, dir, q.Folder)
	if err != nil {
		return page, err
	}
	cmd, sep, err := mail.FetchMail(ctx, t.repo, filepath.Join(dir, "source"), format, q.Folder, "mailbox uid guid size.virtual date.received.unixtime hdr.subject hdr.from hdr.subject.utf8 hdr.from.utf8")
	if err != nil {
		return page, err
	}
	q.Search = strings.ToLower(strings.TrimSpace(q.Search))
	if err = mail.EachMessage(cmd, func(row mail.DoveMessage) error { return add(&page, row, q, sep) }); err != nil {
		return mail.MessagePage{}, err
	}
	if t.storageRepo().Role(uid) == "" || !t.mailAccess(uid, t.view()) {
		return mail.MessagePage{}, refuse.Denied
	}
	return page, nil
}
