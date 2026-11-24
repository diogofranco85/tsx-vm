package compiler

import (
	"strings"
	"testing"
)

func TestTryThrowDoWhileShapes(t *testing.T) {
	eq(t, stmts(t, `try { f() } catch (e) { g(e) } finally { h() }`),
		[]string{"(try (block (call f)) catch e (block (call g e)) finally (block (call h)))"})
	eq(t, stmts(t, `try { f() } finally { h() }`), []string{"(try (block (call f)) finally (block (call h)))"})
	eq(t, stmts(t, `try { f() } catch { g() }`), []string{"(try (block (call f)) catch (block (call g)))"})
	eq(t, stmts(t, `try { f() } catch (e: Error) { }`), []string{"(try (block (call f)) catch e:Error (block))"})
	eq(t, stmts(t, `throw new Error("x")`), []string{`(throw <?*compiler.NewExpr>)`})
	eq(t, stmts(t, "do { i++ } while (i < 3)\nf()"), []string{"(do (block (post++ i)) (< i 3))", "(call f)"})
	eq(t, stmts(t, "do f(); while (x)"), []string{"(do (call f) x)"})
}

func TestTupleTypesParse(t *testing.T) {
	f := parseOK(t, `let p: [number, string] = q; let r: [x: number, y: string | null][] = s; let e: [] = u`)
	var got []string
	for _, st := range f.Stmts {
		got = append(got, st.(*VarDecl).Declared.String())
	}
	eq(t, got, []string{"[number, string]", "[number, string | null][]", "[]"})
}

func TestNotSupportedYetMessages(t *testing.T) {
	cases := []struct{ src, want string }{
		{"const ys = [...xs]", "a.tsv:1:13: spread syntax '...' is not supported yet"},
		{"f(...xs)", "a.tsv:1:3: spread syntax '...' is not supported yet"},
		{"const o = { ...p }", "a.tsv:1:13: spread syntax '...' is not supported yet"},
		{"const [a, b] = xs", "a.tsv:1:7: destructuring is not supported yet; declare each variable on its own"},
		{"const { x } = o", "a.tsv:1:7: destructuring is not supported yet; declare each variable on its own"},
		{"function f([a]: number[]): void {}", "a.tsv:1:12: destructuring is not supported yet; take the value as one parameter"},
		{"function f(...xs: number[]): void {}", "a.tsv:1:12: rest parameters are not supported yet"},
		{"function f<T>(x: T): T { return x }", "a.tsv:1:11: generic functions are not supported yet"},
		{"const g = <T>(x: T) => x", "a.tsv:1:11: generic arrow functions are not supported yet"},
		{"class A<T> {}", "a.tsv:1:8: generic classes are not supported yet"},
		{"class A { m<T>(): void {} }", "a.tsv:1:12: generic methods are not supported yet"},
		{"interface I<T> {}", "a.tsv:1:12: generic interfaces are not supported yet"},
		{"type B<T> = T", "a.tsv:1:7: generic type aliases are not supported yet"},
		{"let m: Map<string, number> = x", "a.tsv:1:11: generic types are not supported yet; only 'Array<T>' takes a type argument"},
		{"const a = id<number>(1)", "a.tsv:1:13: type arguments are not supported yet; the types are inferred or annotated"},
		{"const m = new Box<number>()", "a.tsv:1:18: type arguments are not supported yet; the types are inferred or annotated"},
		{"class A { get x(): number { return 1 } }", "a.tsv:1:11: getters and setters are not supported yet; use a method"},
		{"function f(x?: number): void {}", "a.tsv:1:13: optional parameters are not supported yet outside constructors; use 'T | null'"},
		{"let p: [...number[]] = x", "a.tsv:1:9: rest elements in tuple types are not supported yet"},
		{"try { f() }", "a.tsv:1:12: 'try' needs a 'catch' or a 'finally' clause, found end of file"},
		{"throw\nnew Error()", "a.tsv:1:1: 'throw' needs a value on the same line, e.g. 'throw new Error(\"failed\")'"},
		{"do { f() } until (x)", "a.tsv:1:12: expected 'while', found identifier 'until'"},
	}
	for _, c := range cases {
		if got := parseErr(t, c.src); got != c.want {
			t.Errorf("%q\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
	// a < b stays a comparison: '<' starts type arguments only before '('.
	parseOK(t, "const a = 1; const b = 2; console.log(a < b, a < (b), a > b)")
}

func TestExceptionChecks(t *testing.T) {
	ok := []string{
		`throw new Error("x")`,
		`class E extends Error { constructor(m: string) { super(m); this.name = "E" } } throw new E("x")`,
		`try { } catch (e: Error) { console.log(e.message, e.name, e.stack) }`,
		`try { } catch (e) { if (e instanceof RangeError) { const r: RangeError = e; console.log(r.message) } }`,
		`function fail(m: string): never { throw new Error(m) }`,
		`function fail(): never { throw new Error("x") } function f(x: number): number { if (x > 0) { return x } fail() }`,
		`function f(): number { try { return 1 } finally { console.log(1) } }`,
		`function f(): number { try { return 1 } catch { return 2 } }`,
		`function f(x: string | null): number { if (x === null) { throw new Error("n") } return x.length }`,
		`let x: string | null = "a"; try { console.log(1) } catch { console.log(x.length) }`,
		`const e = new Error(); const t = new TypeError("t"); console.log(e.message, t.name)`,
		`class E extends Error {} const e = new E(); const f = new E("m")`,
		`let k = 0; do { k++ } while (k < 3)`,
		`function f(): number { do { return 1 } while (true) }`,
	}
	for _, src := range ok {
		if msg := checkSrc(t, src); msg != "" {
			t.Errorf("%s\n  rejected: %s", src, msg)
		}
	}
	bad := []struct{ src, want string }{
		{`throw "x"`, `a.tsv:1:7: only an Error can be thrown, found string; use 'throw new Error("x")'`},
		{`throw 1`, `a.tsv:1:7: only an Error can be thrown, found number; use 'throw new Error(...)'`},
		{`const e: Error | null = null; throw e`,
			`a.tsv:1:37: 'e' is always null here; assign it a value or use '??' before 'throw'`},
		{`try { } catch (e: string) { }`,
			`a.tsv:1:19: a catch variable can only be annotated as 'Error', found string; narrow it with 'instanceof'`},
		{`try { } catch (e: RangeError) { }`,
			`a.tsv:1:19: a catch variable can only be annotated as 'Error', found RangeError; narrow it with 'instanceof'`},
		{`try { } catch (e) { const e = 1 }`, `a.tsv:1:27: "e" is already declared in this scope`},
		{`try { } catch (e) { const r: RangeError = e }`,
			`a.tsv:1:43: cannot assign a value of type Error to "r" of type RangeError`},
		{`throw new Error("a"); console.log(1)`, `a.tsv:1:23: unreachable code`},
		{`function f(): void { try { throw new Error("a") } finally { } console.log(1) }`, `a.tsv:1:63: unreachable code`},
		{`function fail(): never { throw new Error("x") } fail(); console.log(1)`, `a.tsv:1:57: unreachable code`},
		{`function f(): never { console.log(1) }`, `a.tsv:1:10: function "f" must return a value of type never on every path`},
		{`function f(): number { try { return 1 } catch (e) { console.log(1) } }`,
			`a.tsv:1:10: function "f" must return a value of type number on every path`},
		{`function f(): number { do { if (g()) { break } return 1 } while (true) } function g(): boolean { return true }`,
			`a.tsv:1:10: function "f" must return a value of type number on every path`},
		{`class Error {}`, `a.tsv:1:7: cannot redeclare the built-in class "Error"`},
		{`do { } while (1)`, `a.tsv:1:15: 'do...while' condition must be boolean, found number`},
		{`new Error("a", "b")`, `a.tsv:1:1: the constructor of "Error" expects 0 to 1 argument(s), found 2`},
	}
	for _, c := range bad {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

// TestNarrowingAcrossTry: catch and finally may run after any point of the
// try, so a refinement the try can break does not reach them.
func TestNarrowingAcrossTry(t *testing.T) {
	const decl = `let x: string | null = "a"; function g(): void { x = null } `
	cases := []struct{ src, want string }{
		{decl + `try { x = null; console.log(1) } catch { console.log(x.length) }`,
			`a.tsv:1:114: 'x' is possibly null; check it with '!== null' or use '??' before reading 'length'`},
		{decl + `try { g() } catch { console.log(x.length) }`,
			`a.tsv:1:93: 'x' is possibly null; check it with '!== null' or use '??' before reading 'length'`},
		{decl + `try { x = null } finally { console.log(x.length) }`,
			`a.tsv:1:100: 'x' is possibly null; check it with '!== null' or use '??' before reading 'length'`},
		{decl + `try { } catch { x = null } finally { console.log(x.length) }`,
			`a.tsv:1:110: 'x' is possibly null; check it with '!== null' or use '??' before reading 'length'`},
	}
	for _, c := range cases {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestTupleChecks(t *testing.T) {
	ok := []string{
		`const p: [number, string] = [1, "a"]; const n: number = p[0]; const s: string = p[1]`,
		`const p: [x: number, y: string] = [1, "a"]; const l: 2 = p.length`,
		`const p: [number, string] = [1, "a"]; let i = 0; const v: number | string = p[i]`,
		`const p: [number, string] = [1, "a"]; for (const e of p) { const v: number | string = e }`,
		`let p: [number, string] = [1, "a"]; p[0] = 2; p = [3, "b"]`,
		`function f(): [number, boolean] { return [1, true] } const q = f(); console.log(q[1])`,
		`const ps: [string, number][] = [["a", 1], ["b", 2]]`,
	}
	for _, src := range ok {
		if msg := checkSrc(t, src); msg != "" {
			t.Errorf("%s\n  rejected: %s", src, msg)
		}
	}
	bad := []struct{ src, want string }{
		{`const p: [number, string] = [1, "a"]; console.log(p[2])`,
			`a.tsv:1:53: index 2 is out of range for the tuple [number, string] of length 2`},
		{`const p: [number, string] = ["a", 1]`, `a.tsv:1:30: tuple element 1 expects number, found string`},
		{`const p: [number, string] = [1]`, `a.tsv:1:29: the tuple [number, string] needs 2 element(s), found 1`},
		{`const p: [number, string] = [1, "a"]; p[1] = 2`, `a.tsv:1:46: cannot assign a value of type number to an element of type string`},
		{`const p: [number, string] = [1, "a"]; const xs: (number | string)[] = p`,
			`a.tsv:1:71: cannot assign a value of type [number, string] to "xs" of type (number | string)[]`},
		{`const p: [number, string] = [1, "a"]; const q: [number, string | null] = p`,
			`a.tsv:1:74: cannot assign a value of type [number, string] to "q" of type [number, string | null]`},
		{`const p = [1, "a"]`,
			`a.tsv:1:15: array elements must share one type: found string after number; annotate the array to mix them`},
		{`const t: [number] = [1]; let i = 0; t[i] = 2`,
			`a.tsv:1:39: a tuple element can only be assigned at a constant index, which says which position's type applies`},
		{`const t: [void] = [1]`, `a.tsv:1:11: 'void' cannot be a tuple element type`},
	}
	for _, c := range bad {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestTryCodegen(t *testing.T) {
	p := buildOK(t, `function f(): number {
  try {
    return g()
  } catch (e) {
    return 0
  }
}
function g(): number { return 1 }
function h(): number {
  try {
    return 1
  } finally {
    console.log("f")
  }
}
function n(): void {
  try {
    try { g() } finally { console.log("inner") }
  } catch {
    console.log("outer")
  }
}`)
	f := fnNamed(t, p, "f")
	if got := strings.Join(mnemonics(f), " "); got != "CALL RET_VAL END_TRY JUMP STORE_LOCAL PUSH_CONST RET_VAL RET" {
		t.Errorf("try/catch: %s", got)
	}
	if len(f.Handlers) != 1 || f.Handlers[0].StartPC != 0 || f.Handlers[0].TypeIndex != 0 {
		t.Errorf("try/catch handlers: %+v", f.Handlers)
	}

	h := fnNamed(t, p, "h")
	code := strings.Join(mnemonics(h), " ")
	// The return records kind 2 and the value, runs the finally once, and
	// the dispatch rethrows, returns or falls through.
	for _, want := range []string{
		"PUSH_CONST STORE_LOCAL PUSH_CONST STORE_LOCAL JUMP END_TRY PUSH_CONST STORE_LOCAL JUMP",
		"LOAD_LOCAL RETHROW", "LOAD_LOCAL RET_VAL",
	} {
		if !strings.Contains(code, want) {
			t.Errorf("try/finally with return lacks %q:\n%s", want, code)
		}
	}
	if strings.Count(code, "CALL_NATIVE") != 1 {
		t.Errorf("the finally block must be emitted once:\n%s", code)
	}
	if len(h.Handlers) != 1 || h.Handlers[0].TypeIndex != 0 {
		t.Errorf("try/finally handlers: %+v", h.Handlers)
	}

	nested := fnNamed(t, p, "n")
	if len(nested.Handlers) != 2 {
		t.Fatalf("nested try handlers: %+v", nested.Handlers)
	}
	in, out := nested.Handlers[0], nested.Handlers[1]
	if !(out.StartPC <= in.StartPC && in.EndPC <= out.EndPC) || in == out {
		t.Errorf("handlers are not innermost first: %+v", nested.Handlers)
	}
	if !strings.Contains(p.Disassemble(), "handler [") {
		t.Error("disassembly lacks the handler table")
	}
}

func TestFinallyIsNotDuplicatedPerExit(t *testing.T) {
	// Four exits through two nested finally blocks: each block's code
	// appears once.
	p := buildOK(t, `function f(xs: number[]): number {
  for (const x of xs) {
    try {
      try {
        if (x === 1) { continue }
        if (x === 2) { break }
        if (x === 3) { return x }
      } finally { console.log("a") }
    } finally { console.log("b") }
  }
  return 0
}`)
	if n := strings.Count(strings.Join(mnemonics(fnNamed(t, p, "f")), " "), "CALL_NATIVE"); n != 2 {
		t.Errorf("finally blocks emitted %d times, want 2", n)
	}
}

func TestDoWhileCodegen(t *testing.T) {
	got := codeOf(t, `let i = 0; do { i++ } while (i < 3)`)
	if !strings.Contains(got, "LOAD_LOCAL PUSH_CONST ADD_NUM STORE_LOCAL LOAD_LOCAL PUSH_CONST LT_NUM JUMP_IF_TRUE") {
		t.Errorf("do-while: %s", got)
	}
}
