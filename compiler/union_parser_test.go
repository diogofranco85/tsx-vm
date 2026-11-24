package compiler

import "testing"

func TestSwitchShape(t *testing.T) {
	got := stmts(t, `switch (x) { case 1: case 2: f(); break; case "a": { g() } default: return }`)
	want := `(switch x (case 1) (case 2 (call f) (break)) (case "a" (block (call g))) (default (return)))`
	if len(got) != 1 || got[0] != want {
		t.Errorf("got %v\nwant %s", got, want)
	}
	eq(t, stmts(t, `switch (s.kind) {}`), []string{"(switch s.kind)"})
}

func TestSwitchSyntaxErrors(t *testing.T) {
	cases := []struct{ src, want string }{
		{"function main(): void {\nswitch (x) { default: f(); case 1: g() }\n}",
			"a.tsv:2:28: 'default' must be the last clause of a switch"},
		{"function main(): void {\nswitch (x) { f() }\n}", "a.tsv:2:14: expected 'case' or 'default', found identifier 'f'"},
		{"function main(): void {\nswitch (x) { case 1 f() }\n}", "a.tsv:2:21: expected ':', found identifier 'f'"},
		{"function main(): void {\nenum E { A }\n}", "a.tsv:2:1: enums must be declared at top level"},
	}
	for _, c := range cases {
		if got := parseErr(t, c.src); got != c.want {
			t.Errorf("%q\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestEnumShape(t *testing.T) {
	f := parseOK(t, `enum E { A, B = 5, "C D" = "x", } const enum K { Z }`)
	if len(f.Enums) != 2 {
		t.Fatalf("got %d enums", len(f.Enums))
	}
	e := f.Enums[0]
	if e.Name != "E" || e.Const || len(e.Members) != 3 {
		t.Fatalf("enum E = %+v", e)
	}
	if e.Members[0].Value != nil || sexpr(e.Members[1].Value) != "5" || e.Members[2].Name != "C D" ||
		sexpr(e.Members[2].Value) != `"x"` {
		t.Errorf("members = %+v %+v %+v", e.Members[0], e.Members[1], e.Members[2])
	}
	if !f.Enums[1].Const || f.Enums[1].Name != "K" {
		t.Errorf("const enum = %+v", f.Enums[1])
	}
}

func TestLiteralTypesParse(t *testing.T) {
	f := parseOK(t, `type T = "a" | -1 | 2.5 | true | false | null; let x: "on"[] = ["on"]`)
	n := f.Aliases[0].Type
	if len(n.Members) != 6 {
		t.Fatalf("members = %d", len(n.Members))
	}
	for i, want := range []string{`"a"`, "-1", "2.5", "true", "false"} {
		if got := sexpr(n.Members[i].Literal); got != want {
			t.Errorf("member %d = %s, want %s", i, got, want)
		}
	}
	if n.Members[5].Name != "null" {
		t.Errorf("null member = %+v", n.Members[5])
	}
	decl := f.Stmts[0].(*VarDecl)
	if decl.Declared.Elem == nil || sexpr(decl.Declared.Elem.Literal) != `"on"` {
		t.Errorf(`"on"[] parsed as %s`, decl.Declared)
	}
}

func TestTypeofParsesAsUnary(t *testing.T) {
	eq(t, []string{sexpr(parseExpr(t, `typeof x === "string"`))}, []string{`(=== (typeof x) "string")`})
}
