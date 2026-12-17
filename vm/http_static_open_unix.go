//go:build unix

package vm

import "syscall"

// staticOpenFlags: read-only, never block on a FIFO swapped in after the
// check, never follow a final symlink (the path is already resolved).
const staticOpenFlags = syscall.O_RDONLY | syscall.O_NONBLOCK | syscall.O_NOFOLLOW
