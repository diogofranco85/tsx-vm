package vm_test

import (
	"io"
	"testing"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
)

// BenchmarkFastLoop times the plain interpreter loop on a call-heavy program
// (fib) and a numeric loop. Stage 24 added the BREAK case to that loop; the
// numbers recorded in spec/debug.md come from running this before and after.
func BenchmarkFastLoop(b *testing.B) {
	for name, src := range map[string]string{
		"fib": `function fib(n: number): number { if (n < 2) { return n } return fib(n - 1) + fib(n - 2) }
console.log(fib(27))`,
		"loop": `let s = 0
for (let i = 0; i < 3000000; i++) { s = s + i % 7 }
console.log(s)`,
	} {
		p, err := compiler.Build(src, "b.tsv")
		if err != nil {
			b.Fatal(err)
		}
		b.Run(name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if err := vm.Run(p, io.Discard, io.Discard); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
