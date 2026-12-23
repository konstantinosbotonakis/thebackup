package main

import (
	"errors"

	"os"
	"os/exec"
	"syscall"
	"time"
)

// Reserve 5% or 1 GiB, whichever is greater. Includes space consumed by
// other jobs while a download is being prepared.
var lowSpace = errors.New("insufficient free space on the staging volume")

func fits(available, total, need uint64) bool {
	reserve := max(total/20, uint64(1<<30))
	return available >= reserve && available-reserve >= need
}

func checkSpace(dir string, need int64) error {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return err
	}
	size := uint64(st.Bsize)
	if need < 0 || !fits(uint64(st.Bavail)*size, uint64(st.Blocks)*size, uint64(need)) {
		return lowSpace
	}
	return nil
}

type guardedFile struct {
	file *os.File
	left int
}

func (g *guardedFile) Write(p []byte) (int, error) {
	if len(p) > g.left {
		g.left = max(len(p), 8<<20)
		if err := checkSpace(g.file.Name(), int64(g.left)); err != nil {
			return 0, err
		}
	}
	g.left -= len(p)
	return g.file.Write(p)
}

// Limit the lifetime of helper processes, including ssh children. The
// process group belongs to this job and is never the caller's group.
func isolate(cmd *exec.Cmd) {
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
