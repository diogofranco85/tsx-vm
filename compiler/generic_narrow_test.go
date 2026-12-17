package compiler

import (
	"strings"
	"testing"
)

// The always-true/false lints stay on in plain code and are off inside an
// instance of a generic, where a dead branch is dropped.
func TestNarrowingInGenericBodies(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`function f(x: number): boolean { return x === null }`,
			"a.tsv:1:43: this comparison is always false: a value of type number is never null"},
		{`function f(x: number): boolean { return typeof x === "string" }`,
			`a.tsv:1:50: this comparison is always false: a value of type number is never a "string"`},
		{`function f(k: "a" | "b"): boolean { return k === "c" }`,
			`a.tsv:1:46: this comparison is always false: "a" | "b" and "c" have no value in common`},
	} {
		f, err := Parse(c.src, "a.tsv")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Check(f); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %s", c.src, err, c.want)
		}
	}
	checkOK(t, `function g<V extends string | number | null>(v: V): string {
  if (v === null) { return "n" }
  else if (typeof v === "string") { return v }
  else if (typeof v === "number") { return String(v) }
  else { for (const e of v) { return "dead" } return "" }
}
console.log(g<number>(1), g<string>("a"), g<number | null>(null))`)
}
