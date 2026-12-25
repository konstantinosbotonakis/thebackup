//go:build !linux

package system

import (
	"net"
	"syscall"

	"thebackup/internal/refuse"
)

func Peer(*net.UnixConn) (uint32, error) { return 0, refuse.Denied }

func AccountProcess(cred *syscall.Credential) *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Credential: cred}
}

func HookFileSafe(int) bool { return false }
