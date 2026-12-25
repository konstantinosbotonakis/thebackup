package mail

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"thebackup/internal/files"
	"thebackup/internal/plan"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

var FilterFailed = errors.New("Could not verify the mail folder exclusions. Check the mailbox format, permissions and Dovecot service. No recovery point was published.")

// Only complete top-level names match. For example, keep Projects/Trash
// and Spamhaus, but omit Trash/2025 even if its parent has no messages.
func JunkFolder(name, sep string) bool {
	root, _, _ := strings.Cut(name, sep)
	switch strings.ToLower(root) {
	case "spam", "junk", "trash", "draft", "drafts":
		return true
	}
	return false
}

// Both paths belong to this invocation of pkgacct. Neither a live mailbox
// nor a repository restore tree can be passed in as the disposable stage.
func FilterMail(ctx context.Context, r storage.Repository, tmp, dir string) error {
	if r.Directory != "" || r.UID == 0 || r.GID == 0 || filepath.Dir(tmp) != r.Work || !strings.HasPrefix(filepath.Base(tmp), "capture-") || dir != filepath.Join(tmp, "cpmove-"+r.Name) || system.Private(tmp, true) != nil {
		return refuse.Denied
	}
	if err := storage.CheckSource(tmp, "cpmove-"+r.Name+"/homedir/mail", false); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	mail := filepath.Join(dir, "homedir", "mail")
	domains, err := os.ReadDir(mail)
	if err != nil {
		return err
	}
	// The account's system mailbox shares the root with per-domain trees.
	if err = FilterMailbox(ctx, r, tmp, mail, domains, true); err != nil {
		return err
	}
	for _, d := range domains {
		if !d.IsDir() || !plan.ZoneName(strings.ToLower(d.Name())) {
			continue
		}
		domain := filepath.Join(mail, d.Name())
		users, err := os.ReadDir(domain)
		if err != nil {
			return err
		}
		for _, u := range users {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// cPanel may add symlink aliases. Never traverse them.
			if !u.IsDir() {
				continue
			}
			box := filepath.Join(domain, u.Name())
			entries, err := os.ReadDir(box)
			if err != nil {
				return err
			}
			if err = FilterMailbox(ctx, r, tmp, box, entries, false); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

func FilterMailbox(ctx context.Context, r storage.Repository, tmp, dir string, entries []os.DirEntry, sys bool) error {
	var boxes, storage, maildir bool
	for _, entry := range entries {
		switch entry.Name() {
		case "storage", "mailboxes", "cur", "new":
			if !entry.IsDir() {
				return files.UnsafeTarget
			}
			boxes = boxes || entry.Name() == "mailboxes"
			storage = storage || entry.Name() == "storage"
			maildir = maildir || entry.Name() == "cur" || entry.Name() == "new"
		}
	}
	if boxes != storage || boxes && maildir {
		return refuse.Invalid
	}
	// The root can contain domains alone. Never label an unrecognised
	// nonempty user store as filtered just because no known folder matched.
	if !sys && !boxes && !maildir && len(entries) > 0 {
		return refuse.Invalid
	}
	if boxes {
		if err := filterMdbox(ctx, r, tmp, dir); err != nil {
			return err
		}
	}
	// Drop the detached package's folder caches and quota counters. Dovecot
	// rebuilds them from the retained mail. Never truncate a staged hardlink.
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case name == "subscriptions":
			sep := "."
			if boxes {
				sep = "/"
			}
			if err := FilterSubscriptions(filepath.Join(dir, name), sep); err != nil {
				return err
			}
		case strings.HasPrefix(name, ".") && JunkFolder(name[1:], "."), !entry.IsDir() && mailFolderCache(name):
			// Move aside rather than traversing a folder. The capture cleanup
			// owns everything outside the selected cpmove tree.
			if err := os.Rename(filepath.Join(dir, name), filepath.Join(tmp, "excluded-"+system.Token())); err != nil {
				return err
			}
		}
	}
	return nil
}

func mailFolderCache(name string) bool {
	return name == "maildirsize" || name == "dovecot.list.index" || strings.HasPrefix(name, "dovecot.list.index.") || name == "dovecot.mailbox.log" || strings.HasPrefix(name, "dovecot.mailbox.log.")
}

// Dovecot v2 subscriptions use tabs between folder components. Legacy
// subscriptions use the storage separator. Keep unrelated names intact.
func FilterSubscriptions(path, sep string) error {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 8<<20 {
		return refuse.Invalid
	}
	data, err := os.ReadFile(path)
	if err != nil || bytes.IndexByte(data, 0) >= 0 {
		return refuse.Invalid
	}
	if bytes.HasPrefix(data, []byte("V\t")) {
		if !bytes.HasPrefix(data, []byte("V\t2\n")) {
			return refuse.Invalid
		}
		sep = "\t"
	}
	var kept bytes.Buffer
	for line := range bytes.SplitAfterSeq(data, []byte("\n")) {
		folder := strings.TrimRight(string(line), "\r\n")
		if !JunkFolder(folder, sep) {
			kept.Write(line)
		}
	}
	if kept.Len() == len(data) {
		return nil
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".subscriptions-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	stat := st.Sys().(*syscall.Stat_t)
	if _, err = io.Copy(f, &kept); err == nil && os.Geteuid() == 0 {
		err = f.Chown(int(stat.Uid), int(stat.Gid))
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
