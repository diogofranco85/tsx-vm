package compiler

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// dumpAST renders a parsed file without positions, so two parses compare
// equal exactly when they have the same shape.
func dumpAST(v reflect.Value, sb *strings.Builder) {
	switch v.Kind() {
	case reflect.Ptr, reflect.Interface:
		if v.IsNil() {
			sb.WriteString("nil")
			return
		}
		dumpAST(v.Elem(), sb)
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(Pos{}) {
			return
		}
		sb.WriteString(v.Type().Name() + "{")
		for i := 0; i < v.NumField(); i++ {
			if !v.Type().Field(i).IsExported() {
				continue
			}
			sb.WriteString(v.Type().Field(i).Name + ":")
			dumpAST(v.Field(i), sb)
			sb.WriteByte(',')
		}
		sb.WriteByte('}')
	case reflect.Slice:
		sb.WriteByte('[')
		for i := 0; i < v.Len(); i++ {
			dumpAST(v.Index(i), sb)
			sb.WriteByte(',')
		}
		sb.WriteByte(']')
	default:
		fmt.Fprintf(sb, "%v", v.Interface())
	}
}

func astOf(t *testing.T, src, name string) string {
	t.Helper()
	f, err := Parse(src, name)
	if err != nil {
		t.Fatalf("%s does not parse: %v", name, err)
	}
	var sb strings.Builder
	dumpAST(reflect.ValueOf(f), &sb)
	return sb.String()
}

// fmtSources lists every source the formatter must handle: the examples that
// compile, the stdlib sources written in TSX-VM, and the fixtures.
func fmtSources(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, pat := range []string{"../examples/*.tsv", "../stdlib/*.tsv", "../stdlib/modules/*.tsv", "testdata/fmt/*.tsv"} {
		m, err := filepath.Glob(pat)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range m {
			if strings.HasSuffix(p, ".d.tsv") || strings.HasSuffix(p, "/error.tsv") && strings.Contains(p, "examples") {
				continue // native declarations, and the owner's deliberately invalid sample
			}
			out = append(out, p)
		}
	}
	if len(out) < 10 {
		t.Fatalf("found only %d sources", len(out))
	}
	return out
}

func TestFormatRoundTripAndIdempotence(t *testing.T) {
	for _, p := range fmtSources(t) {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		src, name := string(b), p
		if strings.Contains(filepath.ToSlash(p), "/stdlib/") {
			name = "@std/" + filepath.Base(p) // parsed with the standard-library syntax, as tsv fmt does
		}
		once, err := Format(src, name)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if got, want := astOf(t, once, name), astOf(t, src, name); got != want {
			t.Errorf("%s: formatting changed the AST\n%s", p, once)
		}
		twice, err := Format(once, name)
		if err != nil || twice != once {
			t.Errorf("%s: not idempotent (err %v)\n--- once\n%s\n--- twice\n%s", p, err, once, twice)
		}
		if strings.Count(src, "//")+strings.Count(src, "/*") != strings.Count(once, "//")+strings.Count(once, "/*") {
			t.Errorf("%s: a comment was lost or duplicated", p)
		}
	}
}

func TestFormatGolden(t *testing.T) {
	for _, name := range []string{"messy", "comments", "spread", "accessors", "tagged", "keyof", "rest", "using", "records", "bitwise", "recorddecorators"} {
		src, err := os.ReadFile("testdata/fmt/" + name + ".tsv")
		if err != nil {
			t.Fatal(err)
		}
		got, err := Format(string(src), name+".tsv")
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile("testdata/fmt/" + name + ".golden")
		if err != nil {
			t.Fatal(err)
		}
		if got != string(want) {
			t.Errorf("%s: output differs from the golden file\n--- got\n%s", name, got)
		}
	}
}

func TestFormatSmall(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"\n\n", ""},
		{"let x=1;", "let x = 1\n"},
		{"import *  as os from \"tsv:os\"", "import * as os from \"tsv:os\"\n"},
		{"export *from \"./a.tsv\"", "export * from \"./a.tsv\"\n"},
		{"let x=1;let y=2", "let x = 1; let y = 2\n"},
		{"const a = 1;\n(a)\n", "const a = 1;\n(a)\n"},
		{"let s = 'it\\'s \"q\"'", "let s = \"it's \\\"q\\\"\"\n"},
		{"let x = a<b", "let x = a < b\n"},
		{"let x: Array<number> = [1]", "let x: Array<number> = [1]\n"},
		{"let x = 1\n\n\n\nlet y = 2", "let x = 1\n\nlet y = 2\n"},
		{"function f(): void {\n\n  g()\n\n}", "function f(): void {\n  g()\n}\n"},
		{"let x = - -1", "let x = - -1\n"},
		{"let x = a - -b", "let x = a - -b\n"},
		{"let x = a ?? b", "let x = a ?? b\n"},
		{"let b = a\n++a", "let b = a\n++a\n"},
		{"let x = o?.a?.[0]", "let x = o?.a?.[0]\n"},
		{"let x = a ? b : c", "let x = a ? b : c\n"},
		{"let x: number|null = null", "let x: number | null = null\n"},
		{"// only\n", "// only\n"},
		{"let x = 2 |> (% + 1)", "let x = 2 |> (% + 1)\n"},
		{"let x = 2 |>%*3", "let x = 2 |> % * 3\n"},
		{"let x = 5 % 2", "let x = 5 % 2\n"},
		{"let x = if (a) {1} else {2} + 1", "let x = if (a) { 1 } else { 2 } + 1\n"},
		{"let x = do {1} + 1", "let x = do { 1 } + 1\n"},
		{"let x: readonly (number | string)[] = a", "let x: readonly (number | string)[] = a\n"},
		{"let x = 1 /* a */ + 2", "let x = 1 /* a */ + 2\n"},
	}
	for _, c := range cases {
		got, err := Format(c.in, "t.tsv")
		if err != nil {
			t.Errorf("%q: %v", c.in, err)
		} else if got != c.want {
			t.Errorf("Format(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestFormatErrorPosition(t *testing.T) {
	_, err := Format("let x = 1\nlet y = )\n", "bad.tsv")
	if err == nil || err.Error() != "bad.tsv:2:9: expected an expression, found ')'" {
		t.Errorf("got %v", err)
	}
}

// TestFormatTypeAngles: the '<' and '>' of type lists stick to their name,
// a generic arrow keeps the space after '=', and comparisons keep spaces.
// The parser reports which angles are type lists; the formatter never guesses.
func TestFormatTypeAngles(t *testing.T) {
	src := "function id<T>(x: T): T {\n  return x\n}\n" +
		"const twice = <T>(x: T): T[] => [x, x]\n" +
		"const xs: Array<number> = [1]\n" +
		"const a = 1\nconst b = 2\n" +
		"console.log(id<boolean>(true), a<b, a  >  b, twice(2))\n"
	want := "function id<T>(x: T): T {\n  return x\n}\n" +
		"const twice = <T>(x: T): T[] => [x, x]\n" +
		"const xs: Array<number> = [1]\n" +
		"const a = 1\nconst b = 2\n" +
		"console.log(id<boolean>(true), a < b, a > b, twice(2))\n"
	got, err := Format(src, "a.tsv")
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
