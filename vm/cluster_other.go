//go:build !linux

package vm

import (
	"syscall"
)

// reusePortControl: no SO_REUSEPORT here, so workers cannot share a port.
func reusePortControl(network, address string, c syscall.RawConn) error { return nil }

func prepareFD(fd int) {}

func closeOnExec(fd int) {}

func selfExe(exe string) string { return exe }
