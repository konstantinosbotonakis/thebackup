// Package mail restores messages, mailboxes, forwarders and filters.
package mail

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"thebackup/internal/account"
	"thebackup/internal/files"
	"thebackup/internal/job"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"

	"golang.org/x/sys/unix"
)

const mailRoot = "homedir/mail/"

var mailLocal = regexp.MustCompile(`^[a-z0-9_][a-z0-9_.+-]{0,63}$`)

// cPanel accepts more characters before the @ than we do. Such a mailbox is
// left out, without hiding the others.
var otherLocal = regexp.MustCompile("^[a-z0-9_.+!#$&'*=?^{|}~-]{1,64}$")

func leftOut(address string) bool {
	local, _, _ := strings.Cut(address, "@")
	return !MailboxName(address) && local != "cpanel" && otherLocal.MatchString(local)
}

type Folder struct {
	Name     string
	Messages int
	Bytes    int64
	id       string
}
type Review struct {
	Format  string
	Folders []Folder
	Targets []string
}

func Address(p string) string {
	domain, local, ok := strings.Cut(strings.TrimPrefix(p, mailRoot), "/")
	if !strings.HasPrefix(p, mailRoot) || !ok || !mailLocal.MatchString(local) || strings.HasSuffix(local, ".") || strings.Contains(local, "..") || !plan.MailDomain.MatchString(domain) || len(local)+len(domain) > 253 {
		return ""
	}
	return local + "@" + domain
}

func ValidMailbox(address string) bool {
	local, domain, ok := strings.Cut(address, "@")
	return ok && address != "" && Address(mailRoot+domain+"/"+local) == address
}

// Enumerate the backup, including addresses the customer has since removed.
// Avoid a separate remote listing for every individual mailbox.
func Mailboxes(ctx context.Context, r storage.Repository, id string) ([]string, error) {
	_, nodes, err := r.Browse(ctx, id, "homedir/mail")
	if errors.Is(err, refuse.Missing) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var domains []string
	for _, n := range nodes {
		if n.Type == "dir" && plan.MailDomain.MatchString(n.Name) && len(n.Name) < 254 {
			domains = append(domains, n.Path)
		}
	}
	var boxes []string
	for len(domains) > 0 {
		n := min(128, len(domains))
		var data system.Bounded
		if err = r.Run(ctx, r.Work, &data, append([]string{"ls", "--json", id}, domains[:n]...)...); err != nil {
			return nil, err
		}
		domains = domains[n:]
		d := json.NewDecoder(&data)
		for {
			var node storage.Node
			if err = d.Decode(&node); err == io.EOF {
				break
			} else if err != nil {
				return nil, err
			}
			if node.Type != "dir" {
				continue
			}
			if address := Address(strings.TrimPrefix(node.Path, "/")); address != "" {
				boxes = append(boxes, address)
			}
		}
	}
	slices.Sort(boxes)
	return slices.Compact(boxes), nil
}

type popRow struct {
	Email     string
	Suspended signIn `json:"suspended_login"`
}

func Targets(ctx context.Context, a account.Account) ([]string, error) {
	var entries []popRow
	if err := a.UAPI(ctx, "Email", "list_pops", map[string]string{"skip_main": "1", "no_validate": "1"}, &entries); err != nil {
		return nil, err
	}
	return activeMailboxes(entries), nil
}

func activeMailboxes(entries []popRow) []string {
	var targets []string
	for _, entry := range entries {
		if entry.Suspended == "0" && ValidMailbox(entry.Email) {
			targets = append(targets, entry.Email)
		}
	}
	slices.Sort(targets)
	return slices.Compact(targets)
}

// DiscardTree removes a folder that an account's own processes could reach
// while Dovecot worked in it. Root first takes every folder back, from the top
// down, so that nobody can keep adding files faster than they are removed.
func DiscardTree(dir string) {
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err == nil {
		err = sealTree(os.NewFile(uintptr(fd), dir))
	}
	if err = errors.Join(err, os.RemoveAll(dir)); err != nil {
		log.Printf("staged mail cleanup: %v", err)
	}
}

func sealTree(dir *os.File) error {
	defer dir.Close()
	if err := errors.Join(dir.Chown(0, 0), dir.Chmod(0700)); err != nil {
		return err
	}
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		fd, err := unix.Openat(int(dir.Fd()), entry.Name(), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		if err = sealTree(os.NewFile(uintptr(fd), entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

// elsewhere tells if an entry of a Maildir belongs to another folder for sure.
// The inbox is in the top folder and every other one in a folder with a dot.
// Dovecot encodes some names, so only plain ones are compared.
func elsewhere(entry, folder string) bool {
	top, _, nested := strings.Cut(entry, "/")
	switch {
	case folder == "":
		return false
	case !strings.HasPrefix(top, "."):
		return folder != "INBOX" && nested && (top == "cur" || top == "new" || top == "tmp")
	case folder == "INBOX":
		return true
	}
	encoded := strings.IndexFunc(folder, func(r rune) bool { return r == '&' || r == '/' || r > '~' }) >= 0
	return !encoded && top != "."+folder
}

// Keep the entire tree private to the service until it contains only
// physical directories and regular files. Never trust owners in a dump.
// With a folder, the messages of the others stay packed.
func StageMail(ctx context.Context, r storage.Repository, src io.Reader, p, dir, folder string) (string, error) {
	if Address(p) == "" || r.UID == 0 || r.GID == 0 {
		return "", refuse.Invalid
	}
	live, _, err := account.Identify(r.Name)
	if err != nil || live != r.Identity {
		return "", refuse.Denied
	}
	source := filepath.Join(dir, "source")
	if err = os.Mkdir(source, 0700); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(source)
	if err != nil {
		return "", err
	}
	defer root.Close()
	prefix := strings.TrimPrefix(p, "homedir/")
	var writer system.GuardedFile
	entries := 0
	err = files.WalkSelection(src, storage.Node{Type: "dir", Path: "/" + p}, func(name string, h *tar.Header, data io.Reader) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Small files use up the disk's file entries before its space.
		if entries++; entries%1000 == 1 {
			if err := system.CheckSpace(dir, 0); err != nil {
				return err
			}
		}
		if name == prefix && h.Typeflag == tar.TypeDir {
			return nil
		}
		// A folder can have a backslash in its name, or an old encoding.
		relative, ok := strings.CutPrefix(name, prefix+"/")
		if !ok || !system.SafeName(relative) {
			return refuse.Invalid
		}
		if elsewhere(relative, folder) {
			return nil
		}
		switch h.Typeflag {
		case tar.TypeDir:
			return root.MkdirAll(relative, 0700)
		case tar.TypeReg:
			if err := root.MkdirAll(path.Dir(relative), 0700); err != nil {
				return err
			}
			f, err := root.OpenFile(relative, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			writer.File = f
			size, e := io.Copy(&writer, data)
			if err = errors.Join(e, f.Close()); err != nil {
				return err
			}
			if size != h.Size {
				return io.ErrUnexpectedEOF
			}
			return root.Chtimes(relative, h.ModTime, h.ModTime)
		default:
			return files.UnsafeTarget
		}
	})
	if err != nil {
		return "", err
	}
	hasDir := func(name string) bool { info, e := root.Stat(name); return e == nil && info.IsDir() }
	maildir := hasDir("cur") && hasDir("new")
	mdbox := hasDir("storage") && hasDir("mailboxes")
	if maildir == mdbox {
		return "", errors.New("ambiguous or unsupported mailbox storage")
	}
	format := "maildir"
	if mdbox {
		format = "mdbox"
	}
	if err = filepath.WalkDir(source, func(name string, entry os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		return os.Lchown(name, int(r.UID), int(r.GID))
	}); err != nil {
		return "", err
	}
	if err = os.Chmod(dir, 0711); err != nil {
		return "", err
	}
	return format, nil
}

func PrepareMail(ctx context.Context, r storage.Repository, j *job.Job, n storage.Node, f *os.File) error {
	if n.Type != "dir" || n.Path != "/"+j.Path {
		return refuse.Invalid
	}
	dir, err := os.MkdirTemp("", "thebackup-mail-")
	if err != nil {
		return err
	}
	defer DiscardTree(dir)
	format, err := StageMail(ctx, r, f, j.Path, dir, "")
	if err != nil {
		return err
	}
	source, err := InspectMail(ctx, r, filepath.Join(dir, "source"), format, "", false)
	if err != nil {
		return err
	}
	plan := Review{Format: format, Folders: source.folders()}
	j.Messages = source.Count
	if err = system.WriteJSON(filepath.Join(r.Work, "mailplan-"+j.ID), plan); err != nil {
		return err
	}
	now := time.Now()
	if err = os.Chtimes(f.Name(), now, now); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(r.Work, "maildata-"+j.ID))
}
