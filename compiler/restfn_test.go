package compiler

import "testing"

func TestRestInArrowsTypesAndConstructors(t *testing.T) {
	for _, src := range []string{
		`const s = (...xs: number[]): number => xs.length; s(); s(1, 2); const ys = [1]; s(...ys);`,
		`type F = (a: string, ...xs: number[]) => void; const f: F = (a, ...xs) => {}; f("a"); f("a", 1, 2);`,
		`const f: (...p: [number, string]) => void = (...p) => {}; f(1, "a");`,
		`function g(...xs: number[]): number { return 1 } const f: (...xs: number[]) => number = g; f(1);`,
		`type P = Parameters<(a: string, ...p: [number, boolean]) => void>; const x: P = ["a", 1, true];`,
		`class A { constructor(public n: number, ...xs: string[]) {} } class B extends A {} class C extends A { constructor() { super(1, "a", "b") } } new A(1); new B(1, "a"); new C();`,
		`class A { constructor(...p: [number, string]) {} } class B extends A {} new B(1, "a");`,
		`interface I { m(...xs: number[]): void } class K implements I { m(...xs: number[]): void {} } const i: I = new K(); i.m(1, 2);`,
	} {
		if got := checkSrc(t, src); got != "" {
			t.Errorf("%s\n  %s", src, got)
		}
	}
}

func TestRestInArrowsTypesAndConstructorsRejects(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`const s = (...xs: number[]): number => 1; const f: (xs: number[]) => number = s;`, `a.tsv:1:79: cannot assign a value of type (...number[]) => number to "f" of type (number[]) => number`},
		{`const s = (xs: number[]): number => 1; const f: (...xs: number[]) => number = s;`, `a.tsv:1:79: cannot assign a value of type (number[]) => number to "f" of type (...number[]) => number`},
		{`const f: (...xs: number[]) => number = (...ys: string[]) => 1;`, `a.tsv:1:40: cannot assign a value of type (...string[]) => number to "f" of type (...number[]) => number`},
		{`const f: (...xs: number) => void = (...xs: number) => {};`, `a.tsv:1:18: the rest parameter of a function type must have an array or tuple type, found number`},
		{`const s = (...xs: number): void => {};`, `a.tsv:1:19: the rest parameter "xs" must have an array or tuple type, found number`},
		{`const f: (...xs: number[]) => void = (...xs) => {}; f(1, "a");`, `a.tsv:1:58: argument 2 of "f" expects number, found string`},
		{`const f: (a: number, ...xs: number[]) => void = (a, ...xs) => {}; f();`, `a.tsv:1:68: "f" expects at least 1 argument(s), found 0`},
		{`const f: (...p: [number, string]) => void = (...p) => {}; f(1);`, `a.tsv:1:60: "f" expects 2 argument(s), found 1`},
		{`const f: (...xs: number[]) => void = (...xs) => {}; f(...[1]); const t: (...p: [number]) => void = (...p) => {}; const a = [1]; t(...a);`, `a.tsv:1:131: cannot spread into the rest parameter of tuple type [number]; its arguments are written one by one`},
		{`type P = Parameters<(...xs: number[]) => void>;`, `a.tsv:1:21: 'Parameters' of (...number[]) => void is not a tuple: its rest parameter takes any number of arguments`},
		{`class A { constructor(...xs: number) {} }`, `a.tsv:1:30: the rest parameter "xs" must have an array or tuple type, found number`},
		{`class A { constructor(...xs: number[]) {} } new A(1, "a");`, `a.tsv:1:54: argument 2 of the constructor of 'A' expects number, found string`},
		{`class A { constructor(n: number, ...xs: number[]) {} } new A();`, `a.tsv:1:56: the constructor of 'A' expects at least 1 argument(s), found 0`},
	} {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestRestParseErrors(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`class A { constructor(public ...xs: string[]) {} }`, "a.tsv:1:30: a constructor parameter property cannot be a rest parameter"},
		{`type F = (...xs?: number[]) => void`, "a.tsv:1:16: a parameter of a function type cannot be optional; write 'T | null'"},
		{`const f = (...xs: number[], y: number) => 1`, "a.tsv:1:12: expected an expression, found '...'"},
		{`type F = (...xs: number[], y: number) => void`, "a.tsv:1:28: a rest parameter must be the last parameter"},
	} {
		if got := parseErr(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}
