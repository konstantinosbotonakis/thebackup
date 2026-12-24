package main

import (
	"context"
	"mime"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type messageHeader struct {
	Key, Subject, From string
	Received           int64
	Bytes              int64
	uid                uint32
}
type messagePage struct {
	Messages []messageHeader
	Next     uint32
}

func cleanHeader(value string) string {
	decoded, err := new(mime.WordDecoder).DecodeHeader(value)
	if err == nil {
		value = decoded
	}
	var b strings.Builder
	for _, c := range value {
		if b.Len() >= 512 {
			break
		}
		if unicode.IsControl(c) || unicode.Is(unicode.Cf, c) {
			c = ' '
		}
		b.WriteRune(c)
	}
	return strings.TrimSpace(b.String())
}

func (m mailIndex) selectMessage(key string) (mailIndex, error) {
	for _, msg := range m.messages {
		if msg.selector() == key {
			return mailIndex{count: 1, messages: []mailMessage{msg}, signatures: map[[32]byte]int{msg.key: 1}}, nil
		}
	}
	return mailIndex{}, missing
}

// Keep only the newest page of matching headers. Do not write subjects,
// senders or search terms to the job history or to the application log.
func (p *messagePage) add(row doveMessage, q Request, sep string) error {
	uid, e := strconv.ParseUint(row.UID, 10, 32)
	size, err := strconv.ParseInt(row.Size, 10, 64)
	if e != nil || uid == 0 || err != nil || size < 0 || row.GUID == "" || row.Mailbox != q.Folder {
		return invalid
	}
	if q.Cursor != 0 && uint32(uid) >= q.Cursor {
		return nil
	}
	h := messageHeader{uid: uint32(uid), Subject: cleanHeader(row.Subject), From: cleanHeader(row.From), Bytes: size}
	if q.Search != "" && !strings.Contains(strings.ToLower(h.Subject+" "+h.From), q.Search) {
		return nil
	}
	if received, err := strconv.ParseInt(row.Received, 10, 64); err == nil && received > 0 && received < 253402300800 {
		h.Received = received
	}
	h.Key = (mailMessage{row.Mailbox, row.UID, row.signature(row.Mailbox, sep)}).selector()
	// Dovecot normally streams by ascending UID. Retain the newest 50
	// even on backends that return a different order.
	index, _ := slices.BinarySearchFunc(p.Messages, h.uid, func(m messageHeader, u uint32) int { return int(u) - int(m.uid) })
	p.Messages = slices.Insert(p.Messages, index, h)
	if len(p.Messages) > 50 {
		p.Messages = p.Messages[:50]
		p.Next = p.Messages[49].uid
	}
	return nil
}

func (t *Tenant) mailMessages(ctx context.Context, q Request, uid uint32) (messagePage, error) {
	var page messagePage
	if !safeFolder(q.Folder) || len(q.Search) > 256 {
		return page, invalid
	}
	j, err := t.mailSource(t.view(), q.ID, uid, time.Now())
	if err != nil {
		return page, err
	}
	f, err := os.Open(filepath.Join(t.repo.Work, "maildata-"+q.ID))
	if err != nil {
		return page, missing
	}
	defer f.Close()
	dir, err := os.MkdirTemp("", "thebackup-mail-")
	if err != nil {
		return page, err
	}
	defer os.RemoveAll(dir)
	format, err := t.repo.stageMail(ctx, f, j.Path, dir)
	if err != nil {
		return page, err
	}
	cmd, sep, err := t.repo.fetchMail(ctx, filepath.Join(dir, "source"), format, q.Folder, "mailbox uid guid size.virtual date.received.unixtime hdr.subject hdr.from")
	if err != nil {
		return page, err
	}
	q.Search = strings.ToLower(strings.TrimSpace(q.Search))
	if err = eachMessage(cmd, func(row doveMessage) error { return page.add(row, q, sep) }); err != nil {
		return messagePage{}, err
	}
	if t.storageRepo().role(uid) == "" || !t.mailAccess(uid, t.view()) {
		return messagePage{}, denied
	}
	return page, nil
}
