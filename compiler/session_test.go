package compiler

import (
	"strings"
	"testing"
)

func TestSessionCarriesDeclarationsAndNumbersResults(t *testing.T) {
	s, err := NewSession(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	step := func(in string) *Step {
		t.Helper()
		st, err := s.Add(in)
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		s.Commit(st)
		return st
	}
	if st := step("let x = 1\n"); st.Print != -1 {
		t.Errorf("a declaration is not printed: %d", st.Print)
	}
	st := step("x + 1\n")
	if st.Print < 0 || !strings.HasPrefix(st.Image.Globals[st.Print], "$1: number") {
		t.Errorf("print global = %d %v", st.Print, st.Image.Globals)
	}
	st = step("x + 2\n")
	if !strings.HasPrefix(st.Image.Globals[st.Print], "$2: number") {
		t.Errorf("second result: %v", st.Image.Globals)
	}
	// globals keep their index across inputs
	if st.Image.Globals[0] != "x: number" {
		t.Errorf("x moved: %v", st.Image.Globals)
	}
	// a failed input leaves the session as it was
	if _, err := s.Add("let x = 2\n"); err == nil || !strings.Contains(err.Error(), "<repl>:1:5") {
		t.Errorf("redeclaration: %v", err)
	}
	if _, err := s.Add("x.nope\n"); err == nil {
		t.Error("a type error was accepted")
	}
	step("x\n")
}

func TestSessionErrorLinesCountFromTheInput(t *testing.T) {
	s, _ := NewSession(t.TempDir())
	st, _ := s.Add("let a = 1\nlet b = 2\n")
	s.Commit(st)
	_, err := s.Add("let c = 3\nlet d: string = c\n")
	e, ok := err.(*Error)
	if !ok || e.Line != 2 || e.File != ReplFile {
		t.Errorf("got %v", err)
	}
}

func TestSessionTypeOf(t *testing.T) {
	s, _ := NewSession(t.TempDir())
	st, _ := s.Add("let xs = [1, 2]\n")
	s.Commit(st)
	if ty, err := s.TypeOf("xs.length"); err != nil || ty != "number" {
		t.Errorf("got %q %v", ty, err)
	}
	if _, err := s.TypeOf("nope"); err == nil || !strings.Contains(err.Error(), "<repl>:1:1:") {
		t.Errorf("got %v", err)
	}
}

func TestIncomplete(t *testing.T) {
	for src, want := range map[string]bool{
		"f(": true, "{\n": true, "[1,": true, "`a${": true, "/* x": true, "let a = 1": false, "f()": false, "}": false, "\"open": false, "": false,
	} {
		if got := Incomplete(src); got != want {
			t.Errorf("Incomplete(%q) = %v, want %v", src, got, want)
		}
	}
}

func TestOfflineRemoteNeverDownloads(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := writeFile(dir, name, body); err != nil {
			t.Fatal(err)
		}
	}
	write("tsv.package.json", `{"name":"x","tsv":{"dependencies":{"github.com/nobody/nothing":"v1.0.0"}}}`)
	write("tsv.sum", "github.com/nobody/nothing v1.0.0 h1:AAAA\n")
	a := Analyze(dir+"/m.tsv", "import { f } from \"github.com/nobody/nothing\"\nf()\n", osRead, BuildOptions{})
	if a.Err == nil || !strings.Contains(a.Err.Detail, "never downloads") {
		t.Errorf("got %v", a.Err)
	}
}

func TestSessionTypeOfMultiLineErrorPosition(t *testing.T) {
	s, _ := NewSession(t.TempDir())
	st, _ := s.Add("let a = 1\nlet b = 2\n")
	s.Commit(st)
	_, err := s.TypeOf("[1,\n  nope]")
	e, ok := err.(*Error)
	if !ok || e.Line != 2 || e.Col != 3 {
		t.Errorf("got %v, want line 2 col 3", err)
	}
}

func TestSessionTypeOfErrorAtEndStaysInsideTheExpression(t *testing.T) {
	s, _ := NewSession(t.TempDir())
	st, _ := s.Add("let a = 1\n")
	s.Commit(st)
	for expr, want := range map[string][2]int{"[1,": {1, 4}, "(1 +\n  2 *": {2, 6}, "a.": {1, 3}} {
		_, err := s.TypeOf(expr)
		e, ok := err.(*Error)
		if !ok || e.Line != want[0] || e.Col != want[1] {
			t.Errorf("%q: got %v, want line %d col %d", expr, err, want[0], want[1])
		}
	}
}

func TestSessionTypeOfErrorOnALaterLine(t *testing.T) {
	s, _ := NewSession(t.TempDir())
	st, _ := s.Add("let a = 1\nlet b = 2\n")
	s.Commit(st)
	_, err := s.TypeOf("[1,\n  nope]")
	if e, ok := err.(*Error); !ok || e.Line != 2 || e.Col != 3 {
		t.Errorf("got %v, want 2:3", err)
	}
}
