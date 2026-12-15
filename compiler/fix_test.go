package compiler

import "testing"

func TestFix(t *testing.T) {
	src := `import { a } from "node:fs"
import * as p from 'node:path'
export { x } from "node:url"
export * from 'node:net'
import "node:process"
import { t } from "node:tdbc"
import { b } from "fs"
import { c } from "./node:x.tsv"
const s = "node:fs" // import "node:fs"
/* import "node:path" */
`
	want := `import { a } from "tsv:fs"
import * as p from 'tsv:path'
export { x } from "tsv:url"
export * from 'tsv:net'
import "tsv:process"
import { t } from "tsv:tdbc"
import { b } from "fs"
import { c } from "./node:x.tsv"
const s = "node:fs" // import "node:fs"
/* import "node:path" */
`
	got, n, err := Fix(src, "a.tsv", false)
	if err != nil || got != want || n != 6 {
		t.Fatalf("n=%d err=%v\n%s", n, err, got)
	}
	again, n, _ := Fix(got, "a.tsv", false)
	if n != 0 || again != got {
		t.Errorf("not idempotent: %d", n)
	}
	bare, n, _ := Fix(got, "a.tsv", true)
	if n != 1 || bare == got {
		t.Errorf("bare: %d", n)
	}
	if _, _, err := Fix("import {", "a.tsv", false); err == nil {
		t.Error("a parse error must be reported")
	}
}
