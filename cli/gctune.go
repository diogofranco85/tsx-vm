package main

import (
	"math"
	"os"
	"runtime/debug"
)

// While the compiler runs the Go GC is relaxed: it allocates a lot, frees
// little and is short lived, so collecting less often cuts about a third of a
// large build. The soft limit makes the GC work harder again if the heap
// nears it, so a huge project cannot balloon.
const (
	compileGCPercent   = 800
	compileMemoryLimit = 1 << 30
)

// beforeVM is called right before the VM starts; tests use it to see the GC
// setting the program runs under.
var beforeVM = func() {}

// compileGC relaxes the GC for a compile step and returns the function that
// puts it back. The VM has its own heap: --max-memory never depends on this.
// An explicit GOGC or GOMEMLIMIT in the environment wins over each setting.
func compileGC() (restore func()) {
	oldPct, oldLimit, setLimit := -2, int64(math.MaxInt64), false
	if os.Getenv("GOGC") == "" {
		oldPct = debug.SetGCPercent(compileGCPercent)
	}
	if os.Getenv("GOMEMLIMIT") == "" {
		oldLimit, setLimit = debug.SetMemoryLimit(compileMemoryLimit), true
	}
	return func() {
		if oldPct != -2 {
			debug.SetGCPercent(oldPct)
		}
		if setLimit {
			debug.SetMemoryLimit(oldLimit)
		}
	}
}
