package compiler

import (
	"strings"
	"testing"
)

func TestOverrideRules(t *testing.T) {
	ok := []string{
		`class A { m(): number { return 1 } } class B extends A { override m(): number { return 2 } }`,
		// covariant result, contravariant parameter, wider visibility
		`class A {} class B extends A {} class P { protected m(x: B): A { return new A() } }
		 class Q extends P { override m(x: A): B { return new B() } }`,
		`class P { protected m(): void {} } class Q extends P { override m(): void {} }`,
		`class A { final m(): void {} } class B extends A {}`,
		`final class A { m(): void {} constructor() { this.m() } }`,
		`class A { private p(): void {} final f(): void {} constructor() { this.p(); this.f() } }`,
		`interface I { m(): void } class A implements I { m(): void {} }`,
	}
	for _, src := range ok {
		if got := checkSrc(t, src); got != "" {
			t.Errorf("%s\n  unexpected %s", src, got)
		}
	}
	bad := []struct{ src, want string }{
		{`class A { m(): void {} } class B extends A { m(): void {} }`,
			`a.tsv:1:46: method "m" overrides a method of "A" and must be declared 'override'`},
		{`class A {} class B extends A { override m(): void {} }`,
			`a.tsv:1:41: method "m" is marked 'override' but base class has no such method`},
		{`abstract class A { abstract m(): void; } class B extends A { m(): void {} }`,
			`a.tsv:1:62: method "m" overrides a method of "A" and must be declared 'override'`},
		{`interface I { m(): void } class A implements I { override m(): void {} }`,
			`a.tsv:1:59: method "m" is marked 'override' but base class has no such method`},
		{`class A { final m(): void {} } class B extends A { override m(): void {} }`,
			`a.tsv:1:61: method "m" is final in "A" and cannot be overridden`},
		{`final class A {} class B extends A {}`, `a.tsv:1:34: cannot extend the final class "A"`},
		{`class A { m(): void {} } class B extends A { override protected m(): void {} }`,
			`a.tsv:1:65: method "m" cannot be less visible than it is in "A"`},
		{`class A {} class B extends A {} class P { m(x: A): void {} }
		 class Q extends P { override m(x: B): void {} }`,
			`a.tsv:2:33: method "m" does not match the type (A) => void it has in "P": parameter 1 is B, which does not accept A`},
		{`class A { m(): number { return 1 } } class B extends A { override m(): string { return "" } }`,
			`a.tsv:1:67: method "m" does not match the type () => number it has in "A": result string is not assignable to number`},
		{`class A { m(): void {} constructor() { this.m() } }`,
			`a.tsv:1:45: method 'm' can be overridden and is called through 'this' in a constructor; make it 'final' or 'private', or the class 'final'`},
		// a field initializer reaching `this` is already refused by definite assignment
		{`class A { m(): number { return 1 } x: number = 1; y: number = this.m() }`,
			`a.tsv:1:63: 'this' cannot be used before field 'y' is assigned`},
	}
	for _, c := range bad {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestFinalMethodIsDirect(t *testing.T) {
	p := buildOK(t, `class A { final m(): number { return 1 } }
		class B extends A {}
		function f(a: A): number { return a.m() }`)
	if got := code(t, p, "f"); got != "LOAD_LOCAL CALL RET_VAL HALT RET" {
		t.Errorf("f = %s", got)
	}
}

func TestOverrideModifiersParse(t *testing.T) {
	for src, want := range map[string]string{
		`class A { final final m(): void {} }`:     `a.tsv:1:17: 'final' modifier already seen`,
		`class A { static static m(): void {} }`:   `a.tsv:1:18: 'static' modifier already seen`,
		`class A { readonly readonly x = 1 }`:      `a.tsv:1:20: 'readonly' modifier already seen`,
		`abstract final class A {}`:                `a.tsv:1:10: a class cannot be both 'abstract' and 'final'`,
		`final abstract class A {}`:                `a.tsv:1:7: a class cannot be both 'abstract' and 'final'`,
		`class A { final constructor() {} }`:       `a.tsv:1:11: a constructor takes no modifiers other than public, private or protected`,
		`class A { final x = 1 }`:                  `a.tsv:1:11: a field cannot be 'abstract', 'override' or 'final'`,
		`class A { override x = 1 }`:               `a.tsv:1:11: a field cannot be 'abstract', 'override' or 'final'`,
		`class A { static override m(): void {} }`: `a.tsv:1:27: a static method cannot be 'override' or 'final'`,
	} {
		if got := parseErr(t, src); got != want {
			t.Errorf("%s\n  got  %s\n  want %s", src, got, want)
		}
	}
}

func TestCtorThisCallInArrowIsRejected(t *testing.T) {
	const tail = ` m(): void {} }`
	for _, body := range []string{
		`constructor() { [1].forEach(n => this.m()) }`,
		`constructor() { const f = () => this.m(); f() }`,
		`constructor() { this.m() }`,
	} {
		got := checkSrc(t, `class A { `+body+tail)
		if !strings.Contains(got, "method 'm' can be overridden and is called through 'this' in a constructor;") {
			t.Errorf("%s\n  got %q", body, got)
		}
	}
	if got := checkSrc(t, `class A { constructor() {} f(): void { [1].forEach(n => this.m()) } m(): void {} }`); got != "" {
		t.Errorf("a method body must be fine: %s", got)
	}
}

func TestMoreOverrideErrors(t *testing.T) {
	for src, want := range map[string]string{
		`class A { private m(): void {} } class B extends A { override m(): void {} }`:                            `cannot override the private method`,
		`class A { abstract final m(): void }`:                                                                    `final`,
		`class A { m(): void {} } class B extends A { override m(): void {} } class C extends B { m(): void {} }`: `must be declared 'override'`,
	} {
		if got := checkSrcAny(t, src); !strings.Contains(got, want) {
			t.Errorf("%s\n  got %q, want %q", src, got, want)
		}
	}
}

func TestOverriddenMethodIsVirtual(t *testing.T) {
	p := buildOK(t, `class A { m(): number { return 1 } }
		class B extends A { override m(): number { return 2 } }
		function f(a: A): number { return a.m() }`)
	if got := code(t, p, "f"); got != "LOAD_LOCAL INVOKE_VIRTUAL RET_VAL HALT RET" {
		t.Errorf("f = %s", got)
	}
}

// checkSrcAny returns the parse or check error of src.
func checkSrcAny(t *testing.T, src string) string {
	t.Helper()
	f, err := Parse(src, "a.tsv")
	if err != nil {
		return err.Error()
	}
	if _, err := Check(f); err != nil {
		return err.Error()
	}
	return ""
}
