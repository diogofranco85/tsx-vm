package compiler

import "testing"

// An array literal takes its element type from the one array member of an
// `array | Map` context (TDBC's Params), and nothing else changes: a tuple
// member keeps its old diagnostics.
func TestArrayLiteralInArrayOrMapUnion(t *testing.T) {
	if got := checkSrc(t, `function f(p: (string | number)[] | Map<string, number>): number { return 1 }
function main(): void { f(["a", 1]) }`); got != "" {
		t.Errorf("array | Map must type the literal: %s", got)
	}
	// Unchanged from before: these still fail with the old message.
	for _, src := range []string{
		`const a: [number, number] | string[] = [1, 2]`,
		`const a: number[] | string = ["x", 1]`,
	} {
		if got := checkSrc(t, src); got == "" {
			t.Errorf("%s must stay an error", src)
		}
	}
	got := checkSrc(t, `const a: [number, number] | string[] = [1, 2]`)
	want := `a.tsv:1:40: cannot assign a value of type number[] to "a" of type string[] | [number, number]`
	if got != want {
		t.Errorf("diagnostic changed:\n got  %s\nwant %s", got, want)
	}
}
