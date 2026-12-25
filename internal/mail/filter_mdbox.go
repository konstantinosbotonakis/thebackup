package mail

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"thebackup/internal/account"
	"thebackup/internal/files"
	"thebackup/internal/refuse"
	"thebackup/internal/storage"
	"thebackup/internal/system"
)

// mdbox packs unrelated messages in the same file. Removing just the
// folder indexes would still back up the excluded bodies. Rebuild into
// empty storage under the account UID, with no live config or userdb.
func filterMdbox(ctx context.Context, r storage.Repository, tmp, dir string) error {
	live, _, err := account.Identify(r.Name)
	if err != nil || live != r.Identity {
		return refuse.Denied
	}
	work, err := os.MkdirTemp(tmp, "mdbox-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	for _, part := range []string{"home", "source", "output"} {
		if err = os.Mkdir(filepath.Join(work, part), 0700); err != nil {
			return err
		}
	}
	trees := []string{"mailboxes", "storage"}
	for _, part := range trees {
		if err = os.Rename(filepath.Join(dir, part), filepath.Join(work, "source", part)); err != nil {
			return err
		}
	}
	source := filepath.Join(work, "source")
	size, err := checkMdbox(ctx, source, 0, r.UID)
	if err != nil {
		return err
	}
	if err = system.CheckSpace(tmp, size); err != nil {
		return err
	}
	worker, err := spareUser()
	if err != nil {
		return err
	}
	if err = giveTree(work, worker, worker); err != nil {
		return err
	}
	// Any process of the same user can open what the child has open. The child
	// therefore runs as a user that no account has, and the enclosing capture
	// stays root-only while Dovecot updates the detached indexes.
	fd, err := os.Open(work)
	if err != nil {
		return err
	}
	defer fd.Close()
	if err = fd.Chmod(0711); err != nil {
		return err
	}
	const base = "/proc/self/fd/3/"
	command := func(tree string, args ...string) *exec.Cmd {
		opts := []string{"-O", "-o", "mail_driver=mdbox", "-o", "mail_path=" + base + tree, "-o", "mail_home=" + base + "home", "-o", "mailbox_list_layout=fs", "-f", "json"}
		cmd := Command(ctx, Doveadm, append(opts, args...)...)
		cmd.Env = append(cmd.Env, "USER="+r.Name, "HOME="+base+"home", "XDG_CACHE_HOME="+base+"home")
		cmd.ExtraFiles = []*os.File{fd}
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: worker, Gid: worker, Groups: []uint32{}}
		return cmd
	}
	folders := func(tree string) (map[string]bool, error) {
		var raw, diagnostics system.Bounded
		cmd := command(tree, "mailbox", "list", "--no-userdb-lookup")
		cmd.Stdout, cmd.Stderr = &raw, &diagnostics
		var rows []struct{ Mailbox string }
		if cmd.Run() != nil || diagnostics.Len() != 0 || json.Unmarshal(raw.Bytes(), &rows) != nil || rows == nil {
			return nil, refuse.Invalid
		}
		result := make(map[string]bool, len(rows))
		for _, row := range rows {
			if !system.ValidPath(row.Mailbox) || result[row.Mailbox] {
				return nil, refuse.Invalid
			}
			result[row.Mailbox] = true
		}
		return result, nil
	}
	want, err := folders("source")
	if err != nil {
		return err
	}
	omit := map[string]bool{}
	for name := range want {
		if JunkFolder(name, "/") {
			root, _, _ := strings.Cut(name, "/")
			omit[root] = true
			delete(want, name)
		}
	}
	args := []string{"backup", "--no-userdb-lookup"}
	for _, name := range slices.Sorted(maps.Keys(omit)) {
		args = append(args, "-x", name, "-x", name+"/*")
	}
	args = append(args, "-p", "mailbox_list_layout=fs", "mdbox:"+base+"output")
	counts := map[[32]byte]int{}
	verify := func(tree string) error {
		cmd := command(tree, "fetch", "--no-userdb-lookup", "mailbox uid guid size.virtual flags date.received.unixtime", "all")
		var diagnostics system.Bounded
		cmd.Stderr = &diagnostics
		err := EachMessage(cmd, func(row DoveMessage) error {
			if tree == "source" && JunkFolder(row.Mailbox, "/") {
				return nil
			}
			uid, e := strconv.ParseUint(row.UID, 10, 32)
			if e != nil || uid == 0 || !want[row.Mailbox] || row.GUID == "" || row.Size == "" || row.Received == "" {
				return refuse.Invalid
			}
			row.Flags = PersistentMailFlags(row.Flags)
			data, _ := json.Marshal(row)
			key := sha256.Sum256(data)
			if tree == "source" {
				counts[key]++
			} else if counts[key] == 0 {
				return refuse.Invalid
			} else if counts[key] == 1 {
				delete(counts, key)
			} else {
				counts[key]--
			}
			return nil
		})
		if err != nil || diagnostics.Len() != 0 {
			return refuse.Invalid
		}
		return nil
	}
	if err = verify("source"); err != nil {
		return err
	}
	var diagnostics system.Bounded
	backup := command("source", args...)
	backup.Stderr = &diagnostics
	if backup.Run() != nil || diagnostics.Len() != 0 {
		return refuse.Invalid
	}
	got, err := folders("output")
	if err != nil || !maps.Equal(want, got) || verify("output") != nil || len(counts) != 0 {
		return refuse.Invalid
	}
	output := filepath.Join(work, "output")
	if _, err = checkMdbox(ctx, output, worker, worker); err != nil {
		return err
	}
	if err = giveTree(output, r.UID, r.GID); err != nil {
		return err
	}
	for _, part := range trees {
		if err = os.Rename(filepath.Join(output, part), filepath.Join(dir, part)); err != nil {
			return err
		}
	}
	return nil
}

// spareUser finds a user number without a name. systemd leaves this range free.
func spareUser() (uint32, error) {
	for id := 61183; id > 61100; id-- {
		var noUser user.UnknownUserIdError
		var noGroup user.UnknownGroupIdError
		_, u := user.LookupId(strconv.Itoa(id))
		_, g := user.LookupGroupId(strconv.Itoa(id))
		if errors.As(u, &noUser) && errors.As(g, &noGroup) {
			return uint32(id), nil
		}
	}
	return 0, errors.New("no free user number for the mail filter")
}

// giveTree changes the owner of a tree that only root can reach.
func giveTree(root string, uid, gid uint32) error {
	return filepath.WalkDir(root, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(p, int(uid), int(gid))
	})
}

// Never let indexing write through a link from an account package. The
// rebuilt storage must also consist solely of files of the expected user. The
// top folder can have a different owner.
func checkMdbox(ctx context.Context, path string, top, owner uint32) (int64, error) {
	var total int64
	err := filepath.WalkDir(path, func(p string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		st, err := entry.Info()
		if err != nil {
			return err
		}
		stat := st.Sys().(*syscall.Stat_t)
		want := owner
		if p == path {
			want = top
		}
		if stat.Uid != want || !st.IsDir() && (!st.Mode().IsRegular() || stat.Nlink != 1) {
			return files.UnsafeTarget
		}
		if !st.IsDir() {
			total += st.Size()
		}
		return nil
	})
	return total, err
}

// Dovecot can add its attachment classification while reading a message.
// Recent is session state. Require all user flags and keywords to survive.
func PersistentMailFlags(s string) string {
	flags := strings.Fields(s)
	flags = slices.DeleteFunc(flags, func(flag string) bool {
		return flag == "\\Recent" || flag == "$HasAttachment" || flag == "$HasNoAttachment"
	})
	slices.Sort(flags)
	return strings.Join(flags, " ")
}
