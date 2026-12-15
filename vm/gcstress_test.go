package vm_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
)

// TestExamplesSameOutputCollectingOnEveryAllocation runs every example that
// builds with a collection after each allocation: a missed root would poison a
// live value and change the output. Both runs use the virtual clock: GC stress
// slows the program down, and on the real clock that alone can reorder close
// timers (examples/jobs.tsv), which is not what this test is about.
func TestExamplesSameOutputCollectingOnEveryAllocation(t *testing.T) {
	files, _ := filepath.Glob("../examples/*.tsv")
	run := func(p *vm.Program, every bool) string {
		var out, errOut strings.Builder
		m, err := vm.New(p, &out, &errOut)
		if err != nil {
			t.Fatal(err)
		}
		m.SetClock(vm.NewVirtualClock())
		if every {
			m.SetGCThreshold(1)
		}
		_ = m.Run() // a trap is part of the output being compared
		return out.String() + errOut.String()
	}
	for _, f := range files {
		src, _ := os.ReadFile(f)
		p, err := compiler.Build(string(src), filepath.Base(f))
		if err != nil {
			continue // not buildable (owner's draft files); other tests report it
		}
		if want, got := run(p, false), run(p, true); got != want {
			t.Errorf("%s: output differs under GC stress\nwant %q\ngot  %q", f, want, got)
		}
	}
}
