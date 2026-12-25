package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode"
)

const doveadm = "/usr/bin/doveadm"

var mailConflict = errors.New("mail recovery folder already contains different messages")

type mailMessage struct {
	folder, uid string
	key         [32]byte
}
type mailIndex struct {
	messages   []mailMessage
	count      int
	byFolder   map[string]mailFolder
	signatures map[[32]byte]int
}

func (m mailIndex) folders() []mailFolder {
	var list []mailFolder
	for _, name := range slices.Sorted(maps.Keys(m.byFolder)) {
		list = append(list, m.byFolder[name])
	}
	return list
}

func safeFolder(name string) bool {
	return validPath(name) && len(name) <= 1024 && !strings.HasPrefix(name, "-") && !strings.ContainsAny(name, "*%?\\") && strings.IndexFunc(name, unicode.IsControl) < 0
}

type doveMessage struct {
	Mailbox, GUID, UID, Flags string
	Size                      string `json:"size.virtual"`
	Received                  string `json:"date.received.unixtime"`
	Subject                   string `json:"hdr.subject"`
	From                      string `json:"hdr.from"`
}

const maxMessageRow = 4 << 20

func eachMessage(cmd *exec.Cmd, visit func(doveMessage) error) error {
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return errors.New("could not run Dovecot")
	}
	// Senders choose the headers. Limit what one message can make us hold.
	rows := &io.LimitedReader{R: pipe, N: maxMessageRow}
	d := json.NewDecoder(rows)
	start, err := d.Token()
	if err == nil && start != json.Delim('[') {
		err = invalid
	}
	for err == nil && d.More() {
		var row doveMessage
		rows.N = maxMessageRow
		if err = d.Decode(&row); err == nil {
			err = visit(row)
		}
	}
	if err == nil {
		end, e := d.Token()
		if e != nil || end != json.Delim(']') || d.Decode(new(any)) != io.EOF {
			err = invalid
		}
	}
	if err != nil {
		pipe.Close()
	}
	if e := cmd.Wait(); e != nil || err != nil {
		return errors.New("could not read Dovecot message inventory")
	}
	return nil
}

func (row doveMessage) signature(folder, sep string) [32]byte {
	return sha256.Sum256([]byte(strings.ReplaceAll(folder, sep, "/") + "\x00" + row.GUID + "\x00" + row.Size))
}

func (m mailMessage) selector() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%x", m.folder, m.uid, m.key))))
}

// Compare identities per folder. The normal verification pass never
// retrieves message headers or bodies.
func readMailIndex(cmd *exec.Cmd, root, separator string, collect bool) (mailIndex, error) {
	result := mailIndex{byFolder: map[string]mailFolder{}, signatures: map[[32]byte]int{}}
	err := eachMessage(cmd, func(row doveMessage) error {
		folder, ok := strings.CutPrefix(row.Mailbox, root)
		if row.Mailbox == "INBOX" && root == "INBOX"+separator {
			folder, ok = "INBOX", true
		}
		size, e := strconv.ParseInt(row.Size, 10, 64)
		if !ok || !safeFolder(folder) || e != nil || size < 0 || row.GUID == "" {
			return invalid
		}
		f := result.byFolder[folder]
		f.Name = folder
		f.Messages++
		f.Bytes += size
		result.byFolder[folder] = f
		key := row.signature(folder, separator)
		result.signatures[key]++
		if collect {
			uid, e := strconv.ParseUint(row.UID, 10, 32)
			if e != nil || uid == 0 {
				return invalid
			}
			result.messages = append(result.messages, mailMessage{folder, row.UID, key})
		}
		result.count++
		return nil
	})
	return result, err
}

func mailCommand(ctx context.Context, bin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	cmd.SysProcAttr = accountProcess(nil)
	isolate(cmd)
	return cmd
}

func mailValue(ctx context.Context, bin string, args ...string) (string, error) {
	var buf bounded
	cmd := mailCommand(ctx, bin, args...)
	cmd.Stdout = &buf
	if err := cmd.Run(); err != nil {
		return "", errors.New("Dovecot lookup failed")
	}
	return strings.TrimSpace(buf.String()), nil
}

func layoutFor(format string) string {
	if format == "mdbox" {
		return "fs"
	}
	return "maildir++"
}

func (r Repository) fetchMail(ctx context.Context, dir, format, folder, fields string) (*exec.Cmd, string, error) {
	if r.UID == 0 || r.GID == 0 {
		return nil, "", denied
	}
	args := []string{"-O", "-o", "mail_driver=" + format, "-o", "mail_path=" + dir, "-o", "mail_home=" + dir, "-o", "mailbox_list_layout=" + layoutFor(format), "-f", "json", "fetch", "--no-userdb-lookup", fields}
	if folder != "" {
		if !safeFolder(folder) {
			return nil, "", invalid
		}
		args = append(args, "mailbox", folder)
	} else {
		args = append(args, "all")
	}
	cmd := mailCommand(ctx, doveadm, args...)
	cmd.Env = append(cmd.Env, "USER="+r.Name, "HOME="+dir)
	cmd.SysProcAttr.Credential = &syscall.Credential{Uid: r.UID, Gid: r.GID, Groups: []uint32{}}
	sep := "."
	if format == "mdbox" {
		sep = "/"
	}
	return cmd, sep, nil
}

func (r Repository) inspectMail(ctx context.Context, dir, format, folder string, collect bool) (mailIndex, error) {
	cmd, sep, err := r.fetchMail(ctx, dir, format, folder, "mailbox uid guid size.virtual")
	if err != nil {
		return mailIndex{}, err
	}
	return readMailIndex(cmd, "", sep, collect)
}

func (r Repository) destination(ctx context.Context, j Job) (string, string, error) {
	targets, err := r.mailTargets(ctx)
	if err != nil || !validMailbox(j.Target) || !slices.Contains(targets, j.Target) {
		return "", "", denied
	}
	uid, err := mailValue(ctx, doveadm, "user", "-f", "uid", j.Target)
	if err != nil || uid != strconv.FormatUint(uint64(r.UID), 10) {
		return "", "", denied
	}
	prefix, err := mailValue(ctx, "/usr/bin/doveconf", "-h", "namespace/inbox/prefix")
	if err != nil {
		return "", "", err
	}
	sep, err := mailValue(ctx, "/usr/bin/doveconf", "-h", "namespace/inbox/separator")
	if err != nil || (sep != "." && sep != "/") || (prefix != "" && prefix != "INBOX"+sep) {
		return "", "", errors.New("unsupported Dovecot namespace")
	}
	if j.Merge {
		return prefix, sep, nil
	}
	keyData := j.Point + "\x00" + j.Path + "\x00" + j.Folder
	if j.MessageKey != "" {
		keyData += "\x00" + j.MessageKey
	}
	key := sha256.Sum256([]byte(keyData))
	return fmt.Sprintf("%sTheBackup-%x", prefix, key[:8]), sep, nil
}

func checkImported(ctx context.Context, target, parent, sep string, want mailIndex) (bool, error) {
	raw, err := mailValue(ctx, doveadm, "-f", "json", "mailbox", "list", "-u", target, parent+"*")
	if err != nil {
		return false, err
	}
	var folders []struct{ Mailbox string }
	if err = json.Unmarshal([]byte(raw), &folders); err != nil {
		return false, invalid
	}
	found := slices.ContainsFunc(folders, func(f struct{ Mailbox string }) bool {
		return f.Mailbox == parent || strings.HasPrefix(f.Mailbox, parent+sep)
	})
	if !found {
		return false, nil
	}
	cmd := mailCommand(ctx, doveadm, "-f", "json", "fetch", "-u", target, "mailbox guid size.virtual", "mailbox", parent+"*")
	got, err := readMailIndex(cmd, parent+sep, sep, false)
	if err != nil {
		return false, err
	}
	if got.count != want.count || !maps.Equal(got.signatures, want.signatures) {
		return false, mailConflict
	}
	return true, nil
}

func (t *Tenant) restoreMail(ctx context.Context, j *Job) error {
	r := t.repo
	if !t.mailAccess(j.UID, t.view()) || !digest.MatchString(j.Parent) || mailAddress(j.Path) == "" {
		return denied
	}
	pts, err := r.snapshots(ctx)
	if err != nil {
		return err
	}
	if !hasPoint(pts, j.Point) {
		return missing
	}
	f, err := os.Open(filepath.Join(r.Work, "maildata-"+j.Parent))
	if err != nil {
		return missing
	}
	defer f.Close()
	dir, err := os.MkdirTemp("", "thebackup-mail-")
	if err != nil {
		return err
	}
	defer discardTree(dir)
	format, err := r.stageMail(ctx, f, j.Path, dir)
	if err != nil {
		return err
	}
	dir = filepath.Join(dir, "source")
	source, err := r.inspectMail(ctx, dir, format, j.Folder, j.Merge || j.MessageKey != "")
	if err != nil {
		return err
	}
	if j.MessageKey != "" {
		source, err = source.selectMessage(j.MessageKey)
		if err != nil {
			return err
		}
	}
	if source.count == 0 {
		return missing
	}
	parent, sep, err := r.destination(ctx, *j)
	if err != nil {
		return err
	}
	if j.Grant != "" && !t.liveGrant(*j) {
		return denied
	}
	if j.Merge {
		if j.Target != mailAddress(j.Path) {
			return denied
		}
		return mergeMail(ctx, j, source, dir, format, parent, sep)
	}
	j.Result = parent
	j.Messages = source.count
	exists, err := checkImported(ctx, j.Target, parent, sep, source)
	if err != nil {
		return err
	}
	if exists {
		j.Reused = true
		return nil
	}
	// Claim a fresh parent before importing. A concurrent change is
	// never a reason to append another copy to an unverified folder.
	if err = mailCommand(ctx, doveadm, "mailbox", "create", "-u", j.Target, "-s", parent).Run(); err != nil {
		return errors.New("could not create the recovery folder")
	}
	args := []string{"import", "-u", j.Target, "-s", "-p", "mailbox_list_layout=" + layoutFor(format), format + ":" + dir, parent}
	if j.Folder == "" {
		args = append(args, "ALL")
	} else {
		args = append(args, "mailbox", j.Folder)
		if j.MessageKey != "" {
			args = append(args, "UID", source.messages[0].uid)
		}
	}
	if err = mailCommand(ctx, doveadm, args...).Run(); err != nil {
		return errors.New("Dovecot import failed")
	}
	ok, err := checkImported(ctx, j.Target, parent, sep, source)
	if err != nil || !ok {
		return errors.New("could not verify imported messages")
	}
	return nil
}

func missingMail(source, live mailIndex) map[string][]string {
	missing := map[string][]string{}
	seen := maps.Clone(live.signatures)
	for _, m := range source.messages {
		if seen[m.key] > 0 {
			seen[m.key]--
			continue
		}
		missing[m.folder] = append(missing[m.folder], m.uid)
	}
	return missing
}

// Import only the missing source UIDs. Keep newer deliveries, flags,
// subscriptions and duplicate messages that already exist in the account.
func mergeMail(ctx context.Context, j *Job, source mailIndex, dir, format, prefix, sep string) error {
	current := func() (mailIndex, error) {
		cmd := mailCommand(ctx, doveadm, "-f", "json", "fetch", "-u", j.Target, "mailbox guid size.virtual", "all")
		return readMailIndex(cmd, prefix, sep, false)
	}
	live, err := current()
	if err != nil {
		return err
	}
	missing := missingMail(source, live)
	if len(missing) == 0 {
		j.Reused = true
		return nil
	}
	for _, folder := range slices.Sorted(maps.Keys(missing)) {
		parent := ""
		if folder != "INBOX" {
			parent = strings.TrimSuffix(prefix, sep)
		}
		ids := missing[folder]
		for len(ids) > 0 {
			n := min(len(ids), 500)
			cmd := mailCommand(ctx, doveadm, "import", "-u", j.Target, "-p", "mailbox_list_layout="+layoutFor(format), format+":"+dir, parent, "mailbox", folder, "UID", strings.Join(ids[:n], ","))
			if err = cmd.Run(); err != nil {
				return errors.New("could not merge recovered messages")
			}
			j.Messages += n
			ids = ids[n:]
		}
	}
	after, err := current()
	if err != nil {
		return err
	}
	for key, count := range source.signatures {
		if after.signatures[key] < count {
			return errors.New("incomplete mail merge")
		}
	}
	return nil
}
