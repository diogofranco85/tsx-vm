//go:build !linux

package vm

// errnoTable has no names off Linux: an OsError then carries code "EIO".
func errnoTable() map[string]float64 { return nil }
