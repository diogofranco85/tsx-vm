package lsp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// client drives a Server in memory: it queues requests, runs the server to the
// end of the input and reads back everything it wrote.
type client struct {
	t    *testing.T
	in   bytes.Buffer
	next int
}

func frame(v any) string {
	data, _ := json.Marshal(v)
	return fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(data), data)
}

func (c *client) request(method string, params any) int {
	c.next++
	c.in.WriteString(frame(map[string]any{"jsonrpc": "2.0", "id": c.next, "method": method, "params": params}))
	return c.next
}

func (c *client) notify(method string, params any) {
	c.in.WriteString(frame(map[string]any{"jsonrpc": "2.0", "method": method, "params": params}))
}

func (c *client) raw(s string) { c.in.WriteString(s) }

type output struct {
	msgs []message
}

func (c *client) run() (output, int) {
	var out bytes.Buffer
	srv := New(&c.in, &out, io.Discard)
	code := srv.Serve()
	r := bufio.NewReader(&out)
	var o output
	for {
		raw, err := readMessage(r)
		if err != nil {
			break
		}
		var m message
		if err := json.Unmarshal(raw, &m); err != nil {
			c.t.Fatalf("server wrote invalid JSON: %v", err)
		}
		o.msgs = append(o.msgs, m)
	}
	return o, code
}

func (o output) response(id int) *message {
	for i := range o.msgs {
		if string(o.msgs[i].ID) == fmt.Sprint(id) && o.msgs[i].Method == "" {
			return &o.msgs[i]
		}
	}
	return nil
}

// diagnostics returns the diagnostics of the last publication for uri.
func (o output) diagnostics(uri string) (diags []diagnostic, ok bool) {
	for _, m := range o.msgs {
		if m.Method != "textDocument/publishDiagnostics" {
			continue
		}
		var p publishDiagnosticsParams
		json.Unmarshal(m.Params, &p)
		if p.URI == uri {
			diags, ok = p.Diagnostics, true
		}
	}
	return
}

func (c *client) start() {
	c.request("initialize", map[string]any{"capabilities": map[string]any{}})
	c.notify("initialized", map[string]any{})
}

func (c *client) finish() {
	c.request("shutdown", nil)
	c.notify("exit", nil)
}

func open(c *client, uri, text string) {
	c.notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": uri, "version": 1, "text": text}})
}

func change(c *client, uri string, version int, text string) {
	c.notify("textDocument/didChange", map[string]any{"textDocument": map[string]any{"uri": uri, "version": version},
		"contentChanges": []map[string]any{{"text": text}}})
}

func at(uri string, line, ch int) map[string]any {
	return map[string]any{"textDocument": map[string]any{"uri": uri}, "position": map[string]any{"line": line, "character": ch}}
}

func fileURI(t *testing.T, name string) (string, string) {
	dir := t.TempDir()
	p := filepath.Join(dir, name)
	return pathToURI(p), p
}

func TestFramingAndLifecycle(t *testing.T) {
	c := &client{t: t}
	c.start()
	c.finish()
	o, code := c.run()
	if code != 0 {
		t.Errorf("exit code %d after shutdown, want 0", code)
	}
	r := o.response(1)
	if r == nil || r.Error != nil {
		t.Fatalf("initialize: %+v", r)
	}
	var res initializeResult
	json.Unmarshal(r.Result, &res)
	if !res.Capabilities.HoverProvider || !res.Capabilities.DefinitionProvider || res.Capabilities.TextDocumentSync != 1 {
		t.Errorf("capabilities = %+v", res.Capabilities)
	}
	if o.response(2) == nil {
		t.Error("shutdown was not answered")
	}
}

func TestExitWithoutShutdownIsOne(t *testing.T) {
	c := &client{t: t}
	c.start()
	c.notify("exit", nil)
	if _, code := c.run(); code != 1 {
		t.Errorf("code = %d, want 1", code)
	}
}

func TestBadFramingAndMessages(t *testing.T) {
	c := &client{t: t}
	c.start()
	c.raw(frame(map[string]any{"jsonrpc": "2.0", "id": 50, "method": "nope/unknown", "params": map[string]any{}}))
	c.raw("Content-Length: 5\r\n\r\n{bad}") // a malformed body: the stream stays in sync
	bad := c.request("textDocument/hover", "not an object")
	down := c.request("shutdown", nil)
	c.notify("exit", nil)
	o, _ := c.run()
	if r := o.response(50); r == nil || r.Error == nil || r.Error.Code != codeMethodNotFound {
		t.Errorf("unknown method: %+v", r)
	}
	var sawParse bool
	for _, m := range o.msgs {
		if m.Error != nil && m.Error.Code == codeParse {
			sawParse = true
		}
	}
	if !sawParse {
		t.Error("a malformed body must get a parse error")
	}
	if r := o.response(bad); r == nil || r.Error == nil || r.Error.Code != codeInvalidParams {
		t.Errorf("bad params: %+v", r)
	}
	if r := o.response(down); r == nil || r.Error != nil {
		t.Errorf("shutdown after errors: %+v", r)
	}
}

func TestRequestBeforeInitialize(t *testing.T) {
	c := &client{t: t}
	id := c.request("textDocument/hover", map[string]any{})
	c.notify("exit", nil)
	o, _ := c.run()
	if r := o.response(id); r == nil || r.Error == nil || r.Error.Code != codeNotInitialized {
		t.Errorf("got %+v", r)
	}
}

func TestDiagnosticsPositionsAndClearing(t *testing.T) {
	uri, _ := fileURI(t, "a.tsv")
	c := &client{t: t}
	c.start()
	open(c, uri, "let a = 1\nlet s: string = a\n")
	c.finish()
	o, _ := c.run()
	ds, ok := o.diagnostics(uri)
	if !ok || len(ds) != 1 {
		t.Fatalf("diagnostics = %+v", ds)
	}
	d := ds[0]
	if d.Range.Start != (position{1, 16}) || d.Range.End != (position{1, 17}) || d.Severity != 1 || !strings.Contains(d.Message, "cannot assign a value of type number") {
		t.Errorf("diagnostic = %+v", d)
	}

	// fixed by an edit: the next publication is empty
	c = &client{t: t}
	c.start()
	open(c, uri, "let a = 1\nlet s: string = a\n")
	change(c, uri, 2, "let a = 1\nlet s: number = a\n")
	c.finish()
	o, _ = c.run()
	ds, ok = o.diagnostics(uri)
	if !ok || len(ds) != 0 {
		t.Errorf("not cleared: %+v", ds)
	}
	// and a syntax error is located too
	c = &client{t: t}
	c.start()
	open(c, uri, "let a = (\n")
	c.finish()
	o, _ = c.run()
	if ds, _ := o.diagnostics(uri); len(ds) != 1 || ds[0].Range.Start.Line != 1 {
		t.Errorf("syntax diagnostic = %+v", ds)
	}
	// closing clears
	c = &client{t: t}
	c.start()
	open(c, uri, "let a: string = 1\n")
	c.notify("textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": uri}})
	c.finish()
	o, _ = c.run()
	if ds, ok := o.diagnostics(uri); !ok || len(ds) != 0 {
		t.Errorf("close did not clear: %+v", ds)
	}
}

func TestUTF16Columns(t *testing.T) {
	uri, _ := fileURI(t, "u.tsv")
	// An emoji is two UTF-16 units and one character.
	c := &client{t: t}
	c.start()
	open(c, uri, "let e = \"😀😀\"; let bad: number = \"x\"\n")
	c.finish()
	o, _ := c.run()
	ds, _ := o.diagnostics(uri)
	if len(ds) != 1 || ds[0].Range.Start.Character != 34 {
		t.Errorf("want character 34 (UTF-16), got %+v", ds)
	}
}

func TestOverlayAndImportedFileChange(t *testing.T) {
	dir := t.TempDir()
	lib := filepath.Join(dir, "lib.tsv")
	main := filepath.Join(dir, "main.tsv")
	os.WriteFile(lib, []byte("export const v = 1\n"), 0o644) // on disk it is a number
	libURI, mainURI := pathToURI(lib), pathToURI(main)
	c := &client{t: t}
	c.start()
	open(c, mainURI, "import { v } from \"./lib.tsv\"\nconst s: string = v\n")
	// the unsaved buffer of lib says it is a string: main now checks
	open(c, libURI, "export const v = \"s\"\n")
	c.finish()
	o, _ := c.run()
	ds, _ := o.diagnostics(mainURI)
	if len(ds) != 0 {
		t.Errorf("the open buffer of lib.tsv must win over the disk: %+v", ds)
	}
	// and an edit of the imported file refreshes the importer
	c = &client{t: t}
	c.start()
	open(c, libURI, "export const v = \"s\"\n")
	open(c, mainURI, "import { v } from \"./lib.tsv\"\nconst s: string = v\n")
	change(c, libURI, 2, "export const v = 1\n")
	c.finish()
	o, _ = c.run()
	ds, _ = o.diagnostics(mainURI)
	if len(ds) != 1 {
		t.Errorf("importer was not refreshed: %+v", ds)
	}
}

func TestErrorInImportedFileShownAtImport(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "bad.tsv"), []byte("export const v: string = 1\n"), 0o644)
	uri := pathToURI(filepath.Join(dir, "main.tsv"))
	c := &client{t: t}
	c.start()
	open(c, uri, "import { v } from \"./bad.tsv\"\nconsole.log(v)\n")
	c.finish()
	o, _ := c.run()
	ds, _ := o.diagnostics(uri)
	if len(ds) != 1 || ds[0].Range.Start.Line != 0 || !strings.Contains(ds[0].Message, "bad.tsv:1:") {
		t.Errorf("got %+v", ds)
	}
}

func TestHoverDefinitionCompletionSymbols(t *testing.T) {
	dir := t.TempDir()
	lib := filepath.Join(dir, "lib.tsv")
	os.WriteFile(lib, []byte("export function twice(n: number): number {\n  return n * 2\n}\n"), 0o644)
	uri := pathToURI(filepath.Join(dir, "main.tsv"))
	src := "import { twice } from \"./lib.tsv\"\nclass Box { count = 1\n  inc(): number { return 1 } }\nconst b = new Box()\nlet r = twice(b.count)\n"
	c := &client{t: t}
	c.start()
	open(c, uri, src)
	hov := c.request("textDocument/hover", at(uri, 4, 9)) // twice
	def := c.request("textDocument/definition", at(uri, 4, 9))
	hov2 := c.request("textDocument/hover", at(uri, 4, 4)) // r
	miss := c.request("textDocument/hover", at(uri, 0, 0)) // keyword: nothing
	syms := c.request("textDocument/documentSymbol", map[string]any{"textDocument": map[string]any{"uri": uri}})
	change(c, uri, 2, src+"b.\n")
	comp := c.request("textDocument/completion", at(uri, 5, 2))
	c.finish()
	o, _ := c.run()

	var h hover
	json.Unmarshal(o.response(hov).Result, &h)
	if !strings.Contains(h.Contents.Value, "function twice(n: number): number") || h.Range == nil || h.Range.Start != (position{4, 8}) {
		t.Errorf("hover = %+v", h)
	}
	var h2 hover
	json.Unmarshal(o.response(hov2).Result, &h2)
	if !strings.Contains(h2.Contents.Value, "let r: number") {
		t.Errorf("hover r = %+v", h2)
	}
	if r := o.response(miss); r == nil || r.Error != nil || string(r.Result) != "null" {
		t.Errorf("hover on a keyword = %+v", r)
	}
	var loc location
	json.Unmarshal(o.response(def).Result, &loc)
	if loc.URI != pathToURI(lib) || loc.Range.Start != (position{0, 16}) || loc.Range.End != (position{0, 21}) {
		t.Errorf("definition = %+v (want %s)", loc, pathToURI(lib))
	}
	var ds []documentSymbol
	json.Unmarshal(o.response(syms).Result, &ds)
	var names []string
	for _, d := range ds {
		names = append(names, d.Name)
	}
	if !strings.Contains(strings.Join(names, ","), "Box") || !strings.Contains(strings.Join(names, ","), "r") {
		t.Errorf("symbols = %v", names)
	}
	var list completionList
	json.Unmarshal(o.response(comp).Result, &list)
	var labels []string
	for _, it := range list.Items {
		labels = append(labels, it.Label)
	}
	if got := strings.Join(labels, ","); !strings.Contains(got, "count") || !strings.Contains(got, "inc") {
		t.Errorf("completion after a dot = %v", labels)
	}
}

func TestRobustOnBrokenCode(t *testing.T) {
	uri, _ := fileURI(t, "b.tsv")
	c := &client{t: t}
	c.start()
	broken := []string{"let = ", "function (", "class {", "}}}", "let x = [1,", "import {", "\"abc", "x.", "`${", "/*", "@", "enum E {", "let a = 1\nlet a = 2\n", "", "\x00\x01"}
	for i, src := range broken {
		change := i > 0
		if !change {
			open(c, uri, src)
		} else {
			c.notify("textDocument/didChange", map[string]any{"textDocument": map[string]any{"uri": uri, "version": i + 1},
				"contentChanges": []map[string]any{{"text": src}}})
		}
		for _, m := range []string{"textDocument/hover", "textDocument/definition", "textDocument/completion"} {
			c.request(m, at(uri, 0, 1))
			c.request(m, at(uri, 99, 99))
		}
		c.request("textDocument/documentSymbol", map[string]any{"textDocument": map[string]any{"uri": uri}})
	}
	c.request("textDocument/hover", at("file:///does/not/exist.tsv", 0, 0))
	c.finish()
	o, code := c.run()
	if code != 0 {
		t.Fatalf("server died: code %d", code)
	}
	for _, m := range o.msgs {
		if m.Error != nil && m.Error.Code == codeInternal {
			t.Errorf("internal error answered: %s", m.Error.Message)
		}
	}
	if len(o.msgs) < 60 {
		t.Errorf("only %d messages came back", len(o.msgs))
	}
}

func TestRecoverPerMessage(t *testing.T) {
	// A handler that panics must not end the server: a nil document makes
	// refreshAll panic, and the next request is still answered.
	var out bytes.Buffer
	s := New(strings.NewReader(""), &out, io.Discard)
	s.initialized = true
	s.docs["file:///x.tsv"] = nil
	s.dispatch(&message{Method: "textDocument/didOpen", Params: json.RawMessage(`{"textDocument":{"uri":"file:///y.tsv","version":1,"text":"let a = 1"}}`)})
	s.dispatch(&message{ID: json.RawMessage("7"), Method: "shutdown"})
	r := bufio.NewReader(&out)
	for {
		raw, err := readMessage(r)
		if err != nil {
			t.Fatal("the shutdown was never answered")
		}
		var m message
		json.Unmarshal(raw, &m)
		if string(m.ID) == "7" {
			if m.Error != nil {
				t.Errorf("got %+v", m)
			}
			return
		}
	}
}

func TestAccessorsInHoverCompletionAndSymbols(t *testing.T) {
	uri := pathToURI(filepath.Join(t.TempDir(), "main.tsv"))
	src := "class Sq {\n  constructor(private s: number) {}\n  get area(): number { return this.s * this.s }\n  set side(v: number) { this.s = v }\n}\nconst q = new Sq(3)\nlet r = q.area\n"
	c := &client{t: t}
	c.start()
	open(c, uri, src)
	hov := c.request("textDocument/hover", at(uri, 6, 11))
	syms := c.request("textDocument/documentSymbol", map[string]any{"textDocument": map[string]any{"uri": uri}})
	change(c, uri, 2, src+"q.\n")
	comp := c.request("textDocument/completion", at(uri, 7, 2))
	c.finish()
	o, _ := c.run()
	var h hover
	json.Unmarshal(o.response(hov).Result, &h)
	if !strings.Contains(h.Contents.Value, "(property) area: number") {
		t.Errorf("hover = %+v", h)
	}
	var ds []documentSymbol
	json.Unmarshal(o.response(syms).Result, &ds)
	if len(ds) == 0 || len(ds[0].Children) < 2 || ds[0].Children[0].Name != "constructor" && ds[0].Children[0].Name != "area" {
		t.Errorf("symbols = %+v", ds)
	}
	var list completionList
	json.Unmarshal(o.response(comp).Result, &list)
	var labels []string
	for _, it := range list.Items {
		labels = append(labels, it.Label)
	}
	got := strings.Join(labels, ",")
	if !strings.Contains(got, "area") || !strings.Contains(got, "side") || strings.Contains(got, "$") {
		t.Errorf("completion = %v", labels)
	}
}
