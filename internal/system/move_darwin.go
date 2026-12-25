package system

import (
	"golang.org/x/sys/unix"
)

func MoveFile(from, to int, name string, exchange bool) error {
	flags := uint32(unix.RENAME_EXCL)
	if exchange {
		flags = unix.RENAME_SWAP
	}
	return unix.RenameatxNp(from, name, to, name, flags)
}
