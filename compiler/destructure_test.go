package compiler

import (
	"strings"
	"testing"
)

func TestDestructuringChecks(t *testing.T) {
	for _, src := range []string{
		// tuples keep their element types
		`const t: [number, string] = [1, "a"]; const [n, s] = t; const m: number = n; const u: string = s;`,
		`const [n, s] = [1, "a"]; const m: number = n; const u: string = s;`,
		`const t: [number, string, boolean] = [1, "a", true]; const [n, ...r] = t; const q: [string, boolean] = r;`,
		`const [[a, b], [c]] = [[1, 2], [3]]; const x: number = a + b + c;`,
		// an array gives T | null, a default gives T, rest gives T[]
		`const xs: number[] = [1]; const [a, b] = xs; const c: number | null = a; const d: number | null = b;`,
		`const xs: number[] = [1]; const [a = 0, b = 2] = xs; const c: number = a + b;`,
		`const xs: number[] = [1]; const [a, ...r] = xs; const q: number[] = r;`,
		`const xs: readonly number[] = [1]; const [a = 0] = xs; const q: number = a;`,
		`const xs: number[][] = [[1]]; const [[a, b] = [0, 0]] = xs; const q: number = a ?? 0;`,
		// objects
		`interface P { x: number; y?: string } const p: P = { x: 1 }; const { x, y } = p; const a: number = x; const b: string | null = y;`,
		`interface P { x: number; y?: string } const p: P = { x: 1 }; const { y = "d" } = p; const b: string = y;`,
		`interface P { x: number; y: number } const p: P = { x: 1, y: 2 }; const { x: a, ...r } = p; const q: number = r.y;`,
		`class C { a = 1; b = "s"; private c = 2 } const { a, ...r } = new C(); const q: string = r.b;`,
		`const { a: [h, ...t], b: { c } } = { a: [1, 2], b: { c: "s" } }; const q: string = c;`,
		// parameters, loops, assignment
		`function f({ x, y }: { x: number; y: number }): number { return x + y; }`,
		`const g = ([a, b]: [number, string]) => a; const n: number = g([1, "a"]);`,
		`const xs: number[] = [1]; xs.forEach((v) => { const [a] = [v]; });`,
		`const m = new Map<string, number>(); for (const [k, v] of m) { const a: string = k; const b: number = v; }`,
		`const ps: { id: number }[] = []; for (const { id } of ps) { const a: number = id; }`,
		`let a = 1; let b = 2; [a, b] = [b, a]; ({ a } = { a: 3 });`,
		`const o = { x: 0 }; const xs = [0]; [o.x, xs[0]] = [1, 2];`,
		`class C { constructor({ a }: { a: number }) {} }`,
		`let [a, b] = [1, 2]; a = 5; b = 6;`,
	} {
		if got := checkSrc(t, src); got != "" {
			t.Errorf("%s\n  %s", src, got)
		}
	}
}

func TestDestructuringRejects(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`const [a, b, c] = [1, 2];`, "a.tsv:1:14: the tuple [number, number] has no element at index 2"},
		{`const [a = 1] = [5];`, "a.tsv:1:12: this element of the tuple [number] is always present, so its default would never be used"},
		{`const xs = [1]; const [a] = xs; const n: number = a;`, "a.tsv:1:51: cannot assign a value of type number | null to \"n\" of type number"},
		{`const [a] = 5;`, "a.tsv:1:7: cannot destructure a value of type number as an array: only arrays and tuples can be"},
		{`const n: number[] | null = null; const [a] = n;`, "a.tsv:1:40: cannot destructure a value of type null: it may be null; check it first"},
		{`const xs: number[][] = [[1]]; const [[a, b]] = xs;`, "a.tsv:1:38: cannot destructure a value of type number[] | null: it may be null; give the element a default, e.g. '[[a, b] = [0, 0]]', or destructure it in a separate step"},
		{`const o = { x: 1 }; const { y } = o;`, "a.tsv:1:29: property 'y' does not exist on type { x: number }"},
		{`interface P { x: number } const p: P = { x: 1 }; const { x = 2 } = p;`, "a.tsv:1:62: \"x\" is not optional in P, so its default would never be used; declare it optional ('x?: T') or drop the default"},
		{`interface P { x: number | null } const p: P = { x: 1 }; const { x = 2 } = p;`, "a.tsv:1:69: \"x\" is not optional in P, so its default would never be used; declare it optional ('x?: T') or drop the default"},
		{`const u: { a: number } | { b: number } = { a: 1 }; const { a } = u;`, "a.tsv:1:58: cannot destructure the union { a: number } | { b: number }; narrow it to one type first"},
		{`const { ...r } = 5;`, "a.tsv:1:7: cannot take the rest of number: only objects and class instances have one"},
		{`class C { private a = 1 } const { a } = new C();`, "a.tsv:1:35: property 'a' is private and only accessible within class 'C'"},
		{`let [a, b] = [1, 2]; a = "x";`, "a.tsv:1:26: cannot assign a value of type string to \"a\" of type number"},
		{`const [a] = [1]; a = 2;`, "a.tsv:1:18: cannot assign to constant \"a\""},
		{`const [a, a] = [1, 2];`, "a.tsv:1:11: \"a\" is already declared in this scope"},
		{`if (true) const [a] = [1];`, "a.tsv:1:17: a declaration cannot be the body of 'if', 'while' or 'for'; use a block"},
		{`let a = 1; let b = "x"; [a, b] = [b, a];`, "a.tsv:1:26: cannot assign a value of type string to \"a\" of type number"},
	} {
		if got := checkSrcAny(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestDestructuringParseErrors(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`const [a, ...r, b] = xs`, "a.tsv:1:15: a rest element must be the last in a pattern"},
		{`const [a, ...r = []] = xs`, "a.tsv:1:11: a rest element cannot have a default value"},
		{`const { a, ...[b] } = o`, "a.tsv:1:15: the rest of an object pattern must be a name"},
		{`const [a, b]`, "a.tsv:1:13: a destructuring declaration must be initialized with '=', found end of file"},
		{`const { "a-b" } = o`, "a.tsv:1:15: expected ':' after property 'a-b' in the pattern, found '}'"},
		{`const [1] = o`, "a.tsv:1:8: expected 'identifier', found number literal 1"},
		{`function f({ a }?: P): void {}`, "a.tsv:1:12: a destructured parameter cannot be optional or have a default value; give its fields defaults inside the pattern"},
		{`function f(...[a]: number[]): void {}`, "a.tsv:1:15: a rest parameter cannot be destructured; take the array and destructure it in the body"},
		{`class C { constructor(public [a]: number[]) {} }`, "a.tsv:1:30: a constructor parameter property cannot be destructured"},
	} {
		if got := parseErr(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestDestructuringLowersToFlatStatements(t *testing.T) {
	f := parseOK(t, "const [a, [b, c]] = v\nlet { x, y: { z } } = w")
	var names []string
	for _, s := range f.Stmts {
		names = append(names, s.(*VarDecl).Name)
	}
	eq(t, names, []string{"%d1", "a", "%n2", "b", "c", "%d3", "x", "%n4", "z"})
	// the hidden source is evaluated once, before every name
	if f.Stmts[0].(*VarDecl).Shape == nil {
		t.Error("the source has no pattern shape")
	}
}

func TestDestructuringIsNotAnArrayLiteral(t *testing.T) {
	// an array or object literal statement keeps parsing as one
	parseOK(t, "const a = [1, 2]; const o = { x: 1 }; [1, 2].forEach((x) => x); ({ x: 1 })")
	if got := checkSrc(t, `const a = 1; const b = 2; const c = [a, b]; const o = { a, b };`); got != "" {
		t.Error(got)
	}
}

// The debugger and the language server see the names of a pattern, never the
// hidden variables the lowering adds.
func TestDestructuringDebugLocalsAndHover(t *testing.T) {
	p := buildOK(t, "function f(xs: number[], { k }: { k: number }): number {\n  const [a = 1, b = 2] = xs\n  return a + b + k\n}\nconsole.log(f([1], { k: 1 }))\n")
	var names []string
	for _, fn := range p.Functions {
		if fn.Name != "f" {
			continue
		}
		for _, lv := range fn.Locals {
			names = append(names, lv.Name)
		}
	}
	eq(t, names, []string{"xs", "k", "a", "b"})

	a := analyze(t, "const xs = [1, 2]\nconst [first, second = 3] = xs\nconst { length } = xs\n")
	if a.Err != nil {
		t.Fatal(a.Err)
	}
	for _, c := range []struct {
		line, col int
		want      string
	}{
		{2, 8, "const first: number | null"},
		{2, 15, "const second: number"},
		{3, 9, "const length: number"},
	} {
		if h, ok := a.Hover(c.line, c.col); !ok || !strings.Contains(h.Text, c.want) {
			t.Errorf("hover %d:%d = %q (%v), want %q", c.line, c.col, h.Text, ok, c.want)
		}
	}
	for _, s := range a.Symbols() {
		if isHidden(s.Name) {
			t.Errorf("hidden symbol %q listed", s.Name)
		}
	}
}

func TestDestructuredParameterSignature(t *testing.T) {
	a := analyze(t, "function area({ w, h = 2 }: { w: number; h?: number }, [a, ...r]: number[]): number { return w * h }\narea({ w: 1 }, [1])\n")
	if a.Err != nil {
		t.Fatal(a.Err)
	}
	h, ok := a.Hover(2, 2)
	if !ok || !strings.Contains(h.Text, "function area({ w, h = 2 }: ") || !strings.Contains(h.Text, ", [a, ...r]: number[]): number") {
		t.Errorf("hover = %q (%v)", h.Text, ok)
	}
}
