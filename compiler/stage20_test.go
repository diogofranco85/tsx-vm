package compiler

import (
	"strings"
	"testing"
)

const resultSrc = `type R<E> = { ok: true, value: number } | { ok: false, error: E }
function good(): R<string> { return { ok: true, value: 1 } }
`

func TestStage20Parse(t *testing.T) {
	eq(t, stmts(t, `a |> f(%) |> g(%, 1)`), []string{"(|> (|> a (call f %)) (call g % 1))"})
	eq(t, stmts(t, `const x = do { f(); 1 }`), []string{"(const x (do (block (call f)) 1))"})
	eq(t, stmts(t, `const x = if (c) { 1 } else { 2 }`), []string{"(const x (? c (do (block) 1) (do (block) 2)))"})
	eq(t, stmts(t, `const x = r?`), []string{"(const x (try r))"})
	eq(t, stmts(t, `const x = c ? a : b`), []string{"(const x (? c a b))"})
	for src, want := range map[string]string{
		"const w = a?\n 1 : 2": "(const w (? a 1 2))",
		"const w = a?+1:2":     "(const w (? a 1 2))",
		"const w = a?++i:2":    "(const w (? a (pre++ i) 2))",
		"const w = a?--i:2":    "(const w (? a (pre-- i) 2))",
		"const w = 5 |> a?%:0": "(const w (|> 5 (? a % 0)))",
		"const w = a?b?1:2:3":  "(const w (? a (? b 1 2) 3))",
	} {
		got := stmts(t, src)
		if len(got) != 1 || got[0] != want {
			t.Errorf("%q: got %v, want %s", src, got, want)
		}
	}
	eq(t, stmts(t, `f(1, y: 2)`), []string{"(call f 1 2)"})
	eq(t, stmts(t, `const m = match (x) { when 0: 1; when { k: "a", r }: r; when [a, 1]: a; when E.A: 2; when E.B(p): p; when C { v } if (v > 1): v; default: 0 }`),
		[]string{"(const m (match x (when 0 1) (when {k: \"a\", r} r) (when [a, 1] a) (when E.A 2) (when E.B(p) p) (when C{v} if (> v 1) v) (default 0)))"})
}

func TestStage20ParseErrors(t *testing.T) {
	cases := []struct{ src, want string }{
		{"function main(): void {\nconst x = if (c) { 1 }\n}", "a.tsv:3:1: an 'if' expression needs an 'else': its value must exist on every path"},
		{"function main(): void {\nconst x = do { f(); }\n}", "a.tsv:2:21: a block expression must end with a value; write the expression last, without a ';'"},
		{"function f(x: number = f): void {}", "a.tsv:1:24: a default value must be a literal: a number, string, boolean, bigint or null"},
		{"function f(x?: number = 1): void {}", "a.tsv:1:23: a parameter cannot be both optional ('?') and have a default value"},
		{"function f(x: number = 1, y: number): void {}", "a.tsv:1:27: a required parameter cannot follow an optional parameter or one with a default value"},
		{"class A { operator ===(o: A): boolean { return true } }", "a.tsv:1:20: operator '===' cannot be overloaded: '===' is always identity"},
		{"class A { operator &(o: A): A { return o } }", "a.tsv:1:20: operator '&' cannot be overloaded; only + - * / % < <= > >= can"},
		{"function main(): void {\nconst m = match (x) { when : 1 }\n}", "a.tsv:2:28: expected a pattern, found ':'"},
		{"function main(): void { const m = match (n) { default: 1; when 0: 2 } }", "a.tsv:1:59: 'default' must be the last arm of a match"},
		{"const t: readonly number = 1", "a.tsv:1:10: 'readonly' can only be applied to an array type, e.g. 'readonly number[]'"},
	}
	for _, c := range cases {
		if got := parseErr(t, c.src); got != c.want {
			t.Errorf("%q\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestStage20Check(t *testing.T) {
	for _, src := range []string{
		resultSrc + `function f(): R<string> { const v = good()?; return { ok: true, value: v } }`,
		resultSrc + `async function f(): Promise<R<string>> { const v = good()?; return { ok: true, value: v } }`,
		`function f(n: number): string { return match (n) { when 0: "z"; when 1: "o"; default: "m" } }`,
		`enum E { A, B } function f(e: E): number { return match (e) { when E.A: 1; when E.B: 2 } }`,
		`enum S { C(r: number), R(w: number, h: number) } function f(s: S): number { return match (s) { when S.C(r): r; when S.R(w, h): w * h } }`,
		`type U = "a" | "b"; function f(u: U): number { return match (u) { when "a": 1; when "b": 2 } }`,
		`function f(n: number | null): number { return match (n) { when null: 0; when v: v + 1 } }`,
		`function f(): number { return 1 |> % + 1 }`,
		`const x: number = if (true) { 1 } else { 2 }`,
		`function f(a: number, b: number = 2, c?: string): number { return a + b } const r = f(1) + f(1, 3) + f(b: 1, a: 2)`,
		`class A { constructor(public x: number = 1) {} m(k: number = 2): number { return this.x * k } } const a = new A(); console.log(a.m(), new A(x: 3).m(k: 4));`,
		`trait T { a(): string; b(): string { return this.a() } } class C implements T { a(): string { return "a" } } console.log(new C().b());`,
		`const xs: readonly number[] = [1]; const ys: ReadonlyArray<number> = xs; console.log(xs.map(v => v + 1), ys.length);`,
		`class V { operator +(o: V): V { return o } operator <(o: V): boolean { return true } } const v = new V(); console.log(v + v, v < v);`,
		`extension string { up(): string { return this.toUpperCase() } } console.log("a".up());`,
	} {
		checkOK(t, src)
	}
}

func TestStage20Reject(t *testing.T) {
	cases := []struct{ src, want string }{
		{resultSrc + `function f(): number { return good()? }`,
			"a.tsv:3:37: '?' can only be used in a function returning Result<T, E>, but function \"f\" returns number"},
		{resultSrc + `function f(): R<number> { const v = good()?; return { ok: true, value: v } }`,
			"a.tsv:3:43: the error type string of this '?' is not assignable to the error type number of function \"f\""},
		{`function f(): number { return 1 }
function g(): number { const v = f()?; return v }`, "a.tsv:2:37: '?' needs a Result<T, E>, found number"},
		{resultSrc + `const v = good()?`, "a.tsv:3:17: '?' can only be used in a function that declares a Result<T, E> return type"},
		{"const xs: number[] = [1]; xs.length = 0", "a.tsv:1:30: cannot assign to 'length' because it is a read-only property"},
		{"const s = \"ab\"; s.length = 1", "a.tsv:1:19: cannot assign to 'length' because it is a read-only property"},
		{"enum Http { Ok(c: number) } enum Db { Ok(c: number) } function f(v: Http | Db): number { return match (v) { when Http.Ok(c): c } }",
			"a.tsv:1:97: match is not exhaustive: missing Db.Ok; add the missing patterns or a 'default' arm"},
		{`const x = %`, "a.tsv:1:11: '%' can only be used inside a pipe step, as in 'x |> f(%)'"},
		{`const x = 1 |> 2`, "a.tsv:1:16: a pipe step must use '%' for the piped value, e.g. '|> f(%)'"},
		{`enum E { A, B, C } function f(e: E): number { return match (e) { when E.A: 1; when E.B: 2 } }`,
			"a.tsv:1:54: match is not exhaustive: missing E.C; add the missing patterns or a 'default' arm"},
		{`enum S { C(r: number), R(w: number) } function f(s: S): number { return match (s) { when S.C(r): r } }`,
			"a.tsv:1:73: match is not exhaustive: missing S.R; add the missing patterns or a 'default' arm"},
		{`type U = "a" | "b" | "c"; function f(u: U): number { return match (u) { when "a": 1 } }`,
			"a.tsv:1:61: match is not exhaustive: missing \"b\", \"c\"; add the missing patterns or a 'default' arm"},
		{`function f(n: number): number { return match (n) { when 0: 1 } }`,
			"a.tsv:1:40: match is not exhaustive: missing number; add the missing patterns or a 'default' arm"},
		{`enum S { C(r: number) } function f(s: S): number { return match (s) { when S.C(a, b): a } }`,
			"a.tsv:1:76: variant 'S.C' has 1 field(s), the pattern has 2"},
		{`function f(a: number): number { return a } const x = f(1, b: 2)`,
			"a.tsv:1:59: function 'f' has no parameter named \"b\""},
		{`function f(a: number, b: number): number { return a } const x = f(1, a: 2)`,
			"a.tsv:1:70: the argument \"a\" is given twice"},
		{`function f(a: number = "x"): number { return a }`,
			"a.tsv:1:24: the default value of \"a\" has type string, but the parameter is number"},
		{`trait T { a(): string } class C implements T {}`,
			"a.tsv:1:44: class \"C\" does not implement \"T\": property 'a' is missing"},
		{`const xs: readonly number[] = [1]; xs.push(2)`,
			"a.tsv:1:39: cannot call 'push' on readonly number[]: it would change a readonly array; copy it first with 'slice()'"},
		{`const xs: readonly number[] = [1]; xs[0] = 2`,
			"a.tsv:1:38: cannot assign to an element of readonly number[]: the array is readonly"},
		{`const xs: readonly number[] = [1]; const m: number[] = xs`,
			"a.tsv:1:56: cannot assign a value of type readonly number[] to \"m\" of type number[]"},
		{`const p: Readonly<{ x: number }> = { x: 1 }; p.x = 2`,
			"a.tsv:1:48: cannot assign to 'x' because it is a read-only property"},
		{`const c = { a: 1 } as const; c.a = 2`, "a.tsv:1:32: cannot assign to 'a' because it is a read-only property"},
		{`class V {} const a = new V(); const b = a + a`,
			"a.tsv:1:43: operator '+' cannot be applied to V: the class defines no 'operator +'"},
		{`class V { operator +(o: V): V { return o } } const a: number = 1; const b = a + new V()`,
			"a.tsv:1:79: operator '+' cannot be applied to number and V"},
		{`class V { operator <(o: V): number { return 1 } } const a = new V(); const b = a < a`,
			"a.tsv:1:11: 'operator <' of \"V\" must be a method that takes one parameter and returns boolean"},
	}
	for _, c := range cases {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%q\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestStage20Codegen(t *testing.T) {
	got := strings.Join(mnemonics(fnNamed(t, buildOK(t, `function f(a: number): number { return if (a > 1) { 1 } else { 2 } }
function main(): void { f(1) }`), "f")), " ")
	for _, want := range []string{"JUMP_IF_FALSE", "RET_VAL"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in\n%s", want, got)
		}
	}
	m := strings.Join(mnemonics(fnNamed(t, buildOK(t, `function f(a: number): string { return match (a) { when 0: "z"; default: "o" } }
function main(): void { f(1) }`), "f")), " ")
	for _, want := range []string{"EQ_NUM", "JUMP_IF_FALSE"} {
		if !strings.Contains(m, want) {
			t.Errorf("missing %s in\n%s", want, m)
		}
	}
}

func TestStage20NullSafetyInMatch(t *testing.T) {
	checkOK(t, `function f(x: number | null): number { return match (x) { when null: 0; default: x + 1 } }`)
	got := checkSrc(t, `function f(x: number | null): number { return match (x) { when n: n + 1 } }`)
	if want := "a.tsv:1:67: 'n' is possibly null; check it with '!== null' or use '??' before '+'"; got != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
}

func TestStage20ArrowOptionalParam(t *testing.T) {
	checkOK(t, `const k = (x?: number): number => x ?? 0; console.log(k(1));`)
}
