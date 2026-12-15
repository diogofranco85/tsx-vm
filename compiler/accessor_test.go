package compiler

import (
	"strings"
	"testing"
)

func TestAccessorParsing(t *testing.T) {
	f := parseOK(t, `class A { static get s(): number { return 1 } set v(x: number) {} abstract get a(): string }`)
	var got []string
	for _, m := range f.Classes[0].Members {
		got = append(got, m.Name+"/"+m.Accessor+"/"+m.Prop)
	}
	want := "get$s/get/s set$v/set/v get$a/get/a"
	if strings.Join(got, " ") != want {
		t.Errorf("members = %v, want %s", got, want)
	}
	cases := []struct{ src, want string }{
		{`class A { get x() { return 1 } }`, "a.tsv:1:19: expected ':', found '{'"},
		{`class A { get x(a: number): number { return 1 } }`, "a.tsv:1:15: a getter takes no parameters"},
		{`class A { set x(): void {} }`, "a.tsv:1:15: a setter takes exactly one parameter"},
		{`class A { set x(a: number): number { return 1 } }`, "a.tsv:1:15: a setter returns nothing; remove the return type or use 'void'"},
		{`class A { set x(a?: number) {} }`, "a.tsv:1:15: the parameter of a setter cannot be optional, have a default, be a rest parameter or be decorated"},
		{`class A { get x(): void {} }`, "a.tsv:1:15: a getter must return a value"},
		{`class A { readonly get x(): number { return 1 } }`, "a.tsv:1:24: an accessor cannot be 'readonly'; leave out the setter instead"},
		{`class A { async get x(): number { return 1 } }`, "a.tsv:1:17: only a method can be 'async'"},
		{`class A { get x<T>(): number { return 1 } }`, "a.tsv:1:15: a getter cannot be generic"},
		{`class A { get x: number }`, "a.tsv:1:16: expected '(' after the name of a getter, found ':'"},
		{`class A { get$x(): number { return 1 } }`, "a.tsv:1:11: names starting with 'get$' or 'set$' are reserved for getters and setters"},
		{`function d(a: number): void {} class A { @d get x(): number { return 1 } }`, "a.tsv:1:42: decorators on getters and setters are not supported; decorate a field or a method"},
	}
	for _, c := range cases {
		if got := parseErr(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
	parseOK(t, `class A { get = 1; set(): void {} get(): number { return 1 } }`)
}

func TestAccessorsCheck(t *testing.T) {
	for _, src := range []string{
		`class A { v = 1; get x(): number { return this.v } set x(n: number) { this.v = n } } const a = new A(); a.x = 2; a.x += 1; a.x++; console.log(a.x);`,
		`class A { get x(): number { return 1 } } console.log(new A().x);`,
		`class A { set x(n: number) {} } new A().x = 1;`,
		`abstract class A { abstract get x(): number } class B extends A { override get x(): number { return 1 } } const a: A = new B(); console.log(a.x);`,
		`class A { static get x(): number { return 1 } static set x(n: number) {} } A.x = A.x + 1; A.x++;`,
		`class A { private get x(): number { return 1 } f(): number { return this.x } }`,
		`class B<T> { constructor(private v: T) {} get value(): T { return this.v } } console.log(new B<string>("a").value);`,
		`interface I { get x(): number; set x(v: number) } interface R { get y(): number } const o: I = { x: 1 }; const r: R = { y: 1 }; console.log(r.y);`,
		`class A { get x(): number { return 1 } set x(n: number) {} } class B extends A { override get x(): number { return 2 } } const b = new B(); b.x = 1;`,
	} {
		checkOK(t, src)
	}
}

func TestAccessorsReject(t *testing.T) {
	cases := []struct{ src, want string }{
		{`class A { get x(): number { return 1 } } new A().x = 2;`, "a.tsv:1:50: cannot assign to 'x': it has a getter but no setter"},
		{`class A { get x(): number { return 1 } } new A().x += 2;`, "a.tsv:1:50: cannot assign to 'x': it has a getter but no setter"},
		{`class A { get x(): number { return 1 } } new A().x++;`, "a.tsv:1:50: cannot assign to 'x': it has a getter but no setter"},
		{`class A { static get x(): number { return 1 } } A.x = 2;`, "a.tsv:1:51: cannot assign to 'x': it has a getter but no setter"},
		{`class A { set x(n: number) {} } console.log(new A().x);`, "a.tsv:1:53: cannot read 'x': it has a setter but no getter"},
		{`class A { set x(n: number) {} } new A().x += 1;`, "a.tsv:1:41: cannot read 'x': it has a setter but no getter"},
		{`class A { get x(): number { return 1 } set x(n: string) {} }`, "a.tsv:1:15: the getter of 'x' returns number but its setter takes string; both must have the same type"},
		{`class A { private get x(): number { return 1 } set x(n: number) {} }`, "a.tsv:1:23: the getter and the setter of 'x' must have the same visibility"},
		{`class A { x = 1; get x(): number { return 1 } }`, `a.tsv:1:22: member "x" is already declared at line 1; a getter or setter cannot share a name with a field or method`},
		{`class A { x(): number { return 1 } get x(): number { return 1 } }`, `a.tsv:1:40: member "x" is already declared at line 1; a getter or setter cannot share a name with a field or method`},
		{`class A { get x(): number { return 1 } x = 1 }`, "a.tsv:1:40: member \"x\" is already declared at line 1; a getter or setter cannot share a name with a field or method"},
		{`class A { get x(): number { return 1 } } class B extends A { get x(): number { return 2 } }`,
			`a.tsv:1:66: getter "x" overrides a getter of "A" and must be declared 'override'`},
		{`class A { get x(): number { return 1 } } class B extends A { override set x(n: number) {} }`,
			`a.tsv:1:75: setter "x" is marked 'override' but base class has no such setter`},
		{`class A { final get x(): number { return 1 } } class B extends A { override get x(): number { return 2 } }`,
			`a.tsv:1:81: getter "x" is final in "A" and cannot be overridden`},
		{`class A { get x(): number { return 1 } } class B extends A { x = 3 }`,
			`a.tsv:1:62: field "x" conflicts with a getter or setter of base class "A"`},
		{`class A { x = 3 } class B extends A { get x(): number { return 1 } }`,
			`a.tsv:1:43: getter "x" conflicts with a field of base class "A"`},
		{`class A { m(): void {} } class B extends A { get m(): number { return 1 } }`,
			"a.tsv:1:50: getter \"m\" conflicts with a method of base class \"A\""},
		{`class A { get m(): number { return 1 } } class B extends A { m(): void {} }`,
			`a.tsv:1:62: method "m" conflicts with a getter or setter of base class "A"`},
		{`abstract class A { abstract get x(): number } class B extends A {}`,
			"a.tsv:1:53: class \"B\" must implement the abstract getter \"x\" of \"A\""},
		{`class A { abstract get x(): number }`, `a.tsv:1:24: abstract getter "x" can only be declared in an abstract class`},
		{`class A { private get x(): number { return 1 } } console.log(new A().x);`,
			"a.tsv:1:70: property 'x' is private and only accessible within class 'A'"},
		{`class A { get x(): number | null { return null } } const a = new A(); if (a.x !== null) { console.log(a.x + 1) }`,
			"a.tsv:1:104: 'x' is possibly null; check it with '!== null' or use '??' before '+'"},
		{`class A { get x(): number { return 1 } } interface I { readonly x: number } const i: I = new A();`,
			"a.tsv:1:90: cannot assign a value of type A to \"i\" of type I"},
		{`class A { get x(): number { return 1 } } class B extends A { constructor() { super(); this.x } }`,
			"a.tsv:1:92: getter 'x' can be overridden and is used through 'this' in a constructor; make it 'final' or 'private', or the class 'final'"},
	}
	for _, c := range cases {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestAccessorCodegen(t *testing.T) {
	p := buildOK(t, `class C { n = 0; get x(): number { return this.n } set x(v: number) { this.n = v } }
		function mk(): C { return new C() }
		mk().x += 1`)
	mod := code(t, p, ModuleName)
	// The receiver is evaluated once, then the getter and the setter are called on it.
	if strings.Count(mod, "CALL ") != 3 || strings.Contains(mod, "GET_FIELD") {
		t.Errorf("module code = %s", mod)
	}
	p = buildOK(t, `abstract class S { abstract get a(): number }
		class Q extends S { override get a(): number { return 1 } }
		class R extends Q { override get a(): number { return 2 } }
		function f(s: S): number { return s.a }`)
	if got := code(t, p, "f"); got != "LOAD_LOCAL INVOKE_VIRTUAL RET_VAL HALT RET" {
		t.Errorf("f = %s", got)
	}
	if !strings.Contains(p.Disassemble(), "get$a") {
		t.Errorf("the hidden method is not in the vtable listing")
	}
}
