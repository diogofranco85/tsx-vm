//go:build linux

package vm

import (
	"os"
	"syscall"
)

// waitInfo is the exit code of a finished process (-1 when a signal ended it)
// and that signal's number (0 when it exited by itself).
func waitInfo(st *os.ProcessState) (code, sig int) {
	if ws, ok := st.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return -1, int(ws.Signal())
	}
	return st.ExitCode(), 0
}
