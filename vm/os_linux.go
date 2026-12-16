//go:build linux

package vm

import "syscall"

// getPriority is the nice value of pid (0: this process). The raw system call
// answers 20-nice.
func getPriority(pid int) (int, error) {
	raw, err := syscall.Getpriority(syscall.PRIO_PROCESS, pid)
	if err != nil {
		return 0, err
	}
	return 20 - raw, nil
}

func setPriority(pid, prio int) error { return syscall.Setpriority(syscall.PRIO_PROCESS, pid, prio) }
