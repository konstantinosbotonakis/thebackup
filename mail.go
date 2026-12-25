package main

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

	"golang.org/x/sys/unix"
)

const mailRoot = "homedir/mail/"

var mailLocal = regexp.MustCompile(`^[a-z0-9][a-z0-9_.+-]{0,63}$`)
var mailDomain = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

type mailFolder struct {
	Name     string
	Messages int
	Bytes    int64
}
type mailReview struct {
	Format  string
	Folders []mailFolder
	Targets []string
}

func mailAddress(p string) string {
	domain, local, ok := strings.Cut(strings.TrimPrefix(p, mailRoot), "/")
	if !strings.HasPrefix(p, mailRoot) || !ok || !mailLocal.MatchString(local) || strings.HasSuffix(local, ".") || strings.Contains(local, "..") || !mailDomain.MatchString(domain) || len(local)+len(domain) > 253 {
		return ""
	}
	return local + "@" + domain
}

func validMailbox(address string) bool {
	local, domain, ok := strings.Cut(address, "@")
	return ok && address != "" && mailAddress(mailRoot+domain+"/"+local) == address
}

func (t *Tenant) mailAccess(uid uint32, s State) bool {
	return t.permits(uid, "mail", s.MailRecovery)
}

// Enumerate the backup, including addresses the customer has since removed.
// Avoid a separate remote listing for every individual mailbox.
func (r Repository) mailboxes(ctx context.Context, id string) ([]string, error) {
	_, nodes, err := r.browse(ctx, id, "homedir/mail")
	if errors.Is(err, missing) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var domains []string
	for _, n := range nodes {
		if n.Type == "dir" && mailDomain.MatchString(n.Name) && len(n.Name) < 254 {
			domains = append(domains, n.Path)
		}
	}
	var boxes []string
	for len(domains) > 0 {
		n := min(128, len(domains))
		var data bounded
		if err = r.run(ctx, r.Work, &data, append([]string{"ls", "--json", id}, domains[:n]...)...); err != nil {
			return nil, err
		}
		domains = domains[n:]
		d := json.NewDecoder(&data)
		for {
			var node Node
			if err = d.Decode(&node); err == io.EOF {
				break
			} else if err != nil {
				return nil, err
			}
			if node.Type != "dir" {
				continue
			}
			if address := mailAddress(strings.TrimPrefix(node.Path, "/")); address != "" {
				boxes = append(boxes, address)
			}
		}
	}
	slices.Sort(boxes)
	return slices.Compact(boxes), nil
}

func (a Account) mailTargets(ctx context.Context) ([]string, error) {
	var entries []struct {
		Email     string
		Suspended json.Number `json:"suspended_login"`
	}
	if err := a.uapi(ctx, "Email", "list_pops", map[string]string{"skip_main": "1", "no_validate": "1"}, &entries); err != nil {
		return nil, err
	}
	var targets []string
	for _, entry := range entries {
		if entry.Suspended.String() == "0" && validMailbox(entry.Email) {
			targets = append(targets, entry.Email)
		}
	}
	slices.Sort(targets)
	return slices.Compact(targets), nil
}

func (t *Tenant) mailSource(s State, id string, uid uint32, now time.Time) (Job, error) {
	if !digest.MatchString(id) || !t.mailAccess(uid, s) {
		return Job{}, denied
	}
	for _, j := range s.Jobs {
		if j.ID != id {
			continue
		}
		if !t.ownsJob(uid, j) {
			return Job{}, denied
		}
		if j.Action == "prepareMail" && j.State == "Completed" && now.Before(j.Finished.Add(lifetime)) && hasPoint(s.Points, j.Point) {
			return j, nil
		}
		break
	}
	return Job{}, missing
}

func (t *Tenant) reviewMail(ctx context.Context, id string, uid uint32) (mailReview, error) {
	var m mailReview
	if _, err := t.mailSource(t.view(), id, uid, time.Now()); err != nil {
		return m, err
	}
	f, err := os.Open(filepath.Join(t.repo.Work, "mailplan-"+id))
	if err != nil {
		return m, missing
	}
	defer f.Close()
	if err = readJSON(f, &m); err != nil {
		return m, err
	}
	m.Targets, err = t.repo.mailTargets(ctx)
	return m, err
}

// discardTree removes a folder that an account's own processes could reach
// while Dovecot worked in it. Root first takes every folder back, from the top
// down, so that nobody can keep adding files faster than they are removed.
func discardTree(dir string) {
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

// Keep the entire tree private to the service until it contains only
// physical directories and regular files. Never trust owners in a dump.
func (r Repository) stageMail(ctx context.Context, src io.Reader, p, dir string) (string, error) {
	if mailAddress(p) == "" || r.UID == 0 || r.GID == 0 {
		return "", invalid
	}
	live, _, err := identify(r.Name)
	if err != nil || live != r.Identity {
		return "", denied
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
	var writer guardedFile
	entries := 0
	err = walkSelection(src, Node{Type: "dir", Path: "/" + p}, func(name string, h *tar.Header, data io.Reader) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Small files use up the disk's file entries before its space.
		if entries++; entries%1000 == 1 {
			if err := checkSpace(dir, 0); err != nil {
				return err
			}
		}
		if name == prefix && h.Typeflag == tar.TypeDir {
			return nil
		}
		relative, ok := strings.CutPrefix(name, prefix+"/")
		if !ok || !validPath(relative) {
			return invalid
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
			writer.file = f
			size, e := io.Copy(&writer, data)
			if err = errors.Join(e, f.Close()); err != nil {
				return err
			}
			if size != h.Size {
				return io.ErrUnexpectedEOF
			}
			return root.Chtimes(relative, h.ModTime, h.ModTime)
		default:
			return unsafeTarget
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

func (r Repository) prepareMail(ctx context.Context, j *Job, n Node, f *os.File) error {
	if n.Type != "dir" || n.Path != "/"+j.Path {
		return invalid
	}
	dir, err := os.MkdirTemp("", "thebackup-mail-")
	if err != nil {
		return err
	}
	defer discardTree(dir)
	format, err := r.stageMail(ctx, f, j.Path, dir)
	if err != nil {
		return err
	}
	source, err := r.inspectMail(ctx, filepath.Join(dir, "source"), format, "", false)
	if err != nil {
		return err
	}
	plan := mailReview{Format: format, Folders: source.folders()}
	j.Messages = source.count
	if err = writeJSON(filepath.Join(r.Work, "mailplan-"+j.ID), plan); err != nil {
		return err
	}
	now := time.Now()
	if err = os.Chtimes(f.Name(), now, now); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(r.Work, "maildata-"+j.ID))
}
