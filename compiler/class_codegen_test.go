package compiler

import (
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

func code(t *testing.T, p *vm.Program, name string) string {
	t.Helper()
	return strings.Join(mnemonics(fnNamed(t, p, name)), " ")
}

func TestFieldAccessAndConstruction(t *testing.T) {
	p := buildOK(t, `class P { constructor(public x: number, public y: number) {} }
		const p = new P(1, 2)
		p.x += p.y
		const o = { a: 1, b: "s" }
		o.a++
		console.log(o.b)`)
	if got := code(t, p, "P.constructor"); got != "LOAD_LOCAL LOAD_LOCAL SET_FIELD LOAD_LOCAL LOAD_LOCAL SET_FIELD RET" {
		t.Errorf("constructor = %s", got)
	}
	mod := code(t, p, ModuleName)
	for _, want := range []string{
		"NEW DUP PUSH_CONST PUSH_CONST CALL STORE_GLOBAL",
		// p.x += p.y reads p once for the target, once for the operand.
		"LOAD_GLOBAL LOAD_GLOBAL GET_FIELD LOAD_GLOBAL GET_FIELD ADD_NUM SET_FIELD",
		// An object literal allocates its shape and stores each entry.
		"NEW DUP PUSH_CONST SET_FIELD DUP PUSH_CONST SET_FIELD STORE_GLOBAL",
		// o has a structural type, which any object with its members may
		// hold, so it is read through the view.
		"LOAD_GLOBAL LOAD_GLOBAL GET_PROP PUSH_CONST ADD_NUM SET_PROP",
	} {
		if !strings.Contains(mod, want) {
			t.Errorf("module code is missing %q:\n%s", want, mod)
		}
	}
	text := p.Disassemble()
	for _, want := range []string{
		"class P  fields=[x:0 value y:1 value]  vtable=0",
		"object shape { a: number; b: string }  fields=[a:0 value b:1 ptr]",
		"; P.x", "; { a: number; b: string }.a",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("disassembly is missing %q:\n%s", want, text)
		}
	}
}

func TestCompoundAssignmentEvaluatesTheObjectOnce(t *testing.T) {
	p := buildOK(t, `class C { n = 0 }
		function get(): C { return new C() }
		get().n += 1`)
	mod := code(t, p, ModuleName)
	if strings.Count(mod, "CALL") != 1 || !strings.Contains(mod, "CALL DUP STORE_LOCAL LOAD_LOCAL GET_FIELD") {
		t.Errorf("module code = %s", mod)
	}
}

func TestVirtualAndDevirtualizedCalls(t *testing.T) {
	p := buildOK(t, `abstract class S { abstract area(): number; twice(): number { return this.area() * 2 } }
		class Q extends S { override area(): number { return 1 } }
		class R extends Q { override area(): number { return 2 } }
		const s: S = new R()
		const r = new R()
		console.log(s.twice(), s.area(), r.area())`)
	mod := code(t, p, ModuleName)
	// twice is never overridden: a direct CALL. area is: INVOKE_VIRTUAL,
	// except on R, which nothing extends.
	if !strings.Contains(mod, "LOAD_GLOBAL CALL LOAD_GLOBAL INVOKE_VIRTUAL LOAD_GLOBAL CALL CALL_NATIVE") {
		t.Errorf("module code = %s", mod)
	}
	if got := code(t, p, "S.twice"); !strings.HasPrefix(got, "LOAD_LOCAL INVOKE_VIRTUAL") {
		t.Errorf("S.twice = %s", got)
	}
	text := p.Disassemble()
	for _, want := range []string{"INVOKE_VIRTUAL   @1, 0, 0   ; S.area",
		"methods=[area:0 abstract twice:1 S.twice]", "class R extends Q", "methods=[area:0 R.area twice:1 S.twice]"} {
		if !strings.Contains(text, want) {
			t.Errorf("disassembly is missing %q:\n%s", want, text)
		}
	}
}

func TestSuperCallsAreDirect(t *testing.T) {
	p := buildOK(t, `class A { constructor(public n: number) {} m(): number { return 1 } }
		class B extends A { constructor() { super(5) } override m(): number { return super.m() + 1 } }`)
	if got := code(t, p, "B.constructor"); got != "LOAD_LOCAL PUSH_CONST CALL RET" {
		t.Errorf("B.constructor = %s", got)
	}
	if got := code(t, p, "B.m"); !strings.HasPrefix(got, "LOAD_LOCAL CALL PUSH_CONST ADD_NUM RET_VAL") {
		t.Errorf("B.m = %s", got)
	}
}

func TestStructuralAccessGoesThroughViews(t *testing.T) {
	p := buildOK(t, `interface I { x: number; m(): number }
		function f(i: I): number { i.x = 2; return i.x + i.m() }
		class C { constructor(public x: number) {} m(): number { return this.x } }
		console.log(f(new C(1)), f({ x: 1, m: () => 3 }))`)
	if got := code(t, p, "f"); got != "LOAD_LOCAL PUSH_CONST SET_PROP LOAD_LOCAL GET_PROP LOAD_LOCAL INVOKE_INTERFACE ADD_NUM RET_VAL HALT RET" {
		t.Errorf("f = %s", got)
	}
	text := p.Disassemble()
	for _, want := range []string{"interface I  fields=[x:0 value]  methods=[m:0 view]  vtable=1", "; I.x", "; I.m"} {
		if !strings.Contains(text, want) {
			t.Errorf("disassembly is missing %q:\n%s", want, text)
		}
	}
}

func TestBoundMethodValues(t *testing.T) {
	p := buildOK(t, `class C { constructor(private k: number) {} scale(n: number): number { return n * this.k } }
		const c = new C(2)
		console.log([1, 2].map(c.scale))`)
	mod := code(t, p, ModuleName)
	// The receiver is evaluated once into a hidden local, then captured.
	if !strings.Contains(mod, "LOAD_GLOBAL STORE_LOCAL MAKE_CLOSURE") {
		t.Errorf("module code = %s", mod)
	}
	bound := fnNamed(t, p, "bound scale")
	if len(bound.Upvalues) != 1 || bound.Upvalues[0].Cell || !bound.Upvalues[0].FromLocal {
		t.Errorf("bound upvalues = %+v, want the receiver by value", bound.Upvalues)
	}
	if got := code(t, p, "bound scale"); got != "LOAD_UPVALUE LOAD_LOCAL CALL RET_VAL" {
		t.Errorf("bound closure = %s", got)
	}
}

func TestInstanceofCastAndToString(t *testing.T) {
	p := buildOK(t, `class A { toString(): string { return "a" } }
		class B extends A {}
		function f(x: A): string { return x instanceof B ? `+"`${x}`"+` : String(x as B) }`)
	if got := code(t, p, "f"); got != "LOAD_LOCAL IS_TYPE JUMP_IF_FALSE LOAD_LOCAL CALL JUMP LOAD_LOCAL CAST CALL RET_VAL HALT RET" {
		t.Errorf("f = %s", got)
	}
}

func TestStaticMembersAreGlobals(t *testing.T) {
	p := buildOK(t, `console.log(1)
		class C { static n = 1; static inc(): void { C.n++ } }
		C.inc()`)
	if got := code(t, p, "C.inc"); got != "LOAD_GLOBAL PUSH_CONST ADD_NUM STORE_GLOBAL RET" {
		t.Errorf("C.inc = %s", got)
	}
	if !strings.Contains(p.Disassemble(), "global C.n") {
		t.Errorf("disassembly does not name the static global:\n%s", p.Disassemble())
	}
}
