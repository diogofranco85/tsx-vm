package compiler

import "testing"

func TestObjectsAndClassesCheck(t *testing.T) {
	for _, src := range []string{
		// Object types and literals.
		`const p = { x: 1, y: "a" }; p.x = 2; p.x += 1; p.x++; console.log(p.y.length);`,
		`const x = 1; const p = { x }; const n: number = p.x;`,
		`type P = { x: number; y?: string }; const a: P = { x: 1 }; const b: P = { x: 1, y: null }; const s: string | null = a.y;`,
		`interface P { readonly x: number } const p: P = { x: 1 }; console.log(p.x);`,
		`const o = { "a b": 1, class: 2 }; console.log(o.class);`,
		`const o: { x: number } | null = null; console.log(o?.x);`,
		`const ps: { x: number }[] = [{ x: 1 }, { x: 2 }]; console.log(ps[0].x);`,
		// Structural assignability, between literals, interfaces and classes.
		`interface P { x: number } const a = { x: 1, y: 2 }; const p: P = a;`,
		`interface P { x: number } class C { constructor(public x: number) {} } const p: P = new C(1);`,
		`interface R { readonly x: number | null } const a = { x: 1 }; const r: R = a;`,
		`interface I { m(): number } class C { m(): number { return 1 } } const i: I = new C(); console.log(i.m());`,
		`interface I { m(n: number): number } const i: I = { m: n => n + 1 }; console.log(i.m(1));`,
		`interface L { next: L | null; v: number } const a: L = { next: null, v: 1 }; const b: L = { next: a, v: 2 };`,
		`interface A { x: number } interface B extends A { y: number } const b: B = { x: 1, y: 2 }; const a: A = b;`,
		// Classes.
		`class P { x: number; y = 0; constructor(x: number) { this.x = x } } const p = new P(1); console.log(p.x + p.y);`,
		`class C { static n = 1; static inc(): number { C.n++; return C.n } } console.log(C.inc(), C.n);`,
		`class A { protected v = 1 } class B extends A { get2(): number { return this.v } }`,
		`class A { m(): number { return 1 } } class B extends A { override m(): number { return super.m() + 1 } }`,
		`class A { constructor(readonly n: number) {} } class B extends A {} const b = new B(1); console.log(b.n);`,
		`abstract class S { abstract area(): number; twice(): number { return this.area() * 2 } } class Q extends S { override area(): number { return 1 } }`,
		`interface I { m(): void } class C implements I { m(): void {} }`,
		`class C { private n = 0; same(o: C): boolean { return o.n === this.n } }`,
		`class C { f: (n: number) => number = n => n } const c = new C(); console.log(c.f(1));`,
		`class C { m(): number { return 1 } } const c = new C(); const f = c.m; console.log([1].map(c.m), f());`,
		`class C { toString(): string { return "c" } } const c = new C(); console.log(` + "`${c}`" + `, String(c));`,
		`class C {} const a = new C(); const b = new C(); console.log(a === b, a !== b);`,
		`class C { x?: number } const c = new C(); console.log(c.x ?? 0);`,
		// instanceof and unions of classes.
		`class A { a = 1 } class B { b = 2 } function f(x: A | B): number { if (x instanceof A) { return x.a } return x.b }`,
		`class A {} class B extends A { b = 1 } function f(x: A): number { return x instanceof B ? x.b : 0 }`,
		`class A {} class B extends A {} function f(x: A): B | null { return x instanceof B ? x as B : null }`,
		`class A { a = 1 } class B { b = 1 } const xs = [new A(), new B()]; const y: (A | B)[] = xs;`,
		`class A {} class B extends A { b = 1 } function f(x: A | null): number { if (x instanceof B) { return x.b } return 0 }`,
	} {
		checkOK(t, src)
	}
}

func TestObjectsAndClassesReject(t *testing.T) {
	cases := []struct{ src, want string }{
		// Excess and missing properties.
		{`interface P { x: number } const p: P = { x: 1, y: 2 };`,
			"a.tsv:1:48: object literal may only specify known properties: 'y' does not exist in type P"},
		{`interface P { x: number; y: number } const p: P = { x: 1 };`,
			"a.tsv:1:51: property 'y' is missing in the object literal; type P requires it"},
		{`interface P { x: number } const a = { y: 1 }; const p: P = a;`,
			`a.tsv:1:60: cannot assign a value of type { y: number } to "p" of type P`},
		{`const o = { x: 1, x: 2 };`, `a.tsv:1:19: duplicate property "x" in the object literal`},
		{`const o = { x: null };`, `a.tsv:1:16: cannot infer the type of property "x" from null alone; annotate the object`},
		{`const o = { x: 1 }; console.log(o.y);`, "a.tsv:1:35: property 'y' does not exist on type { x: number }"},
		// Readonly.
		{`interface P { readonly x: number } const p: P = { x: 1 }; p.x = 2;`,
			"a.tsv:1:61: cannot assign to 'x' because it is a read-only property"},
		{`class C { readonly x = 1; m(): void { this.x = 2 } }`,
			"a.tsv:1:44: cannot assign to 'x' because it is a read-only property"},
		{`class C { constructor(readonly x: number) {} } const c = new C(1); c.x++;`,
			"a.tsv:1:70: cannot assign to 'x' because it is a read-only property"},
		{`interface R { readonly x: number } interface W { x: number } const r: R = { x: 1 }; const w: W = r;`,
			`a.tsv:1:98: cannot assign a value of type R to "w" of type W`},
		{`const xs: number[] = []; xs.length = 0;`, "a.tsv:1:29: cannot assign to 'length' because it is a read-only property"},
		{`class C { static readonly k = 1 } C.k = 2;`, "a.tsv:1:37: cannot assign to 'k' because it is a read-only property"},
		// Invariance of mutable properties.
		{`const a = { x: 1 }; const b: { x: number | null } = a;`,
			`a.tsv:1:53: cannot assign a value of type { x: number } to "b" of type { x: number | null }`},
		{`interface P { x: number; y?: number } const a = { x: 1 }; const p: P = a;`,
			`a.tsv:1:72: cannot assign a value of type { x: number } to "p" of type P`},
		// Access control.
		{`class A { private s = 1 } console.log(new A().s);`,
			"a.tsv:1:47: property 's' is private and only accessible within class 'A'"},
		{`class A { private m(): void {} } class B extends A { n(): void { this.m() } }`,
			"a.tsv:1:71: property 'm' is private and only accessible within class 'A'"},
		{`class A { protected p = 1 } console.log(new A().p);`,
			"a.tsv:1:49: property 'p' is protected and only accessible within class 'A' and its subclasses"},
		{`class A { protected p = 1 } class B extends A { f(a: A): number { return a.p } }`,
			"a.tsv:1:76: property 'p' is protected and only accessible through an instance of class 'B'"},
		{`class A { private p = 1 } const o: { p: number } = new A();`,
			`a.tsv:1:52: cannot assign a value of type A to "o" of type { p: number }`},
		// Abstract.
		{`abstract class A {} new A();`, `a.tsv:1:21: cannot create an instance of the abstract class "A"`},
		{`abstract class A { abstract m(): void; } class B extends A {}`,
			`a.tsv:1:48: class "B" must implement the abstract method "m" of "A"`},
		{`class A { abstract m(): void; }`, `a.tsv:1:20: abstract method "m" can only be declared in an abstract class`},
		{`abstract class A { abstract m(): void; } class B extends A { override m(): void { super.m() } }`,
			"a.tsv:1:89: abstract method 'm' cannot be called through 'super'"},
		// Definite assignment.
		{`class A { x: number; constructor() { console.log(this.x); this.x = 1 } }`,
			"a.tsv:1:55: field 'x' is read before it is assigned"},
		{`class A { x: number; constructor() {} }`,
			"a.tsv:1:11: field 'x' has no initializer and is not definitely assigned in the constructor"},
		{`class A { x: number }`, "a.tsv:1:11: field 'x' has no initializer and is not definitely assigned in the constructor"},
		{`class A { x: number; constructor(b: boolean) { if (b) { this.x = 1 } } }`,
			"a.tsv:1:11: field 'x' has no initializer and is not definitely assigned in the constructor"},
		{`class A { x: number; constructor(b: boolean) { if (b) { return } this.x = 1 } }`,
			"a.tsv:1:57: the constructor returns before field 'x' is assigned"},
		{`class A { x: number; constructor() { this.m(); this.x = 1 } m(): void {} }`,
			"a.tsv:1:38: 'this' cannot be used before field 'x' is assigned"},
		{`class A { x: number; constructor() { const f = () => this.x; this.x = 1 } }`,
			"a.tsv:1:54: 'this' cannot be used before field 'x' is assigned"},
		{`class A { x: number; y: number = this.x; constructor() { this.x = 1 } }`,
			"a.tsv:1:39: field 'x' is read before it is assigned"},
		{`class A { s = 1; constructor() { use(this) } } class B extends A { t = 2 } function use(a: A): void {}`,
			"a.tsv:1:38: 'this' cannot escape the constructor of 'A': subclass 'B' adds fields that are assigned after it"},
		{`class A { constructor(n: number) {} } class B extends A { constructor() { console.log(1); super(1) } }`,
			`a.tsv:1:59: the constructor of "B" must call super(...) as its first statement`},
		{`class A { constructor(n: number) {} } class B extends A { constructor() { super(this.x) } x = 1 }`,
			"a.tsv:1:81: 'this' cannot be used before 'super(...)' returns"},
		// Nominal classes.
		{`class A { x = 1 } class B { x = 1 } const b: B = new A();`, `a.tsv:1:50: cannot assign a value of type A to "b" of type B`},
		{`class A {} const a: A = {};`, "a.tsv:1:25: an object literal cannot have the class type A; classes are nominal, use 'new'"},
		{`class A {} class B {} console.log(new A() === new B());`,
			"a.tsv:1:43: operator '===' cannot be applied to A and B"},
		// instanceof narrowing must not survive a reassignment.
		{`class A {} class B extends A { b = 1 } function f(x: A): void { if (x instanceof B) { x = new A(); console.log(x.b) } }`,
			"a.tsv:1:114: property 'b' does not exist on class 'A'"},
		{`class A {} class B extends A { b = 1 } function f(x: A): void { if (!(x instanceof B)) { console.log(x.b) } }`,
			"a.tsv:1:104: property 'b' does not exist on class 'A'"},
		{`class A { a = 1 } class B { b = 1 } function f(x: A | B): number { return x.a }`,
			"a.tsv:1:77: cannot read 'a' of the union A | B; narrow it with 'instanceof' or a discriminant first"},
		{`class A {} class B {} function f(x: A): boolean { return x instanceof B }`,
			`a.tsv:1:60: a value of type A is never an instance of "B"`},
		{`class A {} function f(x: number): boolean { return x instanceof A }`,
			"a.tsv:1:54: the left side of 'instanceof' must be an object, found number"},
		{`class A {} class B {} function f(x: A): B { return x as B }`,
			"a.tsv:1:54: cannot convert A to B with 'as'; 'as' only narrows to a subclass"},
		{`class A {} class B extends A {} function f(x: A | null): B { return x as B }`,
			"a.tsv:1:71: 'x' is possibly null; check it with '!== null' before 'as B'"},
		// Property narrowing must not persist.
		{`const o: { x: number | null } = { x: 1 }; if (o.x !== null) { console.log(o.x + 1) }`,
			"a.tsv:1:76: 'x' is possibly null; check it with '!== null' or use '??' before '+'"},
		// this and super.
		{`function f(): void { console.log(this) }`, "a.tsv:1:34: 'this' is only available inside a class"},
		{`class C { static m(): void { console.log(this) } }`, "a.tsv:1:42: 'this' is not available in a static method"},
		{`class A { x = 1 } class B extends A { m(): number { return super.x } }`,
			"a.tsv:1:66: only methods of the base class are accessible through 'super'; use 'this.x'"},
		{`class C { m(): void { super.m() } }`, "a.tsv:1:23: 'super' is only available in a class that extends another"},
		// Overriding, implements and members.
		{`class A { m(): number { return 1 } } class B extends A { override m(): string { return "" } }`,
			`a.tsv:1:67: method "m" does not match the type () => number it has in "A": result string is not assignable to number`},
		{`interface I { m(): number } class C implements I { m(): string { return "" } }`,
			`a.tsv:1:48: class "C" does not implement "I": method 'm' has type () => string, not () => number`},
		{`interface I { x: number } class C implements I {}`, `a.tsv:1:46: class "C" does not implement "I": property 'x' is missing`},
		{`class A { x = 1 } class B extends A { x = 2 }`, `a.tsv:1:39: field "x" is already declared in base class "A"`},
		{`class A { x = 1; x = 2 }`, `a.tsv:1:18: member "x" is already declared at line 1`},
		{`class A { x = foo() }`, `a.tsv:1:11: field "x" needs a type annotation; only a literal or a non-generic 'new C(...)' initializer gives its type`},
		{`class A extends A {}`, `a.tsv:1:7: class "A" extends itself`},
		{`interface I extends I {}`, `a.tsv:1:11: interface "I" extends itself`},
		{`class A {} class A {}`, `a.tsv:1:18: type "A" is already declared at line 1`},
		// Calls and new.
		{`class P { constructor(x: number) {} } new P();`, `a.tsv:1:39: the constructor of "P" expects 1 argument(s), found 0`},
		{`class P { constructor(x: number) {} } new P("a");`, `a.tsv:1:45: argument 1 of "P" expects number, found string`},
		{`class P {} P();`, `a.tsv:1:12: class "P" must be called with 'new'`},
		{`class P {} const p = P;`, `a.tsv:1:22: class "P" cannot be used as a value; create an instance with 'new'`},
		{`new Q();`, `a.tsv:1:5: "Q" is not a class`},
		{`class C { m(n: number): void {} } new C().m();`, `a.tsv:1:44: "m" expects 1 argument(s), found 0`},
		{`class C { m(): void {} } const c = new C(); c.m = () => {};`, "a.tsv:1:47: cannot assign to method 'm'"},
		{`function f(c: { x: number } | null): number { return c.x }`,
			"a.tsv:1:54: 'c' is possibly null; check it with '!== null' or use '??' before reading 'x'"},
		// Printing.
		{"class A {} const a = new A(); console.log(`${a}`);",
			"a.tsv:1:46: a value of type A cannot be converted to a string; give it a 'toString(): string' method"},
		{`const o = { x: 1 }; console.log(String(o));`,
			"a.tsv:1:40: a value of type { x: number } cannot be converted to a string; give it a 'toString(): string' method"},
		{`class A {} console.log([new A()].join(","));`, "a.tsv:1:34: 'join' cannot print objects; map them to strings first"},
	}
	for _, c := range cases {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}
