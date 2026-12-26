// Package system reads and writes private files, checks paths and free space,
// and runs work as another Linux user.
package system

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"thebackup/internal/refuse"
)

// A home folder can link anywhere. Every cPanel account links to its logs
// outside the home. A link is only dangerous when something is written through
// it, so callers refuse any entry below one instead of judging where it leads.
func ValidLink(dest string) bool {
	return dest != "" && len(dest) <= 4096 && !strings.Contains(dest, "\x00")
}

func Pause(ctx context.Context) bool { return PauseFor(ctx, time.Second) }

func PauseFor(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func ReadPrivateJSON(file string, v any) error {
	if err := Private(file, false); err != nil {
		return err
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	return ReadJSON(f, v)
}

func Acquire(name string) (*os.File, error) {
	lock, err := os.OpenFile(filepath.Join(DataDir, name), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, refuse.Busy
	}
	return lock, nil
}

func CreateKey(path string) error {
	key, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = key.WriteString(Token() + "\n")
	if err = errors.Join(err, key.Sync(), key.Close()); err != nil {
		// On a full disk only an empty file is left. No repository knows it.
		return errors.Join(err, os.Remove(path))
	}
	return nil
}

var Occupied = errors.New("recovery requires an empty configuration directory and no existing state for the imported accounts")

func SyncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// Bounded keeps the output of a program, up to a limit.
type Bounded struct {
	bytes.Buffer
	Limit int  // Zero means 32 MiB.
	Full  bool // The program sent more, and the rest is missing.
}

func (b *Bounded) Write(p []byte) (int, error) {
	if b.Len()+len(p) > cmp.Or(b.Limit, 32<<20) {
		b.Full = true
		return 0, refuse.TooLarge
	}
	return b.Buffer.Write(p)
}

// ReadFrom replaces the one of the buffer, which knows no limit. A running
// program hands over its output this way.
func (b *Bounded) ReadFrom(r io.Reader) (int64, error) {
	return io.Copy(struct{ io.Writer }{b}, r)
}

func ValidPath(p string) bool { return ExactPath(p) && !strings.ContainsAny(p, "\r\n\\") }

// ExactPath accepts every relative path that JSON carries unchanged. Files in
// a home folder can have line breaks and backslashes in their names.
func ExactPath(p string) bool {
	return fs.ValidPath(p) && p != "." && len(p) <= 4096 && !strings.Contains(p, "\x00")
}

// SafeName accepts every relative name that Linux allows. Old websites have
// names in other encodings, and one of them must not stop a whole recovery.
func SafeName(p string) bool {
	return p != "" && p != "." && p != ".." && len(p) <= 4096 && !strings.Contains(p, "\x00") && !path.IsAbs(p) && path.Clean(p) == p && !strings.HasPrefix(p, "../")
}

func HomePath(p string) bool { return p == "homedir" || strings.HasPrefix(p, "homedir/") }
