package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// mdbox packs unrelated messages in the same file. Removing just the
// folder indexes would still back up the excluded bodies. Rebuild into
// empty storage under the account UID, with no live config or userdb.
func (r Repository) filterMdbox(ctx context.Context, tmp, dir string) error {
	live, _, err := identify(r.Name)
	if err != nil || live != r.Identity {
		return denied
	}
	work, err := os.MkdirTemp(tmp, "mdbox-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	for _, part := range []string{"home", "source", "output"} {
		path := filepath.Join(work, part)
		if err = os.Mkdir(path, 0700); err != nil {
			return err
		}
		if err = os.Chown(path, int(r.UID), int(r.GID)); err != nil {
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
	size, err := r.checkMdbox(ctx, source)
	if err != nil {
		return err
	}
	if err = checkSpace(tmp, size); err != nil {
		return err
	}
	// Only the child gets this descriptor. The enclosing capture stays
	// root-only, including while Dovecot is updating the detached indexes.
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
		cmd := mailCommand(ctx, doveadm, append(opts, args...)...)
		cmd.Env = append(cmd.Env, "USER="+r.Name, "HOME="+base+"home", "XDG_CACHE_HOME="+base+"home")
		cmd.ExtraFiles = []*os.File{fd}
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: r.UID, Gid: r.GID, Groups: []uint32{}}
		return cmd
	}
	folders := func(tree string) (map[string]bool, error) {
		var raw, diagnostics bounded
		cmd := command(tree, "mailbox", "list", "--no-userdb-lookup")
		cmd.Stdout, cmd.Stderr = &raw, &diagnostics
		var rows []struct{ Mailbox string }
		if cmd.Run() != nil || diagnostics.Len() != 0 || json.Unmarshal(raw.Bytes(), &rows) != nil || rows == nil {
			return nil, invalid
		}
		result := make(map[string]bool, len(rows))
		for _, row := range rows {
			if !validPath(row.Mailbox) || result[row.Mailbox] {
				return nil, invalid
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
		if junkFolder(name, "/") {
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
		var diagnostics bounded
		cmd.Stderr = &diagnostics
		err := eachMessage(cmd, func(row doveMessage) error {
			if tree == "source" && junkFolder(row.Mailbox, "/") {
				return nil
			}
			uid, e := strconv.ParseUint(row.UID, 10, 32)
			if e != nil || uid == 0 || !want[row.Mailbox] || row.GUID == "" || row.Size == "" || row.Received == "" {
				return invalid
			}
			row.Flags = persistentMailFlags(row.Flags)
			data, _ := json.Marshal(row)
			key := sha256.Sum256(data)
			if tree == "source" {
				counts[key]++
			} else if counts[key] == 0 {
				return invalid
			} else if counts[key] == 1 {
				delete(counts, key)
			} else {
				counts[key]--
			}
			return nil
		})
		if err != nil || diagnostics.Len() != 0 {
			return invalid
		}
		return nil
	}
	if err = verify("source"); err != nil {
		return err
	}
	var diagnostics bounded
	backup := command("source", args...)
	backup.Stderr = &diagnostics
	if backup.Run() != nil || diagnostics.Len() != 0 {
		return invalid
	}
	got, err := folders("output")
	if err != nil || !maps.Equal(want, got) || verify("output") != nil || len(counts) != 0 {
		return invalid
	}
	output := filepath.Join(work, "output")
	if _, err = r.checkMdbox(ctx, output); err != nil {
		return err
	}
	for _, part := range trees {
		if err = os.Rename(filepath.Join(output, part), filepath.Join(dir, part)); err != nil {
			return err
		}
	}
	return nil
}

// Never let indexing write through a link from an account package. The
// rebuilt storage must also consist solely of that account's own files.
func (r Repository) checkMdbox(ctx context.Context, path string) (int64, error) {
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
		if stat.Uid != r.UID || !st.IsDir() && (!st.Mode().IsRegular() || stat.Nlink != 1) {
			return unsafeTarget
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
func persistentMailFlags(s string) string {
	flags := strings.Fields(s)
	flags = slices.DeleteFunc(flags, func(flag string) bool {
		return flag == "\\Recent" || flag == "$HasAttachment" || flag == "$HasNoAttachment"
	})
	slices.Sort(flags)
	return strings.Join(flags, " ")
}
