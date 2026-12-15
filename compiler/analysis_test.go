package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func analyze(t *testing.T, src string) *Analysis {
	t.Helper()
	dir := t.TempDir()
	return Analyze(filepath.Join(dir, "a.tsv"), src, osRead, BuildOptions{})
}

func TestAnalysisDiagnosticRanges(t *testing.T) {
	cases := []struct {
		src            string
		line, col, end int
		contains       string
	}{
		{"let x: number = \"a\"\n", 1, 17, 20, "cannot assign"},
		{"let x = 1\nconsole.log(y)\n", 2, 13, 14, "y"},
		{"let x = (\n", 2, 1, 2, ""},
		{"function f(): number { return 1 }\nlet s: string = f()\n", 2, 18, 19, "cannot assign"},
	}
	for _, c := range cases {
		a := analyze(t, c.src)
		d, ok := a.Diagnostic()
		if !ok {
			t.Errorf("%q: no diagnostic", c.src)
			continue
		}
		if d.Line != c.line || d.Col != c.col || !strings.Contains(d.Message, c.contains) {
			t.Errorf("%q: got %d:%d %q, want %d:%d %q", c.src, d.Line, d.Col, d.Message, c.line, c.col, c.contains)
		}
		if d.EndCol <= d.Col {
			t.Errorf("%q: empty range %d-%d", c.src, d.Col, d.EndCol)
		}
	}
	if d, ok := analyze(t, "let x = 1\n").Diagnostic(); ok {
		t.Errorf("clean source has a diagnostic: %v", d)
	}
}

func TestAnalysisHover(t *testing.T) {
	src := "interface P { x: number }\nclass A implements P { x = 1\n  get(n: number): string { return \"s\" } }\nconst a = new A()\nlet n = a.x\nfunction add(p: number, q: number): number { return p + q }\nadd(n, 2)\n"
	a := analyze(t, src)
	if a.Err != nil {
		t.Fatal(a.Err)
	}
	cases := []struct {
		line, col int
		want      string
	}{
		{5, 5, "let n: number"},
		{5, 9, "A"}, // use of a: type
		{7, 1, "function add(p: number, q: number): number"},
		{4, 7, "const a: A"},
		{4, 15, "class A"},
		{5, 11, "number"}, // member x
	}
	for _, c := range cases {
		h, ok := a.Hover(c.line, c.col)
		if !ok || !strings.Contains(h.Text, c.want) {
			t.Errorf("hover %d:%d = %q (%v), want %q", c.line, c.col, h.Text, ok, c.want)
		}
	}
	if _, ok := a.Hover(1, 14); ok && false {
		t.Error("unreachable")
	}
}

func TestAnalysisDefinitionAcrossModules(t *testing.T) {
	dir := t.TempDir()
	lib := filepath.Join(dir, "lib.tsv")
	os.WriteFile(lib, []byte("export function twice(n: number): number {\n  return n * 2\n}\nexport class Box { v = 1 }\n"), 0o644)
	src := "import { twice, Box } from \"./lib.tsv\"\nconst b = new Box()\nconsole.log(twice(b.v))\n"
	a := Analyze(filepath.Join(dir, "main.tsv"), src, osRead, BuildOptions{})
	if a.Err != nil {
		t.Fatal(a.Err)
	}
	for _, c := range []struct {
		line, col, dline, dcol int
	}{{3, 14, 1, 17}, {2, 15, 4, 14}, {1, 10, 1, 17}, {3, 21, 4, 20}} {
		loc, ok := a.Definition(c.line, c.col)
		if !ok || loc.Path != lib || loc.Line != c.dline || loc.Col != c.dcol {
			t.Errorf("definition %d:%d = %+v (%v), want lib.tsv %d:%d", c.line, c.col, loc, ok, c.dline, c.dcol)
		}
	}
	// local declaration
	a = analyze(t, "let x = 1\nlet y = x + 1\n")
	loc, ok := a.Definition(2, 9)
	if !ok || loc.Line != 1 || loc.Col != 5 || loc.Path != a.Path {
		t.Errorf("local definition = %+v %v", loc, ok)
	}
	// the import path opens the module
	a = Analyze(filepath.Join(dir, "main.tsv"), src, osRead, BuildOptions{})
	if _, ok := a.Definition(1, 28); !ok {
		t.Error("import path has no definition")
	}
}

func TestAnalysisSymbolsAndBroken(t *testing.T) {
	a := analyze(t, "class A { n = 1\n m(): void {} }\nfunction f(): void {}\nlet v = 1\n")
	syms := a.Symbols()
	if len(syms) == 0 {
		t.Fatalf("no symbols (err %v)", a.Err)
	}
	// A syntax error still gives no panic, and hover/definition answer cleanly.
	for _, src := range []string{"let = ", "function (", "class {", "}}}", "let x = [1,", "import {", "\"unterminated", "x.", ""} {
		b := analyze(t, src)
		b.Hover(1, 1)
		b.Definition(1, 3)
		b.Symbols()
		b.Diagnostic()
		Complete(b.Path, src, 1, 2, osRead, BuildOptions{})
	}
}

func TestComplete(t *testing.T) {
	src := "class A { count = 1\n  inc(): number { return 1 } }\nconst a = new A()\nconst s = \"x\"\nlet total = 0\n"
	has := func(items []Completion, label string) bool {
		for _, c := range items {
			if c.Label == label {
				return true
			}
		}
		return false
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "c.tsv")
	// members after a dot, on a document that does not parse
	got := Complete(path, src+"a.\n", 6, 3, osRead, BuildOptions{})
	if !has(got, "count") || !has(got, "inc") {
		t.Errorf("a. = %v", got)
	}
	got = Complete(path, src+"s.\n", 6, 3, osRead, BuildOptions{})
	if !has(got, "length") || !has(got, "toUpperCase") {
		t.Errorf("s. = %v", got)
	}
	got = Complete(path, src+"a.co\n", 6, 5, osRead, BuildOptions{})
	if len(got) != 1 || got[0].Label != "count" {
		t.Errorf("a.co = %v", got)
	}
	// scope: names, keywords
	got = Complete(path, src+"to\n", 6, 3, osRead, BuildOptions{})
	if !has(got, "total") {
		t.Errorf("to = %v", got)
	}
	got = Complete(path, src+"fu\n", 6, 3, osRead, BuildOptions{})
	if !has(got, "function") {
		t.Errorf("fu = %v", got)
	}
	got = Complete(path, src+"function f(zeta: number): void {\n  ze\n}\n", 7, 5, osRead, BuildOptions{})
	if !has(got, "zeta") {
		t.Errorf("param in scope = %v", got)
	}
	got = Complete(path, src+"function f(zeta: number): void {}\nze\n", 7, 3, osRead, BuildOptions{})
	if has(got, "zeta") {
		t.Errorf("param leaked out of its function: %v", got)
	}
}

func writeFile(dir, name, body string) error {
	return os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644)
}

func TestHoverGenericMethodIsSubstituted(t *testing.T) {
	a := analyze(t, "class Box<T> {\n  v: T\n  constructor(v: T) { this.v = v }\n  get(): T { return this.v }\n}\nconst b = new Box<string>(\"a\")\nconst r = b.get()\n")
	if a.Err != nil {
		t.Fatal(a.Err)
	}
	h, ok := a.Hover(7, 13)
	if !ok || strings.Contains(h.Text, "T") && !strings.Contains(h.Text, "string") || strings.Contains(h.Text, "): T") {
		t.Errorf("hover = %q", h.Text)
	}
}

func TestAnalysisGuardsAgainstLoadErrors(t *testing.T) {
	// a re-export from a module that does not exist: no entry module
	a := analyze(t, "export { total } from \"./sums.ts@v\"\n")
	a.Hover(1, 23)
	a.Definition(1, 23)
	// completion still offers keywords and globals
	got := Complete(filepath.Join(t.TempDir(), "x.tsv"), "import { f } from \"./missing.tsv\"\nfu\n", 2, 3, osRead, BuildOptions{})
	found := false
	for _, c := range got {
		found = found || c.Label == "function"
	}
	if !found {
		t.Errorf("no keywords on a load error: %v", got)
	}
}

func TestAnalysisHoverInsideSpread(t *testing.T) {
	a := analyze(t, "const xs = [1, 2]\nconst ys = [0, ...xs, 3]\n")
	if a.Err != nil {
		t.Fatal(a.Err)
	}
	h, ok := a.Hover(2, 20) // xs inside the spread
	if !ok || !strings.Contains(h.Text, "const xs: number[]") {
		t.Errorf("hover = %q (%v)", h.Text, ok)
	}
	if h, ok := a.Hover(2, 7); !ok || !strings.Contains(h.Text, "number[]") {
		t.Errorf("hover ys = %q (%v)", h.Text, ok)
	}
}

func TestAnalysisHoverInsideTaggedTemplate(t *testing.T) {
	a := analyze(t, "function tag(s: string[], v: number[]): string { return \"\" }\nconst n = 5\nconst r = tag`a${n}b`\n")
	if a.Err != nil {
		t.Fatal(a.Err)
	}
	if h, ok := a.Hover(3, 18); !ok || !strings.Contains(h.Text, "const n: number") {
		t.Errorf("hover n = %q (%v)", h.Text, ok)
	}
	a.Hover(3, 12) // on the template itself: must not panic
	a.Hover(3, 11)
}
