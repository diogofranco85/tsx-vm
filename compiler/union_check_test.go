package compiler

import "testing"

const shapes = `interface Circle { kind: "circle"; r: number }
interface Square { kind: "square"; side: number }
interface Tri { kind: "tri"; b: number; h: number }
type Shape = Circle | Square | Tri
`

func TestUnionsCheck(t *testing.T) {
	for _, src := range []string{
		// Literal types and their context.
		`let k: "a" | "b" = "a"; k = "b"; const s: string = k;`,
		`const n: 0 | 1 = 1; const m: number = n + 1;`,
		`const t: true = true; if (t) { console.log(1) }`,
		`type S = "a" | "b"; function f(c: boolean): S { return c ? "a" : "b" }`,
		`type S = "a" | "b"; function f(v: S | null): S { return v ?? "a" }`,
		`type S = "a" | "b"; const xs: S[] = ["a", "b"]; console.log(xs);`,
		`function f(k: "a" | "b"): boolean { return k === "a" }`,
		// General unions and typeof.
		`function f(x: number | string): number { if (typeof x === "string") { return x.length } return x + 1 }`,
		`function f(x: number | string): number { return typeof x !== "number" ? x.length : x }`,
		`function f(x: string[] | number): number { if (typeof x === "object") { return x.length } return x }`,
		`function f(x: (() => number) | number): number { return typeof x === "function" ? x() : x }`,
		`function f(x: bigint | boolean | null): string { if (typeof x === "bigint") { return String(x) } return "?" }`,
		`function f(x: number | string): number { if (typeof x === "string") return 0; return x * 2 }`,
		`function f(x: number | string | boolean): boolean { return typeof x === "boolean" && x }`,
		`function f(x: number | string): string { return ` + "`${x}`" + ` }`,
		`const x: number | string = "a"; console.log(x, String(x));`,
		// Mixed unions with classes.
		`class A { a = 1 } function f(x: A | number): number { if (x instanceof A) { return x.a } return x }`,
		// Discriminated unions.
		shapes + `function f(s: Shape): number { if (s.kind === "circle") { return s.r } return 0 }`,
		shapes + `function f(s: Shape): number { if (s.kind !== "circle") { return 0 } return s.r }`,
		shapes + `function f(s: Shape): string { return s.kind }`,
		shapes + `const s: Shape = { kind: "square", side: 2 }; console.log(s.kind);`,
		// switch with exhaustiveness and never.
		shapes + `function f(s: Shape): number { switch (s.kind) { case "circle": return s.r; case "square": return s.side; case "tri": return s.b * s.h } }`,
		shapes + `function f(s: Shape): number { switch (s.kind) { case "circle": return 1; case "square": return 2; case "tri": return 3; default: const n: never = s; return n } }`,
		shapes + `function f(s: Shape): number { switch (s.kind) { case "circle": return 1; case "square": return 2; case "tri": return 3 } }`,
		`type S = "a" | "b" | "c"; function f(s: S): number { switch (s) { case "a": case "b": { const k: "a" | "b" = s; return 1 } case "c": return 2 } }`,
		`type S = "a" | "b"; function f(s: S): number { switch (s) { case "a": return 1 } const b: "b" = s; return 2 }`,
		`function f(n: number): string { switch (n) { case 1: return "one"; default: return "other" } }`,
		`function f(s: string): number { let r = 0; switch (s) { case "x": r = 1; break; case "y": r = 2 } return r }`,
		`function f(b: boolean): number { switch (b) { case true: return 1; case false: return 0 } }`,
		`for (const i of [1, 2]) { switch (i) { case 1: continue; default: break } }`,
		// Enums.
		`enum E { A, B } const e: E = E.A; console.log(e === E.B, E.A);`,
		`enum C { R = "r", G = "g" } function f(c: C): string { switch (c) { case C.R: return "red"; case C.G: return "green" } }`,
		`const enum K { X = 1, Y } let k = K.X; k = K.Y; const n: number = k;`,
		`enum E { A, B } function f(e: E): number { if (e === E.A) { return 0 } return 1 }`,
		`function f(x: never): number { return x }`,
	} {
		checkOK(t, src)
	}
}

func TestUnionsReject(t *testing.T) {
	cases := []struct{ src, want string }{
		// Literal types.
		{`let k: "a" | "b" = "a"; const w: string = "a"; k = w;`,
			`a.tsv:1:52: cannot assign a value of type string to "k" of type "a" | "b"`},
		{`const x = 5; const y: 5 = x;`, `a.tsv:1:27: cannot assign a value of type number to "y" of type 5`},
		{`let k: "a" = "b";`, `a.tsv:1:14: cannot assign a value of type string to "k" of type "a"`},
		{`let n: 0 | 1 = 0; n++;`, "a.tsv:1:20: operator '++' requires number, i32 or i64, found 0 | 1"},
		{`function f(k: "a" | "b"): boolean { return k === "c" }`,
			`a.tsv:1:46: this comparison is always false: "a" | "b" and "c" have no value in common`},
		// Unions need narrowing.
		{`let x: number | string = 1; console.log(x + 1)`,
			"a.tsv:1:43: operator '+' cannot be applied to the union number | string; narrow it first"},
		{`function f(x: number | string): number { return x.length }`,
			"a.tsv:1:51: cannot read 'length' of the union number | string; narrow it with 'instanceof' or a discriminant first"},
		{`function f(x: number | string, y: number): boolean { return x === y }`,
			"a.tsv:1:63: operator '===' cannot be applied to the union number | string; narrow it first"},
		{`let x: number | i32 = 1;`,
			`a.tsv:1:8: union type 'number | i32' is not supported: number and i32 are both "number" to typeof, so nothing could tell them apart`},
		// typeof only in a comparison.
		{`const x = 1; const t = typeof x;`,
			`a.tsv:1:24: 'typeof' is only allowed in a comparison such as 'typeof x === "string"'; types are static`},
		{`function f(x: number | string): boolean { return typeof x === "undefined" }`,
			`a.tsv:1:63: "undefined" is not a typeof result in TSX-VM; use "string", "number", "bigint", "boolean", "object" or "function"`},
		{`function f(x: number): boolean { return typeof x === "string" }`,
			`a.tsv:1:50: this comparison is always false: a value of type number is never a "string"`},
		{`function f(x: number | string, k: string): boolean { return typeof x === k }`,
			`a.tsv:1:74: 'typeof x' can only be compared with a string literal such as "string"`},
		// Soundness near-misses: a narrowing never survives a reassignment.
		{`function f(x: number | string): number { if (typeof x === "string") { x = 1; return x.length } return 0 }`,
			"a.tsv:1:87: cannot read 'length' of the union number | string; narrow it with 'instanceof' or a discriminant first"},
		{shapes + `function f(s: Shape, t: Shape): number { if (s.kind === "circle") { s = t; return s.r } return 0 }`,
			"a.tsv:5:85: cannot read 'r' of the union Circle | Square | Tri; narrow it with 'instanceof' or a discriminant first"},
		{`function f(x: number | string): void { if (typeof x === "number") { while (true) { console.log(x + 1); x = "a" } } }`,
			"a.tsv:1:98: operator '+' cannot be applied to the union number | string; narrow it first"},
		{`let g: number | string = 1; function h(): void { g = "s" } if (typeof g === "number") { h(); console.log(g + 1) }`,
			"a.tsv:1:108: operator '+' cannot be applied to the union number | string; narrow it first"},
		{`type S = "a" | "b"; function f(s: S, t: S): number { switch (s) { case "a": { s = t; const k: "a" = s; return 1 } case "b": return 2 } }`,
			`a.tsv:1:101: cannot assign a value of type "a" | "b" to "k" of type "a"`},
		{shapes + `function f(s: Shape, t: Shape): number { switch (s.kind) { case "circle": s = t; return s.r; default: return 0 } }`,
			"a.tsv:5:91: cannot read 'r' of the union Circle | Square | Tri; narrow it with 'instanceof' or a discriminant first"},
		// Fallthrough merges the narrowings, and drops them after an assignment.
		{`type S = "a" | "b" | "c"; function f(s: S): number { switch (s) { case "a": case "b": { const j: "a" = s; return 1 } case "c": return 2 } }`,
			`a.tsv:1:104: cannot assign a value of type "a" | "b" to "j" of type "a"`},
		{`type S = "a" | "b"; function f(s: S, t: S): number { switch (s) { case "a": s = t; case "b": { const k: "b" = s; return 2 } } }`,
			`a.tsv:1:111: cannot assign a value of type "a" | "b" to "k" of type "b"`},
		// Exhaustiveness matters only where the code relies on it.
		{`type S = "a" | "b" | "c"; function f(s: S): number { switch (s) { case "a": return 1 } }`,
			`a.tsv:1:54: switch is not exhaustive: missing "b", "c"`},
		{shapes + `function f(s: Shape): number { switch (s.kind) { case "circle": return 1 } }`,
			`a.tsv:5:32: switch is not exhaustive: missing "square", "tri"`},
		{`enum D { N, S, E, W } function f(d: D): number { switch (d) { case D.N: return 0; case D.E: return 1 } }`,
			`a.tsv:1:50: switch is not exhaustive: missing D.S, D.W`},
		{shapes + `function f(s: Shape): number { switch (s.kind) { case "circle": return 1; default: const n: never = s; return 0 } }`,
			`a.tsv:5:101: switch is not exhaustive: missing "square", "tri"`},
		{`type S = "a" | "b"; function f(s: S): number { switch (s) { case "a": return 1 } const n: never = s; return 0 }`,
			`a.tsv:1:99: switch is not exhaustive: missing "b"`},
		{`function f(x: number): never { const n: never = x; return n }`,
			`a.tsv:1:49: cannot assign a value of type number to "n" of type never; 'x' still has values here`},
		{`type S = "a" | "b"; function f(s: S): number { switch (s) { case "a": return 1; case "b": return 2 } return 3 }`,
			"a.tsv:1:102: unreachable code"},
		{`function f(): void { return; console.log(1) }`, "a.tsv:1:30: unreachable code"},
		// Switch rules.
		{`function f(s: string | null): void { switch (s) { } }`,
			"a.tsv:1:46: 's' is possibly null; check it with '!== null' before 'switch'"},
		{`function f(s: number[]): void { switch (s) { } }`,
			"a.tsv:1:41: 'switch' needs a number, string, boolean, enum or literal union, found number[]"},
		{`function f(s: string): void { switch (s) { case 1: break } }`,
			"a.tsv:1:49: a 'case' of type number can never match a 'switch' over string"},
		{`function f(s: "a" | "b"): void { switch (s) { case "c": break } }`,
			`a.tsv:1:52: case "c" can never match a value of type "a" | "b"`},
		{`function f(s: string): void { switch (s) { case "a": break; case "a": break } }`,
			`a.tsv:1:66: duplicate case "a"`},
		{`continue;`, "a.tsv:1:1: 'continue' outside of a loop"},
		// Enums.
		{`enum E { A, B } console.log(E[0])`,
			`a.tsv:1:30: enum "E" has no reverse mapping; TSX-VM enums are not objects, so 'E[value]' does not exist`},
		{`enum E { A } const e = E;`, `a.tsv:1:24: enum "E" cannot be used as a value; use one of its members, e.g. 'E.A'`},
		{`enum E { A } console.log(E.Z)`, "a.tsv:1:28: property 'Z' does not exist on enum 'E'"},
		{`enum E { A, B } const e: E = 0;`, "a.tsv:1:30: cannot assign a value of type number to \"e\" of type E"},
		{`enum E { A } enum F { A } const e: E = F.A;`, "a.tsv:1:41: cannot assign a value of type F to \"e\" of type E"},
		{`enum E { A = "a", B }`, `a.tsv:1:19: enum member "B" needs an initializer, because the member before it is a string`},
		{`enum E { A, A }`, `a.tsv:1:13: duplicate enum member "A"`},
		{`enum E { A = 1 + 1 }`, `a.tsv:1:16: enum member "A" must be initialized with a number or string literal`},
		{`enum E { A } const E = 1;`, `a.tsv:1:20: "E" is already declared as an enum`},
	}
	for _, c := range cases {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

// TestBooleanDiscriminantAlone: `if (r.ok)` narrows exactly like
// `r.ok === true`, in both branches, and keeps every soundness rule.
func TestBooleanDiscriminantAlone(t *testing.T) {
	const result = `type R = { ok: true; v: number } | { ok: false; err: string }
`
	for _, src := range []string{
		result + `function f(r: R): number { if (r.ok) { return r.v } return r.err.length }`,
		result + `function f(r: R): number { if (!r.ok) { return r.err.length } return r.v }`,
		result + `function f(r: R): number { return r.ok ? r.v : 0 }`,
		result + `function f(r: R, b: boolean): number { if (r.ok && b) { return r.v } return 0 }`,
	} {
		checkOK(t, src)
	}
	cases := []struct{ src, want string }{
		// Reassigning the variable drops the narrowing.
		{result + `function f(r: R, o: R): number { if (r.ok) { r = o; return r.v } return 0 }`,
			"a.tsv:2:62: cannot read 'v' of the union { ok: false; err: string } | { ok: true; v: number }; narrow it with 'instanceof' or a discriminant first"},
		// || proves nothing about r on the true side.
		{result + `function f(r: R, b: boolean): number { if (r.ok || b) { return r.v } return 0 }`,
			"a.tsv:2:66: cannot read 'v' of the union { ok: false; err: string } | { ok: true; v: number }; narrow it with 'instanceof' or a discriminant first"},
		// A plain boolean property is not a discriminant, and there is no truthiness.
		{`function f(r: { n: number }): void { if (r.n) { } }`,
			"a.tsv:1:43: 'if' condition must be boolean, found number"},
	}
	for _, c := range cases {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}
