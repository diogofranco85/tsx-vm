package compiler

import "testing"

func TestStage9Accepts(t *testing.T) {
	for _, src := range []string{
		// Function types, contextual typing and inference.
		`const f: (n: number) => number = n => n + 1; console.log(f(1));`,
		`const f = (a: number, b: number) => a + b; const n: number = f(1, 2);`,
		`const g = (s: string) => { if (s === "") { return null } return s.length }; const r: number | null = g("a");`,
		`const h = () => { console.log(1) }; h();`,
		`type Op = (a: number, b: number) => number; const ops: Op[] = [(a, b) => a + b, (a, b) => a * b]; console.log(ops[1](2, 3));`,
		`let f: ((x: number) => number) | null = null; console.log(f?.(1)); f = x => x; console.log(f?.(1) ?? 0);`,
		`const id = function (x: number): number { return x }; console.log(id(1));`,
		`function double(x: number): number { return x * 2 } console.log([1].map(double));`,
		`function double(x: number): number { return x * 2 } const d = double; console.log(d === double);`,
		`const fact = function f(n: number): number { return n <= 1 ? 1 : n * f(n - 1) }; console.log(fact(3));`,
		`const fib: (n: number) => number = n => n < 2 ? n : fib(n - 1) + fib(n - 2); console.log(fib(5));`,
		`const want: (x: number) => number | null = x => x;`,
		`function make(): () => number { let n = 0; return () => { n++; return n } }`,
		`function f(): void { function a(n: number): boolean { return n === 0 ? true : b(n - 1) } function b(n: number): boolean { return a(n) } console.log(a(2)) }`,
		`if (true) { function g(): number { return 1 } console.log(g()) }`,
		// The callback methods.
		`const xs = [1, 2]; const ys: string[] = xs.map(x => String(x)); console.log(ys);`,
		`const xs = [1, 2]; console.log(xs.map((x, i) => x + i), xs.map((x, i, a) => a.length));`,
		`const xs = [1, 2]; xs.forEach(x => xs.push(x)); xs.forEach(x => { console.log(x) });`,
		`const xs = [1, 2]; const f: number | null = xs.find(x => x > 1); const i: number = xs.findIndex(x => x > 1);`,
		`const xs = [1, 2]; console.log(xs.findLast(x => x > 1), xs.findLastIndex(x => x > 1), xs.some(x => x > 1), xs.every(x => x > 1));`,
		`const xs = [1, 2]; const s: number = xs.reduce((a, b) => a + b); const t: string = xs.reduce((a, x) => a + String(x), "");`,
		`const xs = [1, 2]; const s: number = xs.reduceRight((a, b) => a + b, 0);`,
		`const xs = ["b", "a"]; xs.sort((a, b) => a < b ? -1 : 1); console.log(xs.flatMap(s => [s, s]));`,
		`const xs: number[] | null = null; console.log(xs?.map(x => x), xs?.length, xs?.[0]);`,
		`const s: string | null = null; const n: number | null = s?.length; console.log(s?.toUpperCase().length);`,
		`const s: string | null = null; s?.toUpperCase();`,
		// An arrow in a union with one function type takes that type as its context.
		`function f(a: number | ((n: number) => number) | null): void {} f(n => n + 1); f(3);`,
	} {
		checkOK(t, src)
	}
}

func TestStage9Rejects(t *testing.T) {
	cases := []struct{ src, want string }{
		{`function f(a: ((n: number) => number) | ((s: string) => number)): void {} f(n => 1);`, `a.tsv:1:77: parameter "n" needs a type annotation; nothing gives it one here`},
		{`const f = x => x;`, `a.tsv:1:11: parameter "x" needs a type annotation; nothing gives it one here`},
		{`const f = (x: number) => { if (x > 0) { return 1 } return "a" };`,
			`a.tsv:1:59: arrow function "f" returns string here but number earlier; annotate its return type`},
		{`const f: (n: number) => string = n => n;`,
			`a.tsv:1:34: cannot assign a value of type (number) => number to "f" of type (number) => string`},
		{`const f: (n: number) => number = (n: string) => 1;`,
			`a.tsv:1:34: cannot assign a value of type (string) => number to "f" of type (number) => number`},
		{`const f = (a: number) => a; f();`, `a.tsv:1:30: "f" expects 1 argument(s), found 0`},
		{`const f = (a: number) => a; f("a");`, `a.tsv:1:31: argument 1 of "f" expects number, found string`},
		{`const f = (a: number) => a; console.log(f + 1);`,
			`a.tsv:1:43: operator '+' cannot be applied to (number) => number and number`},
		{`const f = () => 1; console.log(` + "`${f}`" + `);`, `a.tsv:1:35: a function cannot be used in a template`},
		{`const f = () => 1; console.log(String(f));`, `a.tsv:1:39: cannot convert () => number to string with String()`},
		{`const fs = [() => 1]; console.log(fs.join(","));`,
			`a.tsv:1:38: 'join' cannot print functions; map them to strings first`},
		// A nullable function has to be checked or called with ?.
		{`function f(g: (() => number) | null): number { return g(); }`,
			`a.tsv:1:55: 'g' is possibly null; check it with '!== null' or use '??' before calling it`},
		{`const f = () => 1; f?.();`, `a.tsv:1:21: the left side of '?.' has type () => number, which is never null; use '.' instead`},
		{`function g(): number { return 1 } g?.();`, `a.tsv:1:36: function "g" is never null; call it without '?.'`},
		{`const n = 1; console.log(n?.toFixed());`,
			`a.tsv:1:27: the left side of '?.' has type number, which is never null; use '.' instead`},
		{`function f(s: string | null): void { console.log(s?.length + 1) }`,
			`a.tsv:1:50: the result of the '?.' chain is possibly null; check it with '!== null' or use '??' before '+'`},
		// Callbacks: arity and types.
		{`[1].map((a, b, c, d) => a);`, `a.tsv:1:9: the callback of "map" takes at most 3 parameter(s), found 4`},
		{`[1].map((a: string) => a);`, `a.tsv:1:9: argument 1 of "map" expects (number) => string, found (string) => string`},
		{`[1].filter(x => x);`, `a.tsv:1:12: the callback of "filter" must return boolean, found number`},
		{`[1].sort((a, b) => a < b);`, `a.tsv:1:10: the callback of "sort" must return number, found boolean`},
		{`[1].map(x => { console.log(x) });`, `a.tsv:1:9: the callback of 'map' must return a value`},
		{`[1].flatMap(x => x);`, `a.tsv:1:13: the callback of 'flatMap' must return an array, found number`},
		{`const f = (s: string) => s; [1].map(f);`,
			`a.tsv:1:37: argument 1 of "map" must be a function taking up to (number, number, number[]), found (string) => string`},
		{`[1].reduce((a, b) => a + b, null);`,
			`a.tsv:1:29: cannot infer the accumulator type of "reduce" from null; annotate the initial value`},
		{`[1].reduce((a: string, b) => a, 1);`,
			`a.tsv:1:12: argument 1 of "reduce" expects (number, number) => string, found (string, number) => string`},
		// A closure must not keep a narrowing its variable may lose.
		{`let s: string | null = "a"; if (s !== null) { const f = () => s.length; s = null; f(); }`,
			`a.tsv:1:63: 's' is possibly null; check it with '!== null' or use '??' before reading 'length'`},
		{`let s: string | null = "a"; const clear = () => { s = null }; if (s !== null) { clear(); console.log(s.length) }`,
			`a.tsv:1:102: 's' is possibly null; check it with '!== null' or use '??' before reading 'length'`},
		{`let s: string | null = "a"; if (s !== null) { [1].forEach(x => { s = null }); console.log(s.length) }`,
			`a.tsv:1:91: 's' is possibly null; check it with '!== null' or use '??' before reading 'length'`},
		{`function f(s: string | null): void { if (s === null) { return } function g(): number { return s.length } }`,
			`a.tsv:1:95: 's' is possibly null; check it with '!== null' or use '??' before reading 'length'`},
		// Declarations.
		{`function f(): void { function g(): void {} function g(): void {} }`, `a.tsv:1:53: "g" is already declared in this scope`},
		{`function f(): void { function g(): number {} }`, `a.tsv:1:31: function "g" must return a value of type number on every path`},
		{`if (true) function g(): void {}`, `a.tsv:1:11: a declaration cannot be the body of 'if', 'while' or 'for'; use a block`},
		{`function f(): void { function g(): void {} g = () => {} }`, `a.tsv:1:44: cannot assign to constant "g"`},
	}
	for _, c := range cases {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestNarrowingSurvivesClosuresOverUnassignedVariables(t *testing.T) {
	// A const, or a let that nothing assigns, keeps its refinement inside a
	// closure: no code can make it null again.
	checkOK(t, `const s: string | null = "a"; if (s !== null) { const f = () => s.length; console.log(f()) }`)
	checkOK(t, `function f(s: string | null): void { if (s !== null) { console.log([1].map(x => s.length)) } }`)
}

func TestCaptureKinds(t *testing.T) {
	_, info := checkOK(t, `function f(): void {
		const k = 1
		let once = 2
		let changed = 3
		changed = 4
		const g = () => k + once + changed
		console.log(g())
	}`)
	var caps []Capture
	for fn, c := range info.Captures {
		if fn.Arrow {
			caps = c
		}
	}
	if len(caps) != 3 {
		t.Fatalf("captures = %+v, want three", caps)
	}
	for i, wantCell := range []bool{false, false, true} {
		if caps[i].Cell() != wantCell || !caps[i].FromLocal {
			t.Errorf("capture %d (%s): cell=%v fromLocal=%v, want cell=%v from a local",
				i, caps[i].sym.Name, caps[i].Cell(), caps[i].FromLocal, wantCell)
		}
	}
}
