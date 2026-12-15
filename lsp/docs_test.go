package lsp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const docLib = `/**
 * Adds two numbers.
 * @param a the first
 * @param b the second
 * @returns the sum
 * @example
 * add(1, 2)
 */
export function add(a: number, b: number): number {
  return a + b
}

/**
 * Old way.
 * @deprecated use add
 */
export function plus(a: number, b: number): number {
  return a + b
}

/** A shape. */
export class Shape {
  /** Area of the shape. */
  area(): number { return 0 }
}

export interface Named {
  /** The name. */
  name(): string
}
`

const docMain = `import { add, plus, Shape, Named } from "./lib.tsv"
class Sq extends Shape {
  override area(): number { return 4 }
}
class N implements Named {
  name(): string { return "n" }
}
const s = add(1, 2)
const p = plus(1, 2)
const q = new Sq()
const r = q.area()
const n = new N()
const nm = n.name()
`

func TestDocsInHoverCompletionSignatureAndDeprecation(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "lib.tsv"), []byte(docLib), 0o644)
	uri := pathToURI(filepath.Join(dir, "main.tsv"))
	c := &client{t: t}
	c.start()
	open(c, uri, docMain)
	hovAdd := c.request("textDocument/hover", at(uri, 7, 11))       // add
	hovArea := c.request("textDocument/hover", at(uri, 2, 12))      // override area: inherits
	hovName := c.request("textDocument/hover", at(uri, 5, 4))       // N.name: from the interface
	hovCall := c.request("textDocument/hover", at(uri, 10, 12))     // q.area
	sig0 := c.request("textDocument/signatureHelp", at(uri, 7, 14)) // add(|1
	sig1 := c.request("textDocument/signatureHelp", at(uri, 7, 17)) // add(1, |2
	sigNone := c.request("textDocument/signatureHelp", at(uri, 0, 3))
	change(c, uri, 2, docMain+"q.\n")
	comp := c.request("textDocument/completion", at(uri, 13, 2))
	change(c, uri, 3, docMain+"add(1, \n")
	sigOpen := c.request("textDocument/signatureHelp", at(uri, 13, 7))
	scope := c.request("textDocument/completion", at(uri, 13, 0))
	c.finish()
	o, _ := c.run()

	hv := func(id int) string {
		var h hover
		json.Unmarshal(o.response(id).Result, &h)
		return h.Contents.Value
	}
	if v := hv(hovAdd); !strings.Contains(v, "function add(a: number, b: number): number") ||
		!strings.Contains(v, "Adds two numbers.") || !strings.Contains(v, "- `a` — the first") ||
		!strings.Contains(v, "**Returns**: the sum") || !strings.Contains(v, "```tsv\nadd(1, 2)\n```") {
		t.Errorf("hover add:\n%s", v)
	}
	if v := hv(hovArea); !strings.Contains(v, "Area of the shape.") {
		t.Errorf("override should inherit the base doc:\n%s", v)
	}
	if v := hv(hovCall); !strings.Contains(v, "Area of the shape.") {
		t.Errorf("call of an override should inherit the base doc:\n%s", v)
	}
	if v := hv(hovName); !strings.Contains(v, "The name.") {
		t.Errorf("implementation should inherit the interface doc:\n%s", v)
	}

	sh := func(id int) *signatureHelp {
		if string(o.response(id).Result) == "null" {
			return nil
		}
		var s signatureHelp
		json.Unmarshal(o.response(id).Result, &s)
		return &s
	}
	if s := sh(sig0); s == nil || s.Signatures[0].Label != "add(a: number, b: number): number" || s.ActiveParameter != 0 ||
		len(s.Signatures[0].Parameters) != 2 || s.Signatures[0].Parameters[1].Documentation.Value != "the second" {
		t.Errorf("signature help = %+v", s)
	}
	if s := sh(sig1); s == nil || s.ActiveParameter != 1 {
		t.Errorf("active parameter = %+v", s)
	}
	if s := sh(sigNone); s != nil {
		t.Errorf("no call, got %+v", s)
	}
	if s := sh(sigOpen); s == nil || s.ActiveParameter != 1 {
		t.Errorf("signature help on an unfinished call = %+v", s)
	}

	var list completionList
	json.Unmarshal(o.response(comp).Result, &list)
	found := false
	for _, it := range list.Items {
		if it.Label == "area" {
			found = it.Documentation != nil && strings.Contains(it.Documentation.Value, "Area of the shape.")
		}
	}
	if !found {
		t.Errorf("completion of a member lacks the doc: %+v", list.Items)
	}
	json.Unmarshal(o.response(scope).Result, &list)
	for _, it := range list.Items {
		switch it.Label {
		case "add":
			if it.Documentation == nil || !strings.Contains(it.Documentation.Value, "Adds two numbers.") || len(it.Tags) != 0 {
				t.Errorf("add item = %+v", it)
			}
		case "plus":
			if len(it.Tags) != 1 || it.Tags[0] != 1 {
				t.Errorf("plus should be tagged deprecated: %+v", it)
			}
		}
	}
}

func TestDeprecatedUseIsAHint(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "lib.tsv"), []byte(docLib), 0o644)
	uri := pathToURI(filepath.Join(dir, "main.tsv"))
	c := &client{t: t}
	c.start()
	open(c, uri, docMain)
	c.finish()
	o, _ := c.run()
	diags, _ := o.diagnostics(uri)
	if len(diags) != 1 || diags[0].Severity != 4 || len(diags[0].Tags) != 1 || diags[0].Tags[0] != 2 ||
		!strings.Contains(diags[0].Message, "'plus' is deprecated") || diags[0].Range.Start != (position{8, 10}) {
		t.Errorf("diagnostics = %+v", diags)
	}
}

func TestSignatureHelpOnTheStdlib(t *testing.T) {
	uri := pathToURI(filepath.Join(t.TempDir(), "main.tsv"))
	src := "import { http } from \"tsv:http\"\nhttp.get(\"/\", async (ctx) => { return new Response(\"x\") })\n"
	c := &client{t: t}
	c.start()
	open(c, uri, src)
	h := c.request("textDocument/signatureHelp", at(uri, 1, 9)) // http.get(|
	c.finish()
	o, _ := c.run()
	var s signatureHelp
	json.Unmarshal(o.response(h).Result, &s)
	if len(s.Signatures) != 1 || !strings.HasPrefix(s.Signatures[0].Label, "get") || len(s.Signatures[0].Parameters) < 2 {
		t.Errorf("http.get signature help = %s", o.response(h).Result)
	}
}
