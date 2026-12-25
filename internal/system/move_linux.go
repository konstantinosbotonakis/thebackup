package system

import (
	"golang.org/x/sys/unix"
)

func MoveFile(from, to int, name string, exchange bool) error {
	flags := uint(unix.RENAME_NOREPLACE)
	if exchange {
		flags = unix.RENAME_EXCHANGE
	}
	return unix.Renameat2(from, name, to, name, flags)
}
