package compiler

import "testing"

func TestParsesClassDeclarations(t *testing.T) {
	f := parseOK(t, `abstract class Shape extends Base implements A, B {
		static count = 0
		private readonly id: number
		label?: string
		constructor(public x: number, private y: number, z: number) { super(x) }
		abstract area(): number;
		protected describe(n: number): string { return "" }
		static make(): void {}
	}`)
	if len(f.Classes) != 1 || len(f.Stmts) != 1 {
		t.Fatalf("classes = %d, stmts = %d, want 1 and 1 (the ClassStmt)", len(f.Classes), len(f.Stmts))
	}
	d := f.Classes[0]
	if !d.Abstract || d.Name != "Shape" || d.Extends.Name != "Base" || len(d.Implements) != 2 || d.Implements[1].Name != "B" {
		t.Errorf("header = %+v", d)
	}
	if len(d.Members) != 6 {
		t.Fatalf("members = %d, want 6", len(d.Members))
	}
	m := d.Members
	if !m[0].Static || m[0].Value == nil {
		t.Errorf("static field = %+v", m[0])
	}
	if m[1].Access != "private" || !m[1].Readonly || m[1].Type.Name != "number" {
		t.Errorf("private readonly field = %+v", m[1])
	}
	if !m[2].Optional {
		t.Errorf("optional field = %+v", m[2])
	}
	if !m[3].Abstract || m[3].Fn == nil || m[3].Fn.Body != nil || !m[3].Fn.Method {
		t.Errorf("abstract method = %+v", m[3])
	}
	if m[4].Access != "protected" || m[4].Fn.Body == nil {
		t.Errorf("protected method = %+v", m[4])
	}
	if !m[5].Static || m[5].Fn.Method {
		t.Errorf("static method = %+v", m[5])
	}
	ps := d.Ctor.Params
	if len(ps) != 3 || !ps[0].Property || ps[0].Access != "" || ps[1].Access != "private" || ps[2].Property {
		t.Errorf("constructor params = %+v", ps)
	}
	if !isSuperCall(d.Ctor.Body.Stmts[0]) {
		t.Errorf("super call not parsed: %#v", d.Ctor.Body.Stmts[0])
	}
}

func TestParsesInterfacesAndObjectTypes(t *testing.T) {
	f := parseOK(t, `interface I extends J, K { readonly x: number; y?: string, m(a: number): void
		new: boolean }
		type P = { a: number[]; b: { c: string } }`)
	d := f.Interfaces[0]
	if d.Name != "I" || len(d.Extends) != 2 || len(d.Props) != 4 {
		t.Fatalf("interface = %+v", d)
	}
	p := d.Props
	if !p[0].Readonly || !p[1].Optional || !p[2].Method || !p[2].Type.IsFunc || p[3].Name != "new" {
		t.Errorf("members = %+v %+v %+v %+v", p[0], p[1], p[2], p[3])
	}
	obj := f.Aliases[0].Type
	if !obj.IsObject || len(obj.Props) != 2 || !obj.Props[1].Type.IsObject {
		t.Errorf("object type = %s", obj)
	}
}

func TestParsesObjectExpressions(t *testing.T) {
	f := parseOK(t, `const o = { a: 1, b, "c": 2, class: 3, }
		const n = new Point(1, 2)
		o.a += 1
		this.x++
		const ok = n instanceof Point && n.x < 2
		const q = n as Point`)
	lit := f.Stmts[0].(*VarDecl).Value.(*ObjectLit)
	if len(lit.Props) != 4 || lit.Props[1].Value.(*Ident).Name != "b" || lit.Props[3].Name != "class" {
		t.Errorf("object literal = %+v", lit.Props)
	}
	if ne := f.Stmts[1].(*VarDecl).Value.(*NewExpr); ne.Class != "Point" || len(ne.Args) != 2 {
		t.Errorf("new = %+v", ne)
	}
	if a := f.Stmts[2].(*ExprStmt).Expr.(*Assign); a.Combined == nil || a.Target.(*Member).Name != "a" {
		t.Errorf("compound member assignment = %+v", a)
	}
	if u := f.Stmts[3].(*ExprStmt).Expr.(*Update); u.Target.(*Member).Object.(*ThisExpr) == nil {
		t.Errorf("this.x++ = %+v", u)
	}
	and := f.Stmts[4].(*VarDecl).Value.(*Binary)
	if and.Op != PuncAnd || and.Left.(*Binary).Op != KwInstanceof {
		t.Errorf("instanceof precedence: %+v", and)
	}
	if as := f.Stmts[5].(*VarDecl).Value.(*AsExpr); as.Type.Name != "Point" {
		t.Errorf("as = %+v", as)
	}
}

func TestClassSyntaxErrors(t *testing.T) {
	cases := []struct{ src, want string }{
		{"class A { get x(): number { return 1 } }", "a.tsv:1:11: getters and setters are not supported yet; use a method"},
		{"class A { x }", "a.tsv:1:11: field 'x' needs a type annotation or an initializer"},
		{"class A { abstract m(): void {} }", "a.tsv:1:20: abstract method 'm' cannot have a body"},
		{"class A { constructor() {} constructor() {} }", "a.tsv:1:28: a class may have only one constructor"},
		{"class A { private constructor() {} }", "a.tsv:1:11: a constructor takes no modifiers"},
		{"class A { readonly m(): void {} }", "a.tsv:1:20: a method cannot be 'readonly'"},
		{"function f(): void { class A {} }", "a.tsv:1:22: classes must be declared at top level"},
		{"const o = { m() { } }", "a.tsv:1:14: methods in object literals are not supported; use an arrow function property"},
		{"const o = { a: 1 b: 2 }", "a.tsv:1:18: expected ',' or '}' in the object literal, found identifier 'b'"},
		{"const p = new Point", "a.tsv:1:20: expected '(' after 'new Point', found end of file"},
		{"const s = super", "a.tsv:1:16: 'super' must be called or followed by '.', found end of file"},
		{"interface I { x: number y: number }", "a.tsv:1:25: expected ';' or '}' after a member, found identifier 'y'"},
		{"class C { m(): void { this = new C() } }", "a.tsv:1:28: left side of an assignment must be a variable, a property or an array element"},
		{"function f(private x: number): void {}", "a.tsv:1:20: expected ':', found identifier 'x'"},
	}
	for _, c := range cases {
		if got := parseErr(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}
