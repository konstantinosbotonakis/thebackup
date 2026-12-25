package system

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"

	"thebackup/internal/refuse"
)

func Fits(available, total, need uint64) bool {
	reserve := max(total/20, uint64(1<<30))
	return available >= reserve && available-reserve >= need
}

func CheckSpace(dir string, need int64) error {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return err
	}
	size := uint64(st.Bsize)
	if need < 0 || !Fits(uint64(st.Bavail)*size, uint64(st.Blocks)*size, uint64(need)) || uint64(st.Ffree) < min(uint64(st.Files)/50, 100_000) {
		return refuse.LowSpace
	}
	return nil
}

// guestReserve is extra space that exports started by an account leave for
// the backups of everybody else.
func guestReserve(dir string) int64 {
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil {
		return 0
	}
	return int64(min(max(uint64(st.Blocks)*uint64(st.Bsize)/20, 1<<30), 20<<30))
}

type GuardedFile struct {
	File  *os.File
	left  int
	Guest bool
}

func (g *GuardedFile) Write(p []byte) (int, error) {
	if len(p) > g.left {
		g.left = max(len(p), 8<<20)
		need := int64(g.left)
		if g.Guest {
			need += guestReserve(g.File.Name())
		}
		if err := CheckSpace(g.File.Name(), need); err != nil {
			return 0, err
		}
	}
	g.left -= len(p)
	return g.File.Write(p)
}

// Limit the lifetime of helper processes, including ssh children. The
// process group belongs to this job and is never the caller's group.
func Isolate(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 5 * time.Second
}
