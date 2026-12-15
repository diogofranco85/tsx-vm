package compiler

import "testing"

const evDecl = `interface E { data: (s: string) => void; n: number; o?: string; m(x: number): void }
`

func TestKeyofChecks(t *testing.T) {
	for _, src := range []string{
		evDecl + `type K = keyof E; const k: K = "data"; const k2: K = "m";`,
		evDecl + `type V = E["data"]; const f: V = (s) => { const n: number = s.length; };`,
		evDecl + `type U = E["n" | "o"]; const u: U = null; const v: U = 1;`,
		evDecl + `type W = E[keyof E]; const w: W = 1;`,
		evDecl + `type O = E["o"]; const o: O = null;`,
		`class P { x: number = 1; private y: number = 2; m(): void {} } type PK = keyof P; const a: PK = "x"; const b: PK = "m";`,
		`class P { x: number = 1; } function h(k: keyof P): void {} h("x");`,
		`type T = { a: number; b: string }; type TK = keyof T; const k: TK = "b"; const v: T["a"] = 2;`,
		evDecl + `function on<K extends keyof E>(k: K, v: E[K]): K { return k; } on("n", 1); on("data", (s) => { const n: number = s.length; });`,
		evDecl + `function g<K extends keyof E>(k: K): E[K] | null { return null; } g("n");`,
		`function f(a: number, ...xs: number[]): number { return a + xs.length; } f(1); f(1, 2, 3); const ys = [1, 2]; f(1, ...ys); f(1, ...ys, 3);`,
		`function f(...t: [string, number]): void {} f("a", 1);`,
		`function f(...xs: string[]): void {} f(); f("a");`,
		evDecl + `type PA = Parameters<E["m"]>; const p: PA = [1];`,
		evDecl + `function emit<K extends keyof E>(k: K, ...a: Parameters<E[K]>): void {} emit("data", "x"); emit("m", 1);`,
		`class B<Ev> { on<K extends keyof Ev>(k: K, l: Ev[K]): void {} emit<K extends keyof Ev>(k: K, ...a: Parameters<Ev[K]>): void {} }
interface X { a: (n: number) => void } const b = new B<X>(); b.on("a", (n) => { const z: number = n; }); b.emit("a", 1);`,
	} {
		if got := checkSrc(t, src); got != "" {
			t.Errorf("%s\n  %s", src, got)
		}
	}
}

func TestKeyofRejects(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{evDecl + `type Z = E["x"];`, `a.tsv:2:12: "x" is not a property of E`},
		{evDecl + `type Z = E["data" | "x"];`, `a.tsv:2:21: "x" is not a property of E`},
		{evDecl + `type Z = E[string];`, `a.tsv:2:12: cannot index E with type string; the key must be a string literal or a union of them`},
		{evDecl + `type Z = keyof number;`, `a.tsv:2:16: 'keyof' needs an interface, an object type or a class, found number`},
		{evDecl + `const k: keyof E = "zzz";`, `a.tsv:2:20: cannot assign a value of type string to "k" of type "data" | "m" | "n" | "o"`},
		{`class P { x: number = 1; private y: number = 2; } const k: keyof P = "y";`, `a.tsv:1:70: cannot assign a value of type string to "k" of type "x"`},
		{evDecl + `function on<K extends keyof E>(k: K, v: E[K]): K { return k; } const s: string = "n"; on(s, 1);`, `a.tsv:2:89: type parameter "K" of function "on" must be a string literal that is a key of E ("data" | "m" | "n" | "o"); a value of type string cannot be proved to be one`},
		{evDecl + `function on<K extends keyof E>(k: K, v: E[K]): K { return k; } on("zz", 1);`, `a.tsv:2:66: type "zz" does not satisfy the constraint "data" | "m" | "n" | "o" of type parameter "K" in function "on"`},
		{evDecl + `function on<K extends keyof E>(k: K, v: E[K]): K { return k; } on("n", "x");`, `a.tsv:2:72: argument 2 of "on" expects number, found string`},
		{evDecl + `function emit<K extends keyof E>(k: K, ...a: Parameters<E[K]>): void {} emit("data", 1);`, `a.tsv:2:86: argument 2 of function "emit" expects string, found number`},
		{evDecl + `function emit<K extends keyof E>(k: K, ...a: Parameters<E[K]>): void {} emit("m");`, `a.tsv:2:77: function "emit" expects 2 argument(s), found 1`},
		{evDecl + `function emit<K extends keyof E>(k: K, ...a: Parameters<E[K]>): void {} emit("data", "a", "b");`, `a.tsv:2:77: function "emit" expects 2 argument(s), found 3`},
		{`function f(...t: [string, number]): void {} const xs = ["a"]; f(...xs);`, `a.tsv:1:65: cannot spread into the rest parameter of tuple type [string, number]; its arguments are written one by one`},
		{`function f(a: number, ...xs: number[]): void {} f();`, `a.tsv:1:50: function "f" expects at least 1 argument(s), found 0`},
		{`function f(...xs: number[]): void {} f(1, "a");`, `a.tsv:1:43: argument 2 of function "f" expects number, found string`},
		{`function f(...xs: number): void {}`, `a.tsv:1:19: the rest parameter "xs" must have an array or tuple type, found number`},
		{`type Z = Parameters<number>;`, `a.tsv:1:21: 'Parameters' needs a function type, found number`},
	} {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestKeyofParses(t *testing.T) {
	f := parseOK(t, `type K = keyof E; type V = E["a"][0] | null; type A = keyof E[]`)
	if f.Aliases[0].Type.Keyof == nil {
		t.Error("keyof not parsed")
	}
	if v := f.Aliases[1].Type; v.Members == nil || v.Members[0].IndexObj == nil || v.Members[0].IndexObj.IndexObj == nil {
		t.Errorf("T[K] not parsed: %s", v)
	}
	if got := f.Aliases[2].Type.String(); got != "keyof E[]" {
		t.Errorf("got %s", got)
	}
}
