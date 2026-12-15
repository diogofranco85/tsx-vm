package compiler

import "testing"

func TestSpreadParses(t *testing.T) {
	f := parseOK(t, `const ys = [...xs, 1, ...f(2)]`)
	lit := f.Stmts[0].(*VarDecl).Value.(*ArrayLit)
	if len(lit.Elems) != 3 {
		t.Fatalf("got %d elements", len(lit.Elems))
	}
	if _, ok := lit.Elems[0].(*Spread); !ok {
		t.Errorf("first element is %T", lit.Elems[0])
	}
	if _, ok := lit.Elems[1].(*Spread); ok {
		t.Error("second element is a spread")
	}
}

func TestSpreadChecks(t *testing.T) {
	for _, src := range []string{
		`const xs = [1]; const ys = [...xs, 2]; const n: number = ys[0];`,
		`const a: (number | string)[] = [...[1], "x"];`,
		`const s = [..."ab"]; const c: string = s[0];`,
		`const t: [number, string] = [1, "a"]; const u = [...t];`,
		`const m = new Map<string, number>(); const e = [...m]; const k: string = e[0][0];`,
		`const q = new Set<number>(); const e = [...q, ...q];`,
		`const e: number[] = []; const f = [...e, ...[...e]];`,
		`const e: number[] = []; const f = [...[...e]];`,
		`function cp<T>(l: T[]): T[] { return [...l]; } const z = cp([1]);`,
		`const r: readonly number[] = [1]; const c = [...r, 2];`,
	} {
		if got := checkSrc(t, src); got != "" {
			t.Errorf("%s\n  %s", src, got)
		}
	}
}

func TestSpreadRejects(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`const n = 1; const ys = [...n];`, "a.tsv:1:29: cannot spread number: only arrays, tuples, strings and iterables can be spread"},
		{`function g(n: number[] | null): void { const ys = [...n]; }`, "a.tsv:1:55: cannot spread number[] | null: only arrays, tuples, strings and iterables can be spread"},
		{`const xs = [1]; const ys = [...xs, "a"];`, "a.tsv:1:36: array elements must share one type: found string after number; annotate the array to mix them"},
		{`const xs = ["a"]; const ys: number[] = [...xs];`, "a.tsv:1:44: cannot spread string[] into an array of number: its elements are string"},
		{`const xs = [1]; const t: [number, number] = [...xs, 1];`, "a.tsv:1:46: cannot spread into the tuple [number, number]; spread into an array instead"},
	} {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}
