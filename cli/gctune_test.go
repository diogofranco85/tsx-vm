package main

import (
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"
)

func gcPercent() int {
	p := debug.SetGCPercent(100)
	debug.SetGCPercent(p)
	return p
}

func TestCompileGCIsRestored(t *testing.T) {
	t.Setenv("GOGC", "")
	t.Setenv("GOMEMLIMIT", "")
	before := gcPercent()
	restore := compileGC()
	if got := gcPercent(); got != compileGCPercent {
		t.Errorf("while compiling: GC percent %d, want %d", got, compileGCPercent)
	}
	restore()
	if got := gcPercent(); got != before {
		t.Errorf("after compiling: GC percent %d, want %d", got, before)
	}
}

func TestExplicitGOGCWins(t *testing.T) {
	t.Setenv("GOGC", "50")
	before := gcPercent()
	defer compileGC()()
	if got := gcPercent(); got != before {
		t.Errorf("GC percent changed to %d despite GOGC", got)
	}
}

// `tsv run` puts the GC back before the VM starts the program.
func TestRunRestoresGCBeforeTheVM(t *testing.T) {
	t.Setenv("GOGC", "")
	before := gcPercent()
	var seen int
	beforeVM = func() { seen = gcPercent() }
	defer func() { beforeVM = func() {} }()
	main := filepath.Join(t.TempDir(), "main.tsv")
	if err := os.WriteFile(main, []byte("console.log(1)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"run", "--no-cache", main}); err != nil {
		t.Fatal(err)
	}
	if seen != before {
		t.Errorf("the VM started with GC percent %d, want %d", seen, before)
	}
}
