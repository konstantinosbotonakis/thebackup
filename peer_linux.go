package main

import (
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

func peer(c *net.UnixConn) (uint32, error) {
	conn, err := c.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *syscall.Ucred
	var inner error
	err = conn.Control(func(fd uintptr) {
		cred, inner = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	if err != nil || inner != nil || cred == nil {
		return 0, denied
	}
	return cred.Uid, nil
}

// Do not leave an import client running after the service dies.
func accountProcess(cred *syscall.Credential) *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Credential: cred, Pdeathsig: syscall.SIGKILL}
}

func hookFileSafe(fd int) bool {
	_, err := unix.Fgetxattr(fd, "security.capability", nil)
	return err == unix.ENODATA || err == unix.ENOTSUP
}
