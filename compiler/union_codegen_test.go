package compiler

import (
	"strings"
	"testing"
)

func TestSwitchLowering(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"string cases take SWITCH_STR",
			`function f(s: string): number { switch (s) { case "b": return 1; case "a": return 2 } return 0 }`,
			"LOAD_LOCAL SWITCH_STR PUSH_CONST RET_VAL PUSH_CONST RET_VAL"},
		{"a numeric enum takes SWITCH_I32",
			`enum D { N, S = 5 } function f(d: D): number { switch (d) { case D.N: return 1; case D.S: return 2 } }`,
			"LOAD_LOCAL NUM_TO_I32 SWITCH_I32 PUSH_CONST RET_VAL PUSH_CONST RET_VAL"},
		{"a small integer literal union takes SWITCH_I32",
			`function f(n: 0 | 1 | 2): number { switch (n) { case 0: return 1; default: return 2 } }`,
			"LOAD_LOCAL NUM_TO_I32 SWITCH_I32"},
		{"a plain number is a compare chain, since NUM_TO_I32 could trap",
			`function f(n: number): number { switch (n) { case 1: return 1; case 2: return 2 } return 0 }`,
			"LOAD_LOCAL STORE_LOCAL LOAD_LOCAL PUSH_CONST EQ_NUM JUMP_IF_TRUE LOAD_LOCAL PUSH_CONST EQ_NUM JUMP_IF_TRUE JUMP"},
		{"a fractional literal is a compare chain",
			`function f(n: 0.5 | 1): number { switch (n) { case 0.5: return 1; case 1: return 2 } }`,
			"STORE_LOCAL LOAD_LOCAL PUSH_CONST EQ_NUM JUMP_IF_TRUE"},
		{"a non-constant case is a compare chain",
			`function f(s: string, t: string): number { switch (s) { case t: return 1 } return 0 }`,
			"STORE_LOCAL LOAD_LOCAL LOAD_LOCAL EQ_STR JUMP_IF_TRUE JUMP"},
		{"a boolean is a compare chain",
			`function f(b: boolean): number { switch (b) { case true: return 1; case false: return 0 } }`,
			"STORE_LOCAL LOAD_LOCAL PUSH_TRUE EQ_BOOL JUMP_IF_TRUE"},
		{"break jumps out of the switch",
			`function f(s: string): number { let r = 0; switch (s) { case "a": r = 1; break; default: r = 2 } return r }`,
			"SWITCH_STR PUSH_CONST STORE_LOCAL JUMP PUSH_CONST STORE_LOCAL LOAD_LOCAL RET_VAL"},
		{"typeof compiles to TYPEOF_IS, and !== adds NOT",
			`function f(x: number | string): boolean { return typeof x === "string" || typeof x !== "number" }`,
			"LOAD_LOCAL TYPEOF_IS JUMP_IF_TRUE LOAD_LOCAL TYPEOF_IS NOT"},
		{"an enum member is a constant",
			`enum C { R = "r" } function f(): string { return C.R }`, "PUSH_CONST RET_VAL"},
	}
	for _, c := range cases {
		got := code(t, buildOK(t, c.src), "f")
		if !strings.Contains(got, c.want) {
			t.Errorf("%s:\n  got  %s\n  want %s", c.name, got, c.want)
		}
	}
}

func TestSwitchTableKeysAreSorted(t *testing.T) {
	p := buildOK(t, `function f(s: string): number { switch (s) { case "b": return 1; case "a": return 2; case "c": return 3 } return 0 }
		enum E { Z = 9, A = -3, M = 0 }
		function g(e: E): number { switch (e) { case E.Z: return 1; case E.A: return 2; case E.M: return 3 } }`)
	text := p.Disassemble()
	for _, want := range []string{
		"case \"a\"        -> ", "case -3         -> ",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("disassembly is missing %q:\n%s", want, text)
		}
	}
	if a, b := strings.Index(text, `case "a"`), strings.Index(text, `case "b"`); a > b {
		t.Errorf("string keys are not sorted:\n%s", text)
	}
	if a, b := strings.Index(text, "case -3"), strings.Index(text, "case 9 "); a > b {
		t.Errorf("i32 keys are not sorted:\n%s", text)
	}
}
