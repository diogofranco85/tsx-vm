package compiler

import (
	"strings"
	"testing"
)

func TestGenericsCheck(t *testing.T) {
	for _, src := range []string{
		`function id<T>(x: T): T { return x } console.log(id(1), id("a"), id<boolean>(true));`,
		`const twice = <T>(x: T): T[] => [x, x]; console.log(twice(1));`,
		`class Box<T> { constructor(public v: T) {} map<U>(f: (v: T) => U): Box<U> { return new Box(f(this.v)) } } console.log(new Box(1).map(x => String(x)).v);`,
		`interface Pair<A, B = A> { a: A; b: B } const p: Pair<number> = { a: 1, b: 2 }; const q: Pair<number, string> = { a: 1, b: "x" };`,
		`type List<T> = T[]; type Opt<T = number> = T | null; const l: List<string> = []; const o: Opt = 1;`,
		`interface S { size: number } function f<T extends S>(x: T): number { return x.size } console.log(f({ size: 1 }));`,
		`function mapAll<T, U>(xs: T[], f: (x: T) => U): U[] { return xs.map(f) } console.log(mapAll([1], x => x + 1));`,
		`class A<T> { v: T; constructor(v: T) { this.v = v } } class B extends A<number> {} console.log(new B(1).v);`,
		`interface N<T> { v: T; next: N<T> | null } const n: N<number> = { v: 1, next: null };`,
		`class U { static of<T>(x: T): T[] { return [x] } } console.log(U.of(1));`,
		`function f<T>(x: T[]): T { return x[0] } console.log(f([1]) + 1);`,
	} {
		checkOK(t, src)
	}
}

func TestGenericsReject(t *testing.T) {
	cases := []struct{ src, want string }{
		{`function f<T>(x: T): T[] { return f<T[]>([x]) } console.log(f(1));`,
			`a.tsv:1:36: recursive instantiation of "function f" would expand without end: f<number> -> f<number[]>`},
		{`function id<T>(x: T): T { return x } const g = id;`,
			`a.tsv:1:48: generic function "id" cannot be used as a value; call it, e.g. 'id<number>(...)'`},
		{`function f<T>(): T[] { return [] } f();`,
			`a.tsv:1:37: cannot infer type argument "T" of "f" from the arguments; write the type arguments explicitly`},
		{`class A<T extends number> {} const a: A<string> = null;`,
			`a.tsv:1:39: type string does not satisfy the constraint number of type parameter "T" in class "A"`},
		{`function f<T>(x: T): T { return x + 1 } f("a");`, `a.tsv:1:35: operator '+' cannot be applied to string and number`},
		{`type P<T> = { a: T }; const q: P = null;`, `a.tsv:1:32: generic type "P" needs type arguments, e.g. 'P<T>'`},
		{`type A = number; let x: A<string> = 1;`, `a.tsv:1:25: type "A" is not generic`},
		{`class A<T> { static n = 1 }`, `a.tsv:1:21: a generic class cannot declare static fields; declare them outside the class`},
		{`class A<T> { static n(): T[] { return [] } }`, `a.tsv:1:26: type parameter "T" of class "A" is not in scope in a static method`},
		{"class A<T> {\n  static make<U>(x: U): T { return x }\n}", `a.tsv:2:25: type parameter "T" of class "A" is not in scope in a static method`},
		{`class A<T> { static get x(): number { return 1 } }`, `a.tsv:1:25: a generic class cannot declare static accessors; declare them outside the class`},
		{`class A<T> { static make<U>(x: U): A<U> { return new A<U>() } } A.nope<number>(1);`, `a.tsv:1:67: property 'nope' does not exist on class 'A'`},
		{`function f<T, U>(x: T, y: U): T { return x } f<number, string, boolean>(1, "a");`,
			`a.tsv:1:47: "f" expects at most 2 type argument(s), found 3`},
		{`function f<T = number, U>(x: T): T { return x }`, `a.tsv:1:24: a required type parameter cannot follow one with a default`},
		{`function f<T, T>(x: T): T { return x }`, `a.tsv:1:15: duplicate type parameter 'T'`},
	}
	for _, c := range cases {
		f, err := Parse(c.src, "a.tsv")
		if err == nil {
			_, err = Check(f)
		}
		if err == nil || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("%s\n  got  %v\n  want %s", c.src, err, c.want)
		}
	}
}

func TestGenericsMonomorphize(t *testing.T) {
	p := buildOK(t, `function id<T>(x: T): T { return x }
		class Box<T> { constructor(public v: T) {} }
		function unused<T>(x: T): T { return x }
		console.log(id(1), id(2), id("a"), new Box(1).v, new Box("s").v, new Box(2).v)`)
	var names []string
	for _, f := range p.Functions {
		if strings.HasPrefix(f.Name, "id<") || strings.HasPrefix(f.Name, "unused") || strings.Contains(f.Name, "constructor") {
			names = append(names, f.Name)
		}
	}
	want := "id<number> id<string> Box<number>.constructor Box<string>.constructor"
	if got := strings.Join(names, " "); got != want {
		t.Errorf("instances = %s\n want %s", got, want)
	}
}

func TestArrayCallbacksAreLibraryInstances(t *testing.T) {
	p := buildOK(t, `console.log([1, 2].map(x => x + 1), [1].reduce((a, b) => a + b))`)
	var got []string
	for _, f := range p.Functions {
		if strings.HasPrefix(f.Name, "<Array.") {
			got = append(got, f.Name)
			if len(f.Lines) != 0 {
				t.Errorf("%s has a line table", f.Name)
			}
		}
	}
	want := "<Array.map:(number) => number> <Array.reduce:(number, number) => number>"
	if strings.Join(got, " ") != want {
		t.Errorf("helpers = %v", got)
	}
}

func TestGenericsRegressions11b(t *testing.T) {
	for _, src := range []string{
		`interface Getter<T> { get(): T } class G implements Getter<number> { get(): number { return 1 } } console.log(new G().get());`,
	} {
		checkOK(t, src)
	}
	cases := []struct{ src, want string }{
		{"type L<T> = { v: L<T[]> | null }\nconst x: L<number> = { v: null }", `a.tsv:1:`},
		{"function f<T>(x: T, n: number): number { return n === 0 ? 0 : f<{ v: T }>({ v: x }, n - 1) }\nconsole.log(f(1, 2))", `a.tsv:1:`},
		{"type W<T> = { v: T }\nfunction f<T>(x: T, n: number): number { return n === 0 ? 0 : f<W<T>>({ v: x }, n - 1) }\nconsole.log(f(1, 2))", `a.tsv:2:`},
		{"interface I { a: number }\nclass C implements I<string> { a = 1 }", `a.tsv:2:`},
	}
	for _, c := range cases {
		f, err := Parse(c.src, "a.tsv")
		if err == nil {
			_, err = Check(f)
		}
		if err == nil || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("%s\n  got  %v\n  want %s", c.src, err, c.want)
		}
	}
}

func TestGenericsReview11b(t *testing.T) {
	for _, src := range []string{
		"enum C { R, G }\nfunction idt<T>(x: T): T { return x }\nconst c: C = idt(C.R)\nconst n: number = idt(1)",
		"class Base<T> { constructor(public v: T) {} }\nclass Mid<T> extends Base<T> {}\nconsole.log(new Mid(2).v + 1)",
		"function pair<T>(a: T, b: T): T { return a }\nfunction g(): string | null { return null }\nconst p: string | null = pair(\"a\", g())",
		"function f<T>(x: T): T { return x }\nconst n: null = f(null)",
		"class Box<T> { constructor(public v: T) {} }\nconst b: Box<Box<number>>= new Box(new Box(1))",
	} {
		checkOK(t, src)
	}
	cases := []struct{ src, want string }{
		{"class D { override zz<U>(x: U): U { return x } }", `a.tsv:1:20: method "zz" is marked 'override' but base class has no such method`},
		{"class Base { a(): number { return 1 } }\nclass D2 extends Base { override zz<U>(x: U): U { return x } }", `a.tsv:2:34: method "zz" is marked 'override' but base class has no such method`},
		{"class A<T> { private override final m<U>(x: U): U { return x } }\nconst a: A<number> | null = null", `a.tsv:1:`},
		{"class B { m(): number { return 1 } }\nclass E extends B { override m<U>(x: U): U { return x } }", `a.tsv:2:`},
		{"function idt<T>(x: T): T { return x }\nconst n: string = idt(1)", `a.tsv:2:`},
		{"function f<T extends string = number>(x: T): T { return x }", `a.tsv:1:31: default type number does not satisfy the constraint string of type parameter "T"`},
		{"function o(): void { function f<T>(x: T): T { return x } }", `a.tsv:1:33: a generic function must be declared at top level`},
	}
	for _, c := range cases {
		f, err := Parse(c.src, "a.tsv")
		if err == nil {
			_, err = Check(f)
		}
		if err == nil || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("%s\n  got  %v\n  want %s", c.src, err, c.want)
		}
	}
}

func TestGenericStaticMethods(t *testing.T) {
	buildOK(t, `class Box<T> {
		constructor(public v: T) {}
		static of<U>(x: U): Box<U> { return new Box<U>(x) }
		static pair<A, B>(a: A, b: B): Box<[A, B]> { return Box.of<[A, B]>([a, b]) }
		get(): T { return this.v }
		static count(): number { return 7 }
		private static secret<U>(x: U): U { return x }
		peek(): T { return Box.secret<T>(this.v) }
	}
	const b = Box.of<number>(3)
	console.log(Box.count())
	const p = Box.pair("a", 1)
	console.log(b.get(), p.get()[0], b.peek())`)
}
