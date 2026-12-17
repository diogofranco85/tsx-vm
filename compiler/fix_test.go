package compiler

import (
	"errors"
	"testing"
)

func TestFix(t *testing.T) {
	src := `import { a } from "node:fs"
import * as p from 'node:path'
export { x } from "node:url"
export { y } from 'node:net'
import "node:process"
import { t } from "node:tdbc"
import { b } from "fs"
import { c } from "./node:x.tsv"
const s = "node:fs" // import "node:fs"
/* import "node:path" */
`
	want := `import { a } from "tsv:fs"
import p from 'tsv:path'
export { x } from "tsv:url"
export { y } from 'tsv:net'
import "tsv:process"
import { t } from "tsv:tdbc"
import { b } from "fs"
import { c } from "./node:x.tsv"
const s = "node:fs" // import "node:fs"
/* import "node:path" */
`
	got, n, err := Fix(src, "a.tsv", false, nil)
	if err != nil || got != want || n != 7 {
		t.Fatalf("n=%d err=%v\n%s", n, err, got)
	}
	again, n, _ := Fix(got, "a.tsv", false, nil)
	if n != 0 || again != got {
		t.Errorf("not idempotent: %d", n)
	}
	bare, n, _ := Fix(got, "a.tsv", true, nil)
	if n != 1 || bare == got {
		t.Errorf("bare: %d", n)
	}
	if _, _, err := Fix("import {", "a.tsv", false, nil); err == nil {
		t.Error("a parse error must be reported")
	}
}

func TestFixNamespaces(t *testing.T) {
	src := "import * as g from \"./geo\"\nconst s: g.Shape = new g.Square(g.UNIT)\nexport * from \"./y\"\n"
	got, n, err := Fix(src, "a.tsv", false, func(spec string) ([]string, error) { return []string{"a", "b"}, nil })
	want := "import { Shape, Square, UNIT } from \"./geo\"\nconst s: Shape = new Square(UNIT)\nexport { a, b } from \"./y\"\n"
	if err != nil || got != want || n != 5 {
		t.Fatalf("n=%d err=%v\n%s", n, err, got)
	}
	for _, bad := range []string{
		"import * as g from \"./geo\"\nconst Square = 1\nconsole.log(g.Square)\n", // collision
		"import * as g from \"./geo\"\nconsole.log(g)\n",                          // not ns.member
		"import d, * as g from \"./geo\"\n",
		"export * from \"./y\"\n", // names unknown
	} {
		var u *UnfixableError
		if _, _, err := Fix(bad, "a.tsv", false, nil); !errors.As(err, &u) {
			t.Errorf("%q: want UnfixableError, got %v", bad, err)
		}
	}
}
