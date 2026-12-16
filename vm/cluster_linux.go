//go:build linux

package vm

import (
	"os"
	"syscall"
)

// reusePortControl sets SO_REUSEPORT on a listening socket, so the kernel
// balances connections among the processes of a cluster that bind the same port.
func reusePortControl(network, address string, c syscall.RawConn) error {
	var serr error
	if err := c.Control(func(fd uintptr) {
		serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, soReusePort, 1)
	}); err != nil {
		return err
	}
	return serr
}

// soReusePort is Linux's SO_REUSEPORT (the syscall package does not name it).
const soReusePort = 0xf

func prepareFD(fd int) { syscall.SetNonblock(fd, true) }

func closeOnExec(fd int) { syscall.CloseOnExec(fd) }

// selfExe is how a worker is started: /proc/self/exe is the very inode of
// this process (a replaced or deleted binary on disk changes nothing).
func selfExe(exe string) string {
	if _, err := os.Stat("/proc/self/exe"); err == nil {
		return "/proc/self/exe"
	}
	return exe
}
