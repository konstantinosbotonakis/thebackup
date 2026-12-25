package mail

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"thebackup/internal/job"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

const Doveadm = "/usr/bin/doveadm"

var Conflict = errors.New("mail recovery folder already contains different messages")

type Message struct {
	Folder, UID string
	Key         [32]byte
}
type Index struct {
	Messages   []Message
	Count      int
	byFolder   map[string]Folder
	signatures map[[32]byte]int
}

func (m Index) folders() []Folder {
	var list []Folder
	for _, name := range slices.Sorted(maps.Keys(m.byFolder)) {
		list = append(list, m.byFolder[name])
	}
	return list
}

// SafeFolder accepts the folder names that a mail program can create. A name
// like "Offers 50%" must not keep a whole mailbox from being restored.
func SafeFolder(name string) bool {
	return name != "" && len(name) <= 1024 && utf8.ValidString(name) && strings.IndexFunc(name, unicode.IsControl) < 0
}

var folderID = regexp.MustCompile("^[0-9a-f]{32}$")

// plainFolder tells if Dovecot takes the name literally. In a search "50%"
// also finds "50 euro".
func plainFolder(name string) bool {
	return system.ValidPath(name) && !strings.HasPrefix(name, "-") && !strings.ContainsAny(name, "*%?")
}

// Only selects one folder of an inspected mailbox in a Dovecot search.
func (m Index) Only(folder string) []string {
	if plainFolder(folder) {
		return []string{"mailbox", folder}
	}
	return []string{"mailbox-guid", m.byFolder[folder].id}
}

type DoveMessage struct {
	Mailbox, GUID, UID, Flags string
	FolderID                  string `json:"mailbox-guid"`
	Size                      string `json:"size.virtual"`
	Received                  string `json:"date.received.unixtime"`
	Subject                   string `json:"hdr.subject"`
	From                      string `json:"hdr.from"`
	SubjectText               string `json:"hdr.subject.utf8"`
	FromText                  string `json:"hdr.from.utf8"`
}

// Exim accepts 1 MiB of headers. Escaped control characters make six out of
// one, and the row holds the original and the readable text.
const maxMessageRow = 16 << 20

func EachMessage(cmd *exec.Cmd, visit func(DoveMessage) error) error {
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
		err = refuse.Invalid
	}
	for err == nil && d.More() {
		var row DoveMessage
		rows.N = maxMessageRow
		if err = d.Decode(&row); err == nil {
			err = visit(row)
		}
	}
	if err == nil {
		end, e := d.Token()
		if e != nil || end != json.Delim(']') || d.Decode(new(any)) != io.EOF {
			err = refuse.Invalid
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

func (row DoveMessage) Signature(folder, sep string) [32]byte {
	return sha256.Sum256([]byte(strings.ReplaceAll(folder, sep, "/") + "\x00" + row.GUID + "\x00" + row.Size))
}

func (m Message) Selector() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%x", m.Folder, m.UID, m.Key))))
}

// Compare identities per folder. The normal verification pass never
// retrieves message headers or bodies.
func readMailIndex(cmd *exec.Cmd, root, separator, only string, collect bool) (Index, error) {
	result := Index{byFolder: map[string]Folder{}, signatures: map[[32]byte]int{}}
	err := EachMessage(cmd, func(row DoveMessage) error {
		if only != "" && row.Mailbox != only {
			return nil
		}
		folder, ok := strings.CutPrefix(row.Mailbox, root)
		if row.Mailbox == "INBOX" && root == "INBOX"+separator {
			folder, ok = "INBOX", true
		}
		size, e := strconv.ParseInt(row.Size, 10, 64)
		if !ok || !SafeFolder(folder) || e != nil || size < 0 || row.GUID == "" {
			return refuse.Invalid
		}
		f := result.byFolder[folder]
		if row.FolderID != "" && !folderID.MatchString(row.FolderID) || f.Messages > 0 && f.id != row.FolderID {
			return refuse.Invalid
		}
		f.Name, f.id = folder, row.FolderID
		f.Messages++
		f.Bytes += size
		result.byFolder[folder] = f
		key := row.Signature(folder, separator)
		result.signatures[key]++
		if collect {
			uid, e := strconv.ParseUint(row.UID, 10, 32)
			if e != nil || uid == 0 {
				return refuse.Invalid
			}
			result.Messages = append(result.Messages, Message{folder, row.UID, key})
		}
		result.Count++
		return nil
	})
	return result, err
}

func Command(ctx context.Context, bin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	cmd.SysProcAttr = system.AccountProcess(nil)
	system.Isolate(cmd)
	return cmd
}

func mailValue(ctx context.Context, bin string, args ...string) (string, error) {
	var buf system.Bounded
	cmd := Command(ctx, bin, args...)
	cmd.Stdout = &buf
	if err := cmd.Run(); err != nil {
		return "", errors.New("Dovecot lookup failed")
	}
	return strings.TrimSpace(buf.String()), nil
}

func LayoutFor(format string) string {
	if format == "mdbox" {
		return "fs"
	}
	return "maildir++"
}

func FetchMail(ctx context.Context, r storage.Repository, dir, format, folder, fields string) (*exec.Cmd, string, error) {
	if r.UID == 0 || r.GID == 0 {
		return nil, "", refuse.Denied
	}
	args := []string{"-O", "-o", "mail_driver=" + format, "-o", "mail_path=" + dir, "-o", "mail_home=" + dir, "-o", "mailbox_list_layout=" + LayoutFor(format), "-f", "json", "fetch", "--no-userdb-lookup", fields}
	// With a special name the caller picks its rows from the whole mailbox.
	if folder != "" && !SafeFolder(folder) {
		return nil, "", refuse.Invalid
	}
	if folder != "" && plainFolder(folder) {
		args = append(args, "mailbox", folder)
	} else {
		args = append(args, "all")
	}
	cmd := Command(ctx, Doveadm, args...)
	cmd.Env = append(cmd.Env, "USER="+r.Name, "HOME="+dir)
	cmd.SysProcAttr.Credential = &syscall.Credential{Uid: r.UID, Gid: r.GID, Groups: []uint32{}}
	sep := "."
	if format == "mdbox" {
		sep = "/"
	}
	return cmd, sep, nil
}

func InspectMail(ctx context.Context, r storage.Repository, dir, format, folder string, collect bool) (Index, error) {
	cmd, sep, err := FetchMail(ctx, r, dir, format, folder, "mailbox mailbox-guid uid guid size.virtual")
	if err != nil {
		return Index{}, err
	}
	return readMailIndex(cmd, "", sep, folder, collect)
}

func Destination(ctx context.Context, r storage.Repository, j job.Job) (string, string, error) {
	targets, err := Targets(ctx, r.Account)
	if err != nil || !ValidMailbox(j.Target) || !slices.Contains(targets, j.Target) {
		return "", "", refuse.Denied
	}
	uid, err := mailValue(ctx, Doveadm, "user", "-f", "uid", j.Target)
	if err != nil || uid != strconv.FormatUint(uint64(r.UID), 10) {
		return "", "", refuse.Denied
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

// Imported reads the recovery folder. It returns false if there is none yet.
func Imported(ctx context.Context, target, parent, sep string) (Index, bool, error) {
	raw, err := mailValue(ctx, Doveadm, "-f", "json", "mailbox", "list", "-u", target, parent+"*")
	if err != nil {
		return Index{}, false, err
	}
	var folders []struct{ Mailbox string }
	if err = json.Unmarshal([]byte(raw), &folders); err != nil {
		return Index{}, false, refuse.Invalid
	}
	found := slices.ContainsFunc(folders, func(f struct{ Mailbox string }) bool {
		return f.Mailbox == parent || strings.HasPrefix(f.Mailbox, parent+sep)
	})
	if !found {
		return Index{}, false, nil
	}
	cmd := Command(ctx, Doveadm, "-f", "json", "fetch", "-u", target, "mailbox guid size.virtual", "mailbox", parent+"*")
	live, err := readMailIndex(cmd, parent+sep, sep, "", false)
	return live, err == nil, err
}

func (m Index) Same(other Index) bool {
	return m.Count == other.Count && maps.Equal(m.signatures, other.signatures)
}

// Within tells if all messages also belong to the other set, as after a copy
// that stopped because the mailbox was full.
func (m Index) Within(other Index) bool {
	for key, count := range m.signatures {
		if other.signatures[key] < count {
			return false
		}
	}
	return true
}

func missingMail(source, live Index) map[string][]string {
	missing := map[string][]string{}
	seen := maps.Clone(live.signatures)
	for _, m := range source.Messages {
		if seen[m.Key] > 0 {
			seen[m.Key]--
			continue
		}
		missing[m.Folder] = append(missing[m.Folder], m.UID)
	}
	return missing
}

// Import only the missing source UIDs. Keep newer deliveries, flags,
// subscriptions and duplicate messages that already exist in the account.
func MergeMail(ctx context.Context, j *job.Job, source Index, dir, format, prefix, sep string) error {
	current := func() (Index, error) {
		cmd := Command(ctx, Doveadm, "-f", "json", "fetch", "-u", j.Target, "mailbox guid size.virtual", "all")
		return readMailIndex(cmd, prefix, sep, "", false)
	}
	live, err := current()
	if err != nil {
		return err
	}
	parent := func(folder string) string {
		if folder == "INBOX" {
			return ""
		}
		return strings.TrimSuffix(prefix, sep)
	}
	if err = ImportMissing(ctx, j, source, live, dir, format, parent); err != nil {
		return err
	}
	if j.Messages == 0 {
		j.Reused = true
		return nil
	}
	after, err := current()
	if err != nil {
		return err
	}
	if !source.Within(after) {
		return fmt.Errorf("incomplete mail merge: %w", MailboxRejected)
	}
	return nil
}

// ImportMissing copies the messages that are not there yet, folder by folder.
func ImportMissing(ctx context.Context, j *job.Job, source, live Index, dir, format string, parent func(string) string) error {
	missing := missingMail(source, live)
	for _, folder := range slices.Sorted(maps.Keys(missing)) {
		for ids := range slices.Chunk(missing[folder], 500) {
			args := []string{"import", "-u", j.Target, "-p", "mailbox_list_layout=" + LayoutFor(format), format + ":" + dir, parent(folder)}
			if !j.Merge {
				args = slices.Insert(args, 1, "-s") // Show the new folder in the mail program.
			}
			args = append(append(args, source.Only(folder)...), "UID", strings.Join(ids, ","))
			if err := Command(ctx, Doveadm, args...).Run(); err != nil {
				return fmt.Errorf("could not import messages: %w", MailboxRejected)
			}
			j.Messages += len(ids)
		}
	}
	return nil
}
