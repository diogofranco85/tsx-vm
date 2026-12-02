package compiler

import (
	"strings"
	"testing"
)

// Stage 21 diagnostics carry file, line and column.
func TestFlowDiagnostics(t *testing.T) {
	cases := []struct{ src, want string }{
		{"function* g(): number { yield 1 }", "a.tsv:1:16: function* \"g\" must declare its return type as Generator<T, R, N> or IterableIterator<T>, found number"},
		{"async function* g(): Generator<number, null, null> { yield 1 }", "a.tsv:1:22: async function* \"g\" must declare its return type as AsyncGenerator<T, R, N> or AsyncIterableIterator<T>, found Generator<number, null, null>"},
		{"function f(): void { yield 1 }", "a.tsv:1:22: 'yield' is only allowed directly in the body of a generator function ('function*')"},
		{"function* g(): IterableIterator<number> { yield \"a\" }", "a.tsv:1:49: cannot yield a value of type string from a generator of number"},
		{"function* g(): IterableIterator<number> { yield }", "a.tsv:1:49: 'yield' needs a value on the same line, found '}'"},
		{"function f(): void { for (const x of 5) { } }", "a.tsv:1:38: 'for...of' needs an array, a string or an iterable (a value with an 'iterator()' method), found number"},
		{"async function f(): Promise<void> { for await (const x of [1]) { } }", "a.tsv:1:59: 'for await...of' needs an async iterable (a value with an 'asyncIterator()' method), found number[]"},
		{"function* g(): IterableIterator<number> { const x = () => { yield 1 } }", "a.tsv:1:61: 'yield' is only allowed directly in the body of a generator function ('function*')"},
	}
	for _, c := range cases {
		_, err := Build(c.src, "a.tsv")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s\n got %v\nwant %s", c.src, err, c.want)
		}
	}
}

func TestDeferParsesAsAFinallyAndStaysAName(t *testing.T) {
	// `defer` is a contextual word: a variable called defer still works.
	if _, err := Build("const defer = 1\nconsole.log(defer + 1)", "a.tsv"); err != nil {
		t.Fatal(err)
	}
	f, err := Parse("function f(): void { defer console.log(1)\n console.log(2) }", "a.tsv")
	if err != nil {
		t.Fatal(err)
	}
	try, ok := f.Funcs[0].Body.Stmts[0].(*Try)
	if !ok || try.Finally == nil || len(try.Block.Stmts) != 1 {
		t.Fatalf("defer should become a try/finally over the rest of the block, got %#v", f.Funcs[0].Body.Stmts[0])
	}
}
