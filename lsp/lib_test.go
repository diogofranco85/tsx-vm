package lsp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/compiler"
)

const libSource = `/** Adds two numbers. */
export function add(a: number, b: number): number { return a + b }

/** The first one, or null. */
export function first<T>(xs: T[]): T | null { return xs.length === 0 ? null : xs[0] }

/** A shape. */
export class Shape {
  /** Area of the shape. */
  area(): number { return 0 }
}
`

const libMain = `import { add, first, Shape } from "./geo.tsvl"
const s = add(1, 2)
const f = first<number>([1])
const a = new Shape().area()
`

// A compiled library works in the editor like a source one: hover and
// signature help show its documentation and go to definition opens its .d.tsv.
func TestCompiledLibraryInTheEditor(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "geo.tsv")
	os.WriteFile(src, []byte(libSource), 0o644)
	r, err := compiler.BuildLibrary(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := compiler.WriteLibrary(r, filepath.Join(dir, "geo.tsvl")); err != nil {
		t.Fatal(err)
	}
	os.Remove(src) // the editor never needs the source
	uri := pathToURI(filepath.Join(dir, "main.tsv"))
	c := &client{t: t}
	c.start()
	open(c, uri, libMain)
	hovAdd := c.request("textDocument/hover", at(uri, 1, 11))
	hovFirst := c.request("textDocument/hover", at(uri, 2, 11))
	hovArea := c.request("textDocument/hover", at(uri, 3, 22))
	sig := c.request("textDocument/signatureHelp", at(uri, 1, 15))
	def := c.request("textDocument/definition", at(uri, 1, 11))
	c.finish()
	o, _ := c.run()
	hv := func(id int) string {
		var h hover
		json.Unmarshal(o.response(id).Result, &h)
		return h.Contents.Value
	}
	if v := hv(hovAdd); !strings.Contains(v, "function add(a: number, b: number): number") || !strings.Contains(v, "Adds two numbers.") {
		t.Errorf("hover add:\n%s", v)
	}
	if v := hv(hovFirst); !strings.Contains(v, "The first one, or null.") {
		t.Errorf("hover of a generic export:\n%s", v)
	}
	if v := hv(hovArea); !strings.Contains(v, "Area of the shape.") {
		t.Errorf("hover of a method:\n%s", v)
	}
	var s signatureHelp
	json.Unmarshal(o.response(sig).Result, &s)
	if len(s.Signatures) != 1 || !strings.Contains(s.Signatures[0].Label, "add(a: number, b: number)") {
		t.Errorf("signature help = %s", o.response(sig).Result)
	}
	var loc location
	json.Unmarshal(o.response(def).Result, &loc)
	if want := pathToURI(filepath.Join(dir, "geo.d.tsv")); loc.URI != want || loc.Range.Start.Line != 4 {
		t.Errorf("definition = %+v (want the .d.tsv %s, line 4)", loc, want)
	}
	if diags, _ := o.diagnostics(uri); len(diags) != 0 {
		t.Errorf("diagnostics = %+v", diags)
	}
}

const libSource2 = `/** Counts things. */
export let hits = 0

/** A box. */
export class Box<T> {
  constructor(public v: T) {}
  /** Maps it. */
  map<U>(f: (x: T) => U): U { return f(this.v) }
}

export class Counter {
  /** Static counter. */
  static made = 0
  constructor() {}
}
`

const libMain2 = `import { hits, Box, Counter } from "./box.tsvl"
const n: number = hits
const b = new Box<number>(1)
const s = b.map<string>((x) => String(x))
const m = Counter.made
`

// Variables, generic classes, generic methods and static fields of a compiled
// library also work in the editor, from the .d.tsv.
func TestCompiledLibraryWithVariablesAndGenericsInTheEditor(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "box.tsv")
	os.WriteFile(src, []byte(libSource2), 0o644)
	r, err := compiler.BuildLibrary(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := compiler.WriteLibrary(r, filepath.Join(dir, "box.tsvl")); err != nil {
		t.Fatal(err)
	}
	os.Remove(src)
	uri := pathToURI(filepath.Join(dir, "main.tsv"))
	c := &client{t: t}
	c.start()
	open(c, uri, libMain2)
	hovBox := c.request("textDocument/hover", at(uri, 2, 15))
	hovMap := c.request("textDocument/hover", at(uri, 3, 13))
	hovMade := c.request("textDocument/hover", at(uri, 4, 19))
	c.finish()
	o, _ := c.run()
	hv := func(id int) string {
		var h hover
		json.Unmarshal(o.response(id).Result, &h)
		return h.Contents.Value
	}
	if v := hv(hovBox); !strings.Contains(v, "A box.") {
		t.Errorf("hover of a generic class:\n%s", v)
	}
	if v := hv(hovMap); !strings.Contains(v, "map<U>") {
		t.Errorf("hover of a generic method:\n%s", v)
	}
	if v := hv(hovMade); !strings.Contains(v, "number") {
		t.Errorf("hover of a static field:\n%s", v)
	}
	if diags, _ := o.diagnostics(uri); len(diags) != 0 {
		t.Errorf("diagnostics = %+v", diags)
	}
}
