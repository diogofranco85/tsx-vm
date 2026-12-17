//go:build !linux

package vm

import "os"

func waitInfo(st *os.ProcessState) (code, sig int) { return st.ExitCode(), 0 }
