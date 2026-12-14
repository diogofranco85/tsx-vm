//go:build unix

package compiler

import (
	"os"
	"syscall"
)

// ownedByMe reports whether the file belongs to the current user (or to root,
// which owns system-wide installs and is not an attacker's identity).
func ownedByMe(st os.FileInfo) bool {
	s, ok := st.Sys().(*syscall.Stat_t)
	return !ok || int(s.Uid) == os.Getuid() || s.Uid == 0
}
