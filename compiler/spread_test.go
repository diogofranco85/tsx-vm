package compiler

import (
	"fmt"
	"testing"
)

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

func TestObjectSpreadParses(t *testing.T) {
	f := parseOK(t, `const o = { a: 1, ...p, b, ...q(1), }`)
	lit := f.Stmts[0].(*VarDecl).Value.(*ObjectLit)
	var kinds []string
	for _, p := range lit.Props {
		kinds = append(kinds, fmt.Sprint(p.Spread))
	}
	eq(t, kinds, []string{"false", "true", "false", "true"})
	if got := parseErr(t, `const o = { ...p q }`); got != "a.tsv:1:18: expected ',' or '}' in the object literal, found identifier 'q'" {
		t.Errorf("got %s", got)
	}
}

func TestObjectSpreadChecks(t *testing.T) {
	pre := `interface P { x: number; y: number }
interface O { port?: number; host: string }
class U { id: number = 1; private s: string = "s"; greet(): string { return "" } }
function mp(): P | null { return null }
const p: P = { x: 1, y: 2 }
`
	for _, src := range []string{
		`const a: P = { ...p }`,
		`const a = { ...p, z: "s" }; const s: string = a.z; const n: number = a.x;`,
		`const a: P = { ...p, x: 3 }`,
		`const a = { ...mp() }; const n: number | null = a.x;`,
		`const a = { x: 0, y: 0, ...mp() }; const n: number = a.x;`,
		`const o: O = { host: "h" }; const a: O = { ...o, port: 1 }`,
		`const o: O = { host: "h" }; const a = { port: "x", ...o }; const n: string | number | null = a.port;`,
		`const a = { ...new U() }; const n: number = a.id;`,
		`function f<T>(t: T): T { const o = { ...t }; return t } f(p)`,
	} {
		if got := checkSrc(t, pre+src); got != "" {
			t.Errorf("%s\n  %s", src, got)
		}
	}
	for _, c := range []struct{ src, want string }{
		{`const a = { ...1 }`, "a.tsv:6:16: cannot spread number: only objects and class instances can be spread into an object"},
		{`const a = { ...[1] }`, "a.tsv:6:16: cannot spread number[]: only objects and class instances can be spread into an object"},
		{`const a = { ..."s" }`, "a.tsv:6:16: cannot spread string: only objects and class instances can be spread into an object"},
		{`const a = { ...new Map<string, number>() }`, "a.tsv:6:16: cannot spread Map<string, number>: instances of library classes cannot be spread"},
		{`function f(u: P | O): void { const a = { ...u } }`, "a.tsv:6:45: cannot spread O | P: a union of object types cannot be spread; narrow it to one type first"},
		{`const a = { x: 0, ...p }`, "a.tsv:6:13: 'x' is specified more than once, so this usage will be overwritten by a later spread"},
		{`const a = { ...new U() }; const g = a.greet`, "a.tsv:6:39: property 'greet' does not exist on type { id: number }"},
		{`const a = { ...new U() }; const g = a.s`, "a.tsv:6:39: property 's' does not exist on type { id: number }"},
		{`const a: P = { ...p, z: 1 }`, "a.tsv:6:22: object literal may only specify known properties: 'z' does not exist in type P"},
		{`const a: P = { x: 1, ...{ z: 1 } }`, "a.tsv:6:14: property 'y' is missing in the object literal; type P requires it"},
		{`const a = { ...p } as const`, "a.tsv:6:13: 'as const' cannot be applied to an object literal with a spread; annotate the type instead"},
		{`function f<T>(t: T): void { const o = { ...t } } f(1)`, "a.tsv:6:44: cannot spread number: only objects and class instances can be spread into an object"},
	} {
		got := checkSrc(t, pre+c.src)
		if got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}
