package main

import "golang.org/x/sys/unix"

func moveFile(from, to int, name string, exchange bool) error {
	flags := uint32(unix.RENAME_EXCL)
	if exchange {
		flags = unix.RENAME_SWAP
	}
	return unix.RenameatxNp(from, name, to, name, flags)
}
