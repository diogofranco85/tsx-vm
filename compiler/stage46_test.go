package compiler

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestStage46Reject(t *testing.T) {
	cases := []struct{ src, want string }{
		{`record P(x: number)` + "\n" + `class Q extends P {}`,
			`a.tsv:2:17: cannot extend the record "P": a record is final`},
		{`record P(x: number)` + "\n" + `const p = P(1)`,
			`a.tsv:2:11: record "P" is created with 'new': write 'new P(...)'`},
		{`record P(x: number)` + "\n" + `const p = new P(1)` + "\n" + `p.x = 2`,
			`a.tsv:3:3: cannot assign to 'x' because it is a read-only property`},
		{`record P(x: number, x: number)`, `a.tsv:1:21: duplicate field 'x' in record`},
		{`record P(x: number) extends Object {}`, `a.tsv:1:21: a record cannot extend a class; it can implement interfaces`},
		{`record P(x: number) { constructor(x: number) { } }`,
			`a.tsv:1:23: a record has no constructor: its fields are the header parameters`},
		{`record P(x: number) { y: number = 1 }`,
			`a.tsv:1:23: a record declares its fields in the header, not in the body`},
		{`record P(x: number) { copy(): P { return this } }`,
			`a.tsv:1:23: a record cannot declare 'copy': it is generated`},
		{`record P(x?: number)`, `a.tsv:1:11: a record field cannot be optional ('?'); write 'T | null'`},
		{`record P(equals: number)`,
			`a.tsv:1:10: a record field cannot be called 'equals': the record generates a member with that name`},
		{`record P(x: number)` + "\n" + `const a = new P(1).copy(z: 2)`,
			`a.tsv:2:25: function 'copy' has no parameter named "z"`},
		{`record P(x: number)` + "\n" + `const a = new P(1).copy(1, 2)`,
			`a.tsv:2:24: "copy" expects 1 argument(s), found 2`},
		{`record P(x: number)` + "\n" + `const a: number[] = JSON.parse<Map<string, number>>("{}")`,
			`a.tsv:2:32: JSON.parse<Map<string, number>>: a class cannot be built from JSON; parse into an interface, a record or a type with the same fields and construct the class from it`},
	}
	for _, c := range cases {
		if got := checkOrParse(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestStage46Check(t *testing.T) {
	checkOK(t, `const record = 1; function f(record: number): number { return record }; console.log(f(record))`)
	checkOK(t, `class A { record(w: string): void { console.log(w) } }; new A().record("x")`)
	checkOK(t, "record Unit()\nconst u = new Unit(); console.log(u.equals(new Unit()), u.hashCode())")
	checkOK(t, "interface I { m(): number }\nexport record P<T>(a: T, b: readonly T[]) { n(): readonly T[] { return this.b } }")
	checkOK(t, "record P(x: number)\nconst m = new Map<P, number>(); m.set(new P(1), 1); const s = new Set<P | null>()")
}

func TestStage46Tooling(t *testing.T) {
	src := "record Point(x: number, y: number) {\n  len(): number { return this.x + this.y }\n}\nconst p = new Point(1, 2)\nconst n = p.len()\n"
	a := analyze(t, src)
	if a.Err != nil {
		t.Fatal(a.Err)
	}
	if h, ok := a.Hover(5, 13); !ok || !strings.Contains(h.Text, "len") {
		t.Errorf("hover on a record method = %q", h.Text)
	}
	path := filepath.Join(t.TempDir(), "c.tsv")
	got := Complete(path, src+"p.\n", 6, 3, osRead, BuildOptions{})
	for _, want := range []string{"x", "y", "len", "equals", "hashCode", "copy", "toString"} {
		found := false
		for _, c := range got {
			found = found || c.Label == want
		}
		if !found {
			t.Errorf("p. has no %q: %v", want, got)
		}
	}
}
