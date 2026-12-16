//go:build !linux

package vm

func getPriority(int) (int, error) { return 0, unsupported("get_priority") }

func setPriority(int, int) error { return unsupported("set_priority") }
