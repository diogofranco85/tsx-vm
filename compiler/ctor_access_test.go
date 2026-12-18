package compiler

import "testing"

func TestConstructorAccess(t *testing.T) {
	ok := []string{
		`class C { private constructor(public x: number) {} static make(): C { return new C(1) } } console.log(C.make().x)`,
		`class B { protected constructor() {} } class D extends B { constructor() { super() } static mk(): D { return new D() } } console.log(D.mk() === D.mk())`,
		`class P { public constructor() {} } console.log(new P() === new P())`,
		`class S { private constructor() {} static all(): S[] { return [1, 2].map((i) => new S()) } } console.log(S.all().length)`,
	}
	for _, src := range ok {
		if msg := checkSrc(t, src); msg != "" {
			t.Errorf("%s\n  rejected: %s", src, msg)
		}
	}
	bad := []struct{ src, want string }{
		{`class C { private constructor() {} } const c = new C()`,
			`a.tsv:1:48: constructor of class 'C' is private and only accessible within the class declaration`},
		{`class B { protected constructor() {} } const b = new B()`,
			`a.tsv:1:50: constructor of class 'B' is protected and only accessible within the class declaration and its subclasses`},
		{`class B { private constructor() {} } class D extends B { constructor() { super() } }`,
			`a.tsv:1:79: constructor of class 'B' is private and only accessible within the class declaration`},
	}
	for _, c := range bad {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}
