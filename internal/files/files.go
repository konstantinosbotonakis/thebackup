// Package files puts saved files back into a home folder and takes that back
// on request.
package files

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"

	"golang.org/x/sys/unix"
)

const UndoPrefix = ".thebackup-undo-"

var Changed = errors.New("files changed since review")
var UnsafeTarget = errors.New("unsupported file or link")

type fileStamp struct {
	Hash     string
	Bytes    int64
	Mode     uint32
	Modified int64
}

type Change struct {
	Path          string
	Before, After fileStamp
	Action        string
	Web           bool `json:",omitempty"` // The web server has to read this folder.
}

type Plan struct {
	Source storage.Node
	Items  []Change
}

func (item Change) selected(overwrite bool) bool {
	return item.Action == "create" || item.Action == "replace" && overwrite
}

// Each path component is opened relative to its pinned parent. A symlink
// is never followed, including one introduced between review and restore.
func DirectoryFD(root int, dir string, create bool) (int, error) {
	fd, err := unix.Dup(root)
	if err != nil {
		return -1, err
	}
	if dir == "." {
		return fd, nil
	}
	for _, part := range strings.Split(dir, "/") {
		if !system.SafeName(part) {
			unix.Close(fd)
			return -1, refuse.Invalid
		}
		const flags = unix.O_DIRECTORY | unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW
		next, e := unix.Openat(fd, part, flags, 0)
		if e == unix.ENOENT && create {
			e = unix.Mkdirat(fd, part, 0755)
			if e == nil || e == unix.EEXIST {
				next, e = unix.Openat(fd, part, flags, 0)
			}
		}
		unix.Close(fd)
		if e != nil {
			return -1, e
		}
		fd = next
	}
	return fd, nil
}

func stampAt(parent int, name string) (fileStamp, error) {
	var stat unix.Stat_t
	err := unix.Fstatat(parent, name, &stat, unix.AT_SYMLINK_NOFOLLOW)
	if err == unix.ENOENT {
		return fileStamp{}, nil
	}
	if err != nil {
		return fileStamp{}, err
	}
	if stat.Mode&unix.S_IFMT == unix.S_IFDIR {
		return fileStamp{Hash: "directory"}, nil
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Nlink != 1 || stat.Uid != uint32(os.Geteuid()) {
		return fileStamp{}, UnsafeTarget
	}
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err == unix.EACCES {
		// Hosts lock infected files this way. One of them must not stop the rest.
		return fileStamp{}, UnsafeTarget
	}
	if err != nil {
		return fileStamp{}, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	if err = unix.Fstat(fd, &stat); err != nil {
		return fileStamp{}, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Nlink != 1 || stat.Uid != uint32(os.Geteuid()) {
		return fileStamp{}, UnsafeTarget
	}
	info, err := f.Stat()
	if err != nil {
		return fileStamp{}, err
	}
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return fileStamp{}, err
	}
	if size != info.Size() {
		return fileStamp{}, Changed
	}
	return fileStamp{hex.EncodeToString(h.Sum(nil)), size, uint32(info.Mode().Perm()), info.ModTime().Unix()}, nil
}

func stamp(root int, p string) (fileStamp, error) {
	if !system.ExactPath(p) {
		return fileStamp{}, refuse.Invalid
	}
	fd, err := DirectoryFD(root, path.Dir(p), false)
	if err == unix.ENOENT {
		return fileStamp{}, nil
	}
	if err == unix.ELOOP || err == unix.ENOTDIR || err == unix.EACCES {
		return fileStamp{}, UnsafeTarget
	}
	if err != nil {
		return fileStamp{}, err
	}
	defer unix.Close(fd)
	return stampAt(fd, path.Base(p))
}

func WalkSelection(src io.Reader, n storage.Node, visit func(string, *tar.Header, io.Reader) error) error {
	selected := strings.TrimPrefix(n.Path, "/")
	if !system.ExactPath(selected) || !system.HomePath(selected) {
		return refuse.Invalid
	}
	if n.Type == "file" && selected != "homedir" {
		return visit(strings.TrimPrefix(selected, "homedir/"), &tar.Header{Typeflag: tar.TypeReg, Size: n.Size, Mode: int64(n.Mode), ModTime: n.Modified}, src)
	}
	if n.Type != "dir" {
		return refuse.Invalid
	}
	if selected != "homedir" {
		if err := visit(strings.TrimPrefix(selected, "homedir/"), &tar.Header{Typeflag: tar.TypeDir, Mode: int64(n.Mode)}, nil); err != nil {
			return err
		}
	}
	tr := tar.NewReader(src)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(h.Name, "/")
		if name == selected && h.Typeflag == tar.TypeDir {
			continue
		}
		if !system.SafeName(name) || !strings.HasPrefix(name, selected+"/") {
			return refuse.Invalid
		}
		rel := strings.TrimPrefix(name, "homedir/")
		if err = visit(rel, h, tr); err != nil {
			return err
		}
	}
}

// Paths relative to the account home. Dovecot owns message indexes and
// cPanel owns credentials, quota data and the cached mailbox inventory.
func ManagedMailPath(p string) bool {
	root, rest, _ := strings.Cut(p, "/")
	switch root {
	case "mail":
		return true
	case ".cpanel":
		return rest == "email_accounts.json" || rest == "email_accounts_count"
	case "etc":
		_, files, _ := strings.Cut(rest, "/")
		name, _, _ := strings.Cut(files, "/")
		return name == "passwd" || name == "shadow" || name == "quota" || name == "@pwcache"
	}
	return false
}

func PreviewFiles(root int, src io.Reader, n storage.Node) (Plan, error) {
	plan := Plan{Source: n}
	seen := map[string]bool{}
	mailSkipped := false
	err := WalkSelection(src, n, func(p string, h *tar.Header, data io.Reader) error {
		if seen[p] {
			return refuse.Invalid
		}
		// Report once, without listing private addresses in the file preview.
		if ManagedMailPath(p) {
			if !mailSkipped {
				plan.Items = append(plan.Items, Change{Path: "mail", Action: "skip"})
				mailSkipped = true
			}
			return nil
		}
		seen[p] = true
		// The plan is JSON, which cannot hold every name. Copies and full
		// recoveries still bring these files back.
		if !system.ExactPath(p) {
			plan.Items = append(plan.Items, Change{Path: storage.ShownName(p), Action: "skip"})
			return nil
		}
		item := Change{Path: p, Action: "skip"}
		if !strings.HasPrefix(p, UndoPrefix) && (h.Typeflag == tar.TypeReg || h.Typeflag == tar.TypeDir) {
			before, err := stamp(root, p)
			if err != nil && !errors.Is(err, UnsafeTarget) {
				return err
			}
			item.Before = before
			switch {
			case err != nil:
			case h.Typeflag == tar.TypeDir:
				if before.Hash == "" {
					item.Action = "mkdir"
					item.After.Mode = folderMode(uint32(h.Mode))
					item.Web = h.Gname == storage.WebGroup
				} else if before.Hash == "directory" {
					return nil
				}
			case before.Hash != "directory":
				hash := sha256.New()
				size, err := io.Copy(hash, data)
				if err != nil || size != h.Size {
					return errors.New("incomplete recovery file")
				}
				mode := uint32(h.Mode)&0755 | 0600
				if before.Hash != "" {
					mode = before.Mode
				}
				item.After = fileStamp{hex.EncodeToString(hash.Sum(nil)), size, mode, h.ModTime.Unix()}
				switch {
				case before.Hash == "":
					item.Action = "create"
				case before.Hash == item.After.Hash:
					item.Action = "same"
				default:
					item.Action = "replace"
				}
			}
		}
		plan.Items = append(plan.Items, item)
		return nil
	})
	if err != nil {
		return plan, err
	}
	return plan, addParents(root, &plan)
}

// addParents lists the missing folders above the selection. The restore needs
// them too, and the review has to say so. They stay private here, because only
// the service can look up the rights they had in the backup.
func addParents(root int, plan *Plan) error {
	selected, below := strings.CutPrefix(plan.Source.Path, "/homedir/")
	if !below || !slices.ContainsFunc(plan.Items, func(item Change) bool { return item.Action == "create" || item.Action == "mkdir" }) {
		return nil
	}
	for p := path.Dir(selected); p != "."; p = path.Dir(p) {
		live, err := stamp(root, p)
		if err != nil {
			return err
		}
		if live.Hash != "" {
			return nil
		}
		plan.Items = slices.Insert(plan.Items, 0, Change{Path: p, Action: "mkdir", After: fileStamp{Mode: 0700}})
	}
	return nil
}

// folderMode keeps the rights of a saved folder, without writing for others.
func folderMode(saved uint32) uint32 { return saved&0755 | 0700 }

// OpenToWeb gives new folders the group that they had in the backup. cPanel keeps
// public_html closed for everybody but its account and the web server, and an
// account cannot give a folder to that group itself. This runs as root, so it
// follows no link and touches only folders of the account.
func OpenToWeb(home string, uid uint32, plan Plan) error {
	group, err := user.LookupGroup(storage.WebGroup)
	if err != nil {
		return err
	}
	gid, err := strconv.Atoi(group.Gid)
	if err != nil {
		return err
	}
	root, err := unix.Open(home, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer unix.Close(root)
	var failed error
	for _, item := range plan.Items {
		if item.Action != "mkdir" || !item.Web {
			continue
		}
		fd, err := DirectoryFD(root, item.Path, false)
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		var stat unix.Stat_t
		if err = unix.Fstat(fd, &stat); err == nil && stat.Uid == uid {
			err = unix.Fchown(fd, -1, gid)
		}
		unix.Close(fd)
		failed = errors.Join(failed, err)
	}
	return failed
}

func stageFile(root int, item Change, src io.Reader) error {
	parent, err := DirectoryFD(root, path.Dir(item.Path), true)
	if err != nil {
		return err
	}
	defer unix.Close(parent)
	fd, err := unix.Openat(parent, path.Base(item.Path), unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), item.Path)
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(io.MultiWriter(f, h), src)
	if err != nil {
		return err
	}
	if size != item.After.Bytes || hex.EncodeToString(h.Sum(nil)) != item.After.Hash {
		return Changed
	}
	if err = f.Chmod(os.FileMode(item.After.Mode)); err != nil {
		return err
	}
	ts := unix.NsecToTimeval(time.Unix(item.After.Modified, 0).UnixNano())
	if err = unix.Futimes(fd, []unix.Timeval{ts, ts}); err != nil {
		return err
	}
	return f.Sync()
}

// An exchange retains the displaced inode, including its mode and times.
// Creation and undo of a creation always refuse to overwrite a new file.
func switchFile(home, backup int, item Change, undo bool) error {
	live, err := DirectoryFD(home, path.Dir(item.Path), !undo)
	if err != nil {
		return err
	}
	defer unix.Close(live)
	saved, err := DirectoryFD(backup, path.Dir(item.Path), false)
	if err != nil {
		return err
	}
	defer unix.Close(saved)
	name := path.Base(item.Path)
	from, to := saved, live
	source, target := item.After, item.Before
	if undo {
		from, to = live, saved
	}
	exchange := item.Action == "replace"
	a, err := stampAt(from, name)
	if err != nil || a != source {
		return Changed
	}
	b, err := stampAt(to, name)
	if err != nil || b != target {
		return Changed
	}
	if err = system.MoveFile(from, to, name, exchange); err != nil {
		return err
	}
	// A writer could have won the race between the check and exchange.
	// Never silently accept the wrong displaced version.
	a, e1 := stampAt(from, name)
	b, e2 := stampAt(to, name)
	if e1 != nil || e2 != nil || a != target || b != source {
		// If a concurrent application has already changed the new version,
		// keep both inodes available instead of overwriting those changes.
		if e2 == nil && b == source {
			return errors.Join(Changed, system.MoveFile(to, from, name, exchange))
		}
		return Changed
	}
	return nil
}

// syncFolders makes all switches durable, once per folder. A power cut before
// that leaves some files old and some new, and the undo list covers both.
func syncFolders(home, backup int, edits []Change) error {
	done := map[string]bool{}
	for _, item := range edits {
		dir := path.Dir(item.Path)
		if done[dir] {
			continue
		}
		done[dir] = true
		for _, root := range []int{home, backup} {
			fd, err := DirectoryFD(root, dir, false)
			if err != nil {
				return err
			}
			err = unix.Fsync(fd)
			unix.Close(fd)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func makeRestoreDir(home int, item Change) error {
	parent, err := DirectoryFD(home, path.Dir(item.Path), true)
	if err != nil {
		return err
	}
	defer unix.Close(parent)
	name := path.Base(item.Path)
	if err = unix.Mkdirat(parent, name, 0700); err == unix.EEXIST {
		return Changed
	} else if err != nil {
		return err
	}
	dir, err := DirectoryFD(parent, name, false)
	if err != nil {
		return err
	}
	defer unix.Close(dir)
	if err = unix.Fchmod(dir, item.After.Mode); err != nil {
		return err
	}
	return unix.Fsync(parent)
}

// unstage gives back the space of new files that nobody will use. The account
// may have stopped the restore because it is full.
func unstage(backup int, items []Change) {
	for _, item := range items {
		for p, flags := item.Path, 0; p != "."; p, flags = path.Dir(p), unix.AT_REMOVEDIR {
			parent, err := DirectoryFD(backup, path.Dir(p), false)
			if err != nil {
				continue
			}
			err = unix.Unlinkat(parent, path.Base(p), flags)
			unix.Close(parent)
			if err != nil && err != unix.ENOENT {
				break
			}
		}
	}
}

func ApplyFiles(home int, folder string, plan Plan, src io.Reader, overwrite, undo bool) error {
	if !system.Single(folder) || !strings.HasPrefix(folder, UndoPrefix) {
		return refuse.Invalid
	}
	if !undo {
		if err := unix.Mkdirat(home, folder, 0700); err != nil {
			return err
		}
	}
	backup, err := DirectoryFD(home, folder, false)
	if err != nil {
		return err
	}
	defer unix.Close(backup)
	if !undo {
		if err := unix.Fchmod(backup, 0700); err != nil {
			return err
		}
	}
	pending := map[string]Change{}
	var edits []Change
	var dirs []Change
	for _, item := range plan.Items {
		if !system.ExactPath(item.Path) || (strings.HasPrefix(item.Path, UndoPrefix) || ManagedMailPath(item.Path)) && item.Action != "skip" {
			return refuse.Invalid
		}
		if item.Action == "mkdir" && !undo {
			if current, e := stamp(home, item.Path); e != nil || current.Hash != "" {
				return Changed
			}
			dirs = append(dirs, item)
			continue
		}
		if !item.selected(overwrite) {
			continue
		}
		live, err := stamp(home, item.Path)
		if err == UnsafeTarget {
			return Changed // It was an ordinary file in the review.
		}
		if err != nil {
			return err
		}
		if undo {
			if live == item.Before {
				continue
			}
			old, err := stamp(backup, item.Path)
			if err != nil || live != item.After || old != item.Before {
				return Changed
			}
		} else if live != item.Before {
			return Changed
		}
		pending[item.Path] = item
		edits = append(edits, item)
	}
	if !undo {
		ready := false
		defer func() {
			if !ready {
				unstage(backup, edits)
			}
		}()
		err = WalkSelection(src, plan.Source, func(p string, h *tar.Header, data io.Reader) error {
			item, ok := pending[p]
			if !ok {
				return nil
			}
			if h.Typeflag != tar.TypeReg {
				return refuse.Invalid
			}
			delete(pending, p)
			return stageFile(backup, item, data)
		})
		if err != nil {
			return err
		}
		if len(pending) > 0 {
			return refuse.Invalid
		}
		slices.SortFunc(dirs, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
		for _, dir := range dirs {
			if err = makeRestoreDir(home, dir); err != nil {
				return err
			}
		}
		ready = true
	}
	switched := 0
	for err == nil && switched < len(edits) {
		if err = switchFile(home, backup, edits[switched], undo); err == nil {
			switched++
		}
	}
	if err == nil {
		err = syncFolders(home, backup, edits)
	}
	if err == nil {
		return nil
	}
	for _, item := range slices.Backward(edits[:switched]) {
		err = errors.Join(err, switchFile(home, backup, item, !undo))
	}
	return fmt.Errorf("restore interrupted: %w", err)
}
