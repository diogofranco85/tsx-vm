package compiler

import (
	"strings"
	"testing"
)

const decHead = `import { ClassDecorator, MethodDecorator, FieldDecorator, ParameterDecorator, MetadataKey } from "tsv:decorators"
function cls(ctx: ClassDecorator): void { }
function meth(ctx: MethodDecorator): void { }
function fld(ctx: FieldDecorator): void { }
function prm(ctx: ParameterDecorator): void { }
function bad(ctx: ClassDecorator): number { return 1 }
function table(name: string): (ctx: ClassDecorator) => void { return (ctx: ClassDecorator): void => { } }
`

func TestDecoratorParserShapes(t *testing.T) {
	f := parseOK(t, `@a.b(1, "x") @c export class K { @m static s: number = 1; @n(2) go(@p x: number, @q @r y: string): void {} constructor(@p z: number) {} }`)
	k := f.Classes[0]
	if len(k.Decorators) != 2 || k.Decorators[0].Text != "a.b" || k.Decorators[1].Text != "c" {
		t.Fatalf("class decorators: %+v", k.Decorators)
	}
	if call, ok := k.Decorators[0].Expr.(*Call); !ok || len(call.Args) != 2 {
		t.Errorf("@a.b(1, \"x\") is not a call with two arguments: %T", k.Decorators[0].Expr)
	}
	if _, ok := k.Decorators[1].Expr.(*Ident); !ok {
		t.Errorf("@c is not an identifier: %T", k.Decorators[1].Expr)
	}
	if p := k.Decorators[0].Pos; p.Line != 1 || p.Col != 1 {
		t.Errorf("decorator position %d:%d", p.Line, p.Col)
	}
	if m := k.Members[0]; !m.Static || len(m.Decorators) != 1 || m.Decorators[0].Text != "m" {
		t.Errorf("static field: %+v", m)
	}
	go1 := k.Members[1].Fn
	if len(k.Members[1].Decorators) != 1 || len(go1.Params[0].Decorators) != 1 || len(go1.Params[1].Decorators) != 2 {
		t.Errorf("method decorators: member %d, params %d and %d", len(k.Members[1].Decorators), len(go1.Params[0].Decorators), len(go1.Params[1].Decorators))
	}
	if len(k.Ctor.Params[0].Decorators) != 1 {
		t.Errorf("constructor parameter decorators missing")
	}
	// `export @d class` is accepted too.
	if f := parseOK(t, `export @a class K {}`); len(f.Classes[0].Decorators) != 1 {
		t.Errorf("export @a class lost its decorator")
	}
}

func TestDecoratorParserRejects(t *testing.T) {
	cases := []struct{ src, want string }{
		{`@a function f(): void {}`, "a.tsv:1:1: a decorator cannot be placed on a function; only a class, a method, a field or a parameter can be decorated"},
		{`@a const x = 1`, "a.tsv:1:1: a decorator cannot be placed on a variable; only a class, a method, a field or a parameter can be decorated"},
		{`@a interface I {}`, "a.tsv:1:1: a decorator cannot be placed on an interface; only a class, a method, a field or a parameter can be decorated"},
		{`@a type T = number`, "a.tsv:1:1: a decorator cannot be placed on a type alias; only a class, a method, a field or a parameter can be decorated"},
		{`@a enum E { A }`, "a.tsv:1:1: a decorator cannot be placed on an enum; only a class, a method, a field or a parameter can be decorated"},
		{`function f(@a x: number): void {}`, "a.tsv:1:12: a decorator can only be placed on a parameter of a method or constructor"},
		{`class K { @a constructor() {} }`, "a.tsv:1:11: a constructor cannot be decorated; decorate its parameters or the class"},
		{`function f(): void { @a let x = 1 }`, "a.tsv:1:22: a decorator can only be placed on a class, a method, a field or a parameter of a method or constructor"},
		{`@a class K<T> {}`, `a.tsv:1:1: a decorator cannot be placed in the generic class "K"; decorate a non-generic subclass instead`},
		{`class K<T> { @a x: number = 1 }`, `a.tsv:1:14: a decorator cannot be placed in the generic class "K"; decorate a non-generic subclass instead`},
	}
	for _, tc := range cases {
		if got := parseErr(t, tc.src); got != tc.want {
			t.Errorf("%s\n got %q\nwant %q", tc.src, got, tc.want)
		}
	}
}

func TestDecoratorsCheck(t *testing.T) {
	for _, src := range []string{
		`@cls class A {}`,
		`@table("t") @cls class A {}`,
		`class A { @meth m(): void {} @meth static s(): void {} @fld x: number = 1; @fld static y: number = 1 }`,
		`class A { constructor(@prm a: number) {} m(@prm @prm b: string): void {} }`,
		`const K = new MetadataKey<string>("k")
		function d(ctx: ClassDecorator): void { ctx.metadata.set(K, ctx.name) }
		@d class A {}`,
		`@cls class A { } @cls class B extends A {}`,
	} {
		checkOK(t, decHead+src)
	}
}

func TestDecoratorsReject(t *testing.T) {
	cases := []struct{ src, want string }{
		{`@meth class A {}`, "a.tsv:8:1: @meth cannot decorate a class: it has type (MethodDecorator) => void, expected a function taking ClassDecorator (a decorator factory must be called, e.g. @meth(...))"},
		{`class A { @cls m(): void {} }`, "a.tsv:8:11: @cls cannot decorate a method: it has type (ClassDecorator) => void, expected a function taking MethodDecorator (a decorator factory must be called, e.g. @cls(...))"},
		{`class A { @meth x: number = 1 }`, "a.tsv:8:11: @meth cannot decorate a field: it has type (MethodDecorator) => void, expected a function taking FieldDecorator (a decorator factory must be called, e.g. @meth(...))"},
		{`class A { m(@fld a: number): void {} }`, "a.tsv:8:13: @fld cannot decorate a parameter: it has type (FieldDecorator) => void, expected a function taking ParameterDecorator (a decorator factory must be called, e.g. @fld(...))"},
		{`@bad class A {}`, "a.tsv:8:1: a decorator must return void: @bad returns number"},
		{`@nope class A {}`, "a.tsv:8:1: unknown decorator @nope"},
		{`@nope(1) class A {}`, "a.tsv:8:1: unknown decorator @nope"},
		{`@table class A {}`, "a.tsv:8:1: @table cannot decorate a class: it has type (string) => (ClassDecorator) => void, expected a function taking ClassDecorator (a decorator factory must be called, e.g. @table(...))"},
		{`@table(1) class A {}`, `a.tsv:8:8: argument 1 of "table" expects string, found number`},
		{`@table() class A {}`, `a.tsv:8:7: function "table" expects 1 argument(s), found 0`},
		{`@cls(1) class A {}`, `a.tsv:8:6: function "cls" expects 1 argument(s), found 1`},
		{`let x = 1
		@x class A {}`, "a.tsv:9:3: @x cannot decorate a class: it has type number, expected a function taking ClassDecorator (a decorator factory must be called, e.g. @x(...))"},
	}
	for _, tc := range cases {
		got := checkSrc(t, decHead+tc.src)
		if tc.want == `a.tsv:8:6: function "cls" expects 1 argument(s), found 1` {
			// `@cls(1)` calls cls with 1 argument: it takes a context, so the
			// argument is a number where a ClassDecorator is expected.
			tc.want = `a.tsv:8:6: argument 1 of "cls" expects ClassDecorator, found number`
		}
		if got != tc.want {
			t.Errorf("%s\n got %q\nwant %q", tc.src, got, tc.want)
		}
	}
}

func TestDecoratorsEmitTheMetadataTable(t *testing.T) {
	p := buildOK(t, decHead+`
interface Dep { x: number }
class Plain {}
@cls class A {
  constructor(a: Dep, b: Plain | null, c: string[]) {}
  @meth static s(@prm q: number): void {}
  @fld f: number = 1
}
`)
	var found bool
	for _, c := range p.Classes {
		if p.Types[c.Type].Name != "A" {
			continue
		}
		found = true
		if len(c.Ctor) != 3 || c.Ctor[0].Type.String() != "Dep" || c.Ctor[1].Type.String() != "Plain | null" || c.Ctor[2].Type.String() != "Array<string>" {
			t.Errorf("constructor descriptors: %+v", c.Ctor)
		}
		var sites []string
		for _, s := range c.Sites {
			sites = append(sites, s.Name+":"+s.Member)
		}
		if got := strings.Join(sites, " "); got != "meth:s prm:s fld:f cls:" {
			t.Errorf("sites in run order: %q", got)
		}
	}
	if !found {
		t.Error("class A has no metadata entry")
	}
	if !strings.Contains(p.Disassemble(), "constructor(a: Dep, b: Plain | null, c: Array<string>)") {
		t.Errorf("disassembly lacks the constructor line:\n%s", p.Disassemble())
	}
}

// TestParserNeverReadsPastTheEnd: a file that ends right after a decorator,
// or in the middle of any lookahead, gives a diagnostic, not an index panic.
func TestParserNeverReadsPastTheEnd(t *testing.T) {
	cases := []struct{ src, want string }{
		{"@d", "a.tsv:1:3: expected a class after the decorator '@d', found end of file"},
		{"function d(ctx: ClassDecorator): void {}\n@d @d", "a.tsv:2:6: expected a class after the decorator '@d', found end of file"},
		{"@", "a.tsv:1:2: expected 'identifier', found end of file"},
		{"class A {\n  @", "a.tsv:2:4: expected 'identifier', found end of file"},
	}
	for _, tc := range cases {
		if got := parseErr(t, tc.src); got != tc.want {
			t.Errorf("%q\n got  %s\n want %s", tc.src, got, tc.want)
		}
	}
	// Every prefix of a file using many lookahead constructs must parse or fail cleanly.
	src := "type T = string\nconst enum E { A }\nasync function f(): Promise<void> {}\nconst g = <U>(x: U): U => x\n" +
		"import type { X } from \"./x.tsv\"\nclass C { @d m(): void {} }\nconst a = [1][0]\nconst h = (x: number) => x\n"
	for i := 0; i <= len(src); i++ {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("prefix %q panicked: %v", src[:i], r)
				}
			}()
			_, _ = Parse(src[:i], "a.tsv")
		}()
	}
}

func TestRecordDecorators(t *testing.T) {
	f := parseOK(t, `@a record R(@x @y p: string, q: number)`)
	k := f.Classes[0]
	if len(k.Decorators) != 1 || len(k.Ctor.Params[0].Decorators) != 2 || len(k.Ctor.Params[1].Decorators) != 0 || !k.Ctor.Params[0].RecordField {
		t.Fatalf("record decorators: class %d, params %+v", len(k.Decorators), k.Ctor.Params)
	}
	cp := k.Members[len(k.Members)-1]
	if cp.Name != "copy" || len(cp.Fn.Params[0].Decorators) != 0 {
		t.Errorf("copy must carry no decorators: %+v", cp)
	}
	if got := parseErr(t, `record R<T>(@x a: T)`); got != `a.tsv:1:13: a decorator cannot be placed in the generic class "R"; decorate a non-generic subclass instead` {
		t.Errorf("generic record: %q", got)
	}
	if got := parseErr(t, `@x record R<T>(a: T)`); got != `a.tsv:1:1: a decorator cannot be placed in the generic class "R"; decorate a non-generic subclass instead` {
		t.Errorf("generic record class decorator: %q", got)
	}
}

func TestRecordDecoratorsCheck(t *testing.T) {
	checkOK(t, decHead+`@cls record R(@fld a: string, @fld @fld b: number)`)
	cases := []struct{ src, want string }{
		{`record R(@cls a: string)`, "a.tsv:8:10: @cls cannot decorate a field: it has type (ClassDecorator) => void, expected a function taking FieldDecorator (a decorator factory must be called, e.g. @cls(...))"},
		{`record R(@prm a: string)`, "a.tsv:8:10: @prm cannot decorate a field: it has type (ParameterDecorator) => void, expected a function taking FieldDecorator (a decorator factory must be called, e.g. @prm(...))"},
	}
	for _, tc := range cases {
		if got := checkSrc(t, decHead+tc.src); got != tc.want {
			t.Errorf("%s\n got %q\nwant %q", tc.src, got, tc.want)
		}
	}
}
