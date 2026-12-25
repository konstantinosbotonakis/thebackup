package main

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const undoPrefix = ".thebackup-undo-"

var changed = errors.New("files changed since review")
var unsafeTarget = errors.New("unsupported file or link")

type fileStamp struct {
	Hash     string
	Bytes    int64
	Mode     uint32
	Modified int64
}

type fileChange struct {
	Path          string
	Before, After fileStamp
	Action        string
}

type filePlan struct {
	Source Node
	Items  []fileChange
}

func (item fileChange) selected(overwrite bool) bool {
	return item.Action == "create" || item.Action == "replace" && overwrite
}

// Each path component is opened relative to its pinned parent. A symlink
// is never followed, including one introduced between review and restore.
func directoryFD(root int, dir string, create bool) (int, error) {
	fd, err := unix.Dup(root)
	if err != nil {
		return -1, err
	}
	if dir == "." {
		return fd, nil
	}
	for _, part := range strings.Split(dir, "/") {
		if !single(part) {
			unix.Close(fd)
			return -1, invalid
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
		return fileStamp{}, unsafeTarget
	}
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return fileStamp{}, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	if err = unix.Fstat(fd, &stat); err != nil {
		return fileStamp{}, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Nlink != 1 || stat.Uid != uint32(os.Geteuid()) {
		return fileStamp{}, unsafeTarget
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
		return fileStamp{}, changed
	}
	return fileStamp{hex.EncodeToString(h.Sum(nil)), size, uint32(info.Mode().Perm()), info.ModTime().Unix()}, nil
}

func stamp(root int, p string) (fileStamp, error) {
	if !validPath(p) {
		return fileStamp{}, invalid
	}
	fd, err := directoryFD(root, path.Dir(p), false)
	if err == unix.ENOENT {
		return fileStamp{}, nil
	}
	if err == unix.ELOOP || err == unix.ENOTDIR {
		return fileStamp{}, unsafeTarget
	}
	if err != nil {
		return fileStamp{}, err
	}
	defer unix.Close(fd)
	return stampAt(fd, path.Base(p))
}

func walkSelection(src io.Reader, n Node, visit func(string, *tar.Header, io.Reader) error) error {
	selected := strings.TrimPrefix(n.Path, "/")
	if !validPath(selected) || !homePath(selected) {
		return invalid
	}
	if n.Type == "file" && selected != "homedir" {
		return visit(strings.TrimPrefix(selected, "homedir/"), &tar.Header{Typeflag: tar.TypeReg, Size: n.Size, Mode: int64(n.Mode), ModTime: n.Modified}, src)
	}
	if n.Type != "dir" {
		return invalid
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
		if !safeName(name) || !strings.HasPrefix(name, selected+"/") {
			return invalid
		}
		rel := strings.TrimPrefix(name, "homedir/")
		if err = visit(rel, h, tr); err != nil {
			return err
		}
	}
}

// Paths relative to the account home. Dovecot owns message indexes and
// cPanel owns credentials, quota data and the cached mailbox inventory.
func managedMailPath(p string) bool {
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

func previewFiles(root int, src io.Reader, n Node) (filePlan, error) {
	plan := filePlan{Source: n}
	seen := map[string]bool{}
	mailSkipped := false
	err := walkSelection(src, n, func(p string, h *tar.Header, data io.Reader) error {
		if seen[p] {
			return invalid
		}
		// Report once, without listing private addresses in the file preview.
		if managedMailPath(p) {
			if !mailSkipped {
				plan.Items = append(plan.Items, fileChange{Path: "mail", Action: "skip"})
				mailSkipped = true
			}
			return nil
		}
		seen[p] = true
		// The plan is JSON, which cannot hold every name. Copies and full
		// recoveries still bring these files back.
		if !validPath(p) {
			plan.Items = append(plan.Items, fileChange{Path: shownName(p), Action: "skip"})
			return nil
		}
		item := fileChange{Path: p, Action: "skip"}
		if !strings.HasPrefix(p, undoPrefix) && (h.Typeflag == tar.TypeReg || h.Typeflag == tar.TypeDir) {
			before, err := stamp(root, p)
			if err != nil && !errors.Is(err, unsafeTarget) {
				return err
			}
			item.Before = before
			switch {
			case err != nil:
			case h.Typeflag == tar.TypeDir:
				if before.Hash == "" {
					item.Action = "mkdir"
					item.After.Mode = uint32(h.Mode)&0755 | 0700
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
	return plan, err
}

func stageFile(root int, item fileChange, src io.Reader) error {
	parent, err := directoryFD(root, path.Dir(item.Path), true)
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
		return changed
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
func switchFile(home, backup int, item fileChange, undo bool) error {
	live, err := directoryFD(home, path.Dir(item.Path), !undo)
	if err != nil {
		return err
	}
	defer unix.Close(live)
	saved, err := directoryFD(backup, path.Dir(item.Path), false)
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
		return changed
	}
	b, err := stampAt(to, name)
	if err != nil || b != target {
		return changed
	}
	if err = moveFile(from, to, name, exchange); err != nil {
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
			return errors.Join(changed, moveFile(to, from, name, exchange))
		}
		return changed
	}
	if syncErr := errors.Join(unix.Fsync(to), unix.Fsync(from)); syncErr != nil {
		return errors.Join(syncErr, moveFile(to, from, name, exchange))
	}
	return nil
}

func makeRestoreDir(home int, item fileChange) error {
	parent, err := directoryFD(home, path.Dir(item.Path), true)
	if err != nil {
		return err
	}
	defer unix.Close(parent)
	name := path.Base(item.Path)
	if err = unix.Mkdirat(parent, name, 0700); err == unix.EEXIST {
		return changed
	} else if err != nil {
		return err
	}
	dir, err := directoryFD(parent, name, false)
	if err != nil {
		return err
	}
	defer unix.Close(dir)
	if err = unix.Fchmod(dir, item.After.Mode); err != nil {
		return err
	}
	return unix.Fsync(parent)
}

func applyFiles(home int, folder string, plan filePlan, src io.Reader, overwrite, undo bool) error {
	if !single(folder) || !strings.HasPrefix(folder, undoPrefix) {
		return invalid
	}
	if !undo {
		if err := unix.Mkdirat(home, folder, 0700); err != nil {
			return err
		}
	}
	backup, err := directoryFD(home, folder, false)
	if err != nil {
		return err
	}
	defer unix.Close(backup)
	if !undo {
		if err := unix.Fchmod(backup, 0700); err != nil {
			return err
		}
	}
	pending := map[string]fileChange{}
	var edits []fileChange
	var dirs []fileChange
	for _, item := range plan.Items {
		if !validPath(item.Path) || (strings.HasPrefix(item.Path, undoPrefix) || managedMailPath(item.Path)) && item.Action != "skip" {
			return invalid
		}
		if item.Action == "mkdir" && !undo {
			if current, e := stamp(home, item.Path); e != nil || current.Hash != "" {
				return changed
			}
			dirs = append(dirs, item)
			continue
		}
		if !item.selected(overwrite) {
			continue
		}
		live, err := stamp(home, item.Path)
		if err != nil {
			return err
		}
		if undo {
			if live == item.Before {
				continue
			}
			old, err := stamp(backup, item.Path)
			if err != nil || live != item.After || old != item.Before {
				return changed
			}
		} else if live != item.Before {
			return changed
		}
		pending[item.Path] = item
		edits = append(edits, item)
	}
	if !undo {
		err = walkSelection(src, plan.Source, func(p string, h *tar.Header, data io.Reader) error {
			item, ok := pending[p]
			if !ok {
				return nil
			}
			if h.Typeflag != tar.TypeReg {
				return invalid
			}
			delete(pending, p)
			return stageFile(backup, item, data)
		})
		if err != nil {
			return err
		}
		if len(pending) > 0 {
			return invalid
		}
		slices.SortFunc(dirs, func(a, b fileChange) int { return strings.Compare(a.Path, b.Path) })
		for _, dir := range dirs {
			if err = makeRestoreDir(home, dir); err != nil {
				return err
			}
		}
	}
	for i, item := range edits {
		if err := switchFile(home, backup, item, undo); err != nil {
			for k := i - 1; k >= 0; k-- {
				if rollback := switchFile(home, backup, edits[k], !undo); rollback != nil {
					err = errors.Join(err, rollback)
				}
			}
			return fmt.Errorf("restore interrupted: %w", err)
		}
	}
	return nil
}
