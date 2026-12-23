//go:build !linux

package main

import "net"

func peer(*net.UnixConn) (uint32, error) { return 0, denied }
