package lsp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const tsdocLib = `/**
 * The toolkit.
 * @packageDocumentation
 */

/**
 * Base docs.
 * @param x - the value
 * @returns twice x
 */
export function base(x: number): number { return x * 2 }

/**
 * {@inheritDoc base}
 * @remarks Extra.
 * @privateRemarks internal note
 * @beta
 */
export function twice(x: number): number { return x * 2 }

/** Loops back to {@link loopB}. {@inheritDoc loopB} */
export function loopA(): void {}

/** {@inheritDoc loopA} */
export function loopB(): void {}

export class Box<T> {
  /** Holds {@link Box.get | the getter}. */
  value: T
  /** Reads it. */
  get(): T { return this.value }
}
`

const tsdocMain = `import { base, twice, loopA, Box } from "./lib.tsv"
import fs from "tsv:fs"

/**
 * Wraps {@link base} and {@link Box.get} and {@link Missing} and {@link https://x.dev | docs}.
 * @typeParam T - the item
 * @typeParam U - not there
 * @param a - ok
 * @param zz - not a parameter
 * @parm b - typo
 * @returns {@link
 */
function wrap<T>(a: number): number { return base(a) }
const r = wrap<number>(twice(1))
`

func TestTSDocHoverLinksAndDiagnostics(t *testing.T) {
	dir := t.TempDir()
	libPath := filepath.Join(dir, "lib.tsv")
	os.WriteFile(libPath, []byte(tsdocLib), 0o644)
	uri := pathToURI(filepath.Join(dir, "main.tsv"))
	c := &client{t: t}
	c.start()
	open(c, uri, tsdocMain)
	hWrap := c.request("textDocument/hover", at(uri, 12, 10)) // wrap
	hTwice := c.request("textDocument/hover", at(uri, 13, 25))
	hLoop := c.request("textDocument/hover", at(uri, 0, 25)) // loopA in the import list
	hPath := c.request("textDocument/hover", at(uri, 0, 45)) // "./lib.tsv"
	hDef := c.request("textDocument/hover", at(uri, 1, 8))   // lib
	c.finish()
	o, _ := c.run()
	hv := func(id int) string {
		var h hover
		json.Unmarshal(o.response(id).Result, &h)
		return h.Contents.Value
	}

	v := hv(hWrap)
	for _, want := range []string{"**Type parameters**", "- `T` — the item", "[`base`](file://" + libPath + "#L11)",
		"[`Box.get`](file://" + libPath + "#L31)", "`Missing`", "[docs](https://x.dev)"} {
		if !strings.Contains(v, want) {
			t.Errorf("wrap hover lacks %q:\n%s", want, v)
		}
	}
	v = hv(hTwice)
	if !strings.Contains(v, "Base docs.") || !strings.Contains(v, "twice x") || !strings.Contains(v, "Extra.") ||
		!strings.Contains(v, "`@beta`") || strings.Contains(v, "internal note") || strings.Contains(v, "inheritDoc") {
		t.Errorf("inheritDoc hover:\n%s", v)
	}
	if v = hv(hLoop); !strings.Contains(v, "Loops back") {
		t.Errorf("cycle hover:\n%s", v)
	}
	if v = hv(hPath); !strings.Contains(v, "The toolkit.") || !strings.Contains(v, "function base(x: number): number") ||
		!strings.Contains(v, "class Box<T>") {
		t.Errorf("module hover:\n%s", v)
	}
	if v = hv(hDef); !strings.Contains(v, "**Exports**") || !strings.Contains(v, "function readFileSync") {
		t.Errorf("default import hover:\n%s", v)
	}

	diags, _ := o.diagnostics(uri)
	got := map[string]position{}
	for _, d := range diags {
		if d.Severity != 4 {
			t.Errorf("not a hint: %+v", d)
		}
		got[d.Message] = d.Range.Start
	}
	for _, c := range []struct {
		msg string
		pos position
	}{
		{"@typeParam names 'U', which is not a type parameter", position{6, 14}},
		{"@param names 'zz', which is not a parameter", position{8, 10}},
		{"unknown tag @parm; did you mean @param?", position{9, 3}},
		{"cannot resolve {@link Missing}", position{4, 46}},
	} {
		if p, ok := got[c.msg]; !ok || p != c.pos {
			t.Errorf("diagnostic %q at %v, want %v (all: %v)", c.msg, p, c.pos, got)
		}
	}
	if len(diags) != 5 { // the fifth: an unclosed {@link
		t.Errorf("diagnostics: %+v", diags)
	}
}

func TestNamespaceImportCompletionHasDocs(t *testing.T) {
	dir := t.TempDir()
	uri := pathToURI(filepath.Join(dir, "main.tsv"))
	c := &client{t: t}
	c.start()
	src := "import lib from \"tsv:fs\"\nimport tk from \"tsv:path\"\nconst a = tk.\n"
	open(c, uri, src)
	comp := c.request("textDocument/completion", at(uri, 2, 13))
	c.finish()
	o, _ := c.run()
	var list completionList
	json.Unmarshal(o.response(comp).Result, &list)
	if len(list.Items) == 0 {
		t.Fatalf("no completion after ns.: %s", o.response(comp).Result)
	}
	documented := 0
	for _, it := range list.Items {
		if it.Documentation != nil && it.Documentation.Value != "" {
			documented++
		}
	}
	if documented == 0 {
		t.Errorf("no export has docs: %+v", list.Items)
	}
}
