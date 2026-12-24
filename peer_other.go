//go:build !linux

package main

import (
	"net"
	"syscall"
)

func peer(*net.UnixConn) (uint32, error) { return 0, denied }

func accountProcess(cred *syscall.Credential) *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Credential: cred}
}

func hookFileSafe(int) bool { return false }
