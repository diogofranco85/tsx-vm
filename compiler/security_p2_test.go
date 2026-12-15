package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Security P2: the audit's compiler PoCs.

// Nesting is limited, with a normal diagnostic, so the checker, codegen and
// formatter (recursive over the AST) never see a tree deeper than 1000.
func TestNestingLimit(t *testing.T) {
	deep := func(open, mid, closer string, n int) string {
		return strings.Repeat(open, n) + mid + strings.Repeat(closer, n)
	}
	srcs := map[string]func(n int) string{
		"parens": func(n int) string { return "const x = " + deep("(", "1", ")", n) + "\n" },
		"arrays": func(n int) string { return "const y = " + deep("[", "", "]", n) + "\n" },
		"blocks": func(n int) string { return "function f(): void {" + deep("{", "", "}", n) + "}\n" },
		"types":  func(n int) string { return "type T = " + deep("Array<", "number", ">", n) + "\n" },
		"unary":  func(n int) string { return "const x = " + strings.Repeat("!", n) + "true\n" },
		"calls": func(n int) string {
			return "function id(x: number): number { return x }\nconst x = " + deep("id(", "1", ")", n) + "\n"
		},
	}
	for name, mk := range srcs {
		{
			if _, err := Parse(mk(900), "ok.tsv"); err != nil {
				t.Errorf("%s at 900: %v", name, err)
			}
			if out, err := Format(mk(900), "ok.tsv"); err != nil || out == "" {
				t.Errorf("%s at 900 does not format: %v", name, err)
			}
		}
		start := time.Now()
		_, err := Parse(mk(100000), "deep.tsv")
		if err == nil || !strings.Contains(err.Error(), "deep.tsv:") || !strings.Contains(err.Error(), "nesting is too deep") {
			t.Errorf("%s at 100000: %v", name, err)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s took %v", name, d)
		}
	}
	// A 900-deep program goes through the checker and codegen.
	if _, err := Build(srcs["parens"](900)+"console.log(x)\n", "ok.tsv"); err != nil {
		t.Errorf("900 parentheses: %v", err)
	}
	if _, err := Build(srcs["calls"](900)+"console.log(x)\n", "ok.tsv"); err != nil {
		t.Errorf("900 calls: %v", err)
	}
}

// 20 nested `type P<T> = [T, T]` is 2^20 leaves: refused, not expanded.
func TestExponentialTypeIsRefused(t *testing.T) {
	var b strings.Builder
	b.WriteString("type P<T> = [T, T]\ntype A1 = P<number>\n")
	for i := 2; i <= 30; i++ {
		b.WriteString("type A" + itoa(i) + " = P<A" + itoa(i-1) + ">\n")
	}
	b.WriteString("function g(x: A30): number { return 1 }\nconsole.log(1)\n")
	start := time.Now()
	_, err := Build(b.String(), "g.tsv")
	if err == nil || !strings.Contains(err.Error(), "type is too large to expand") {
		t.Errorf("err = %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("took %v", d)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for ; n > 0; n /= 10 {
		s = string(rune('0'+n%10)) + s
	}
	return s
}

// A program never holds a value of the library-internal `$any` type.
func TestOpaqueTypeCannotEscape(t *testing.T) {
	for name, src := range map[string]string{
		"wrap":  "import { expect } from \"tsv:test\"\nimport { Buffer } from \"tsv:buffer\"\nconst v = await expect(Promise.resolve(42)).resolves.value()\nconst b = Buffer.wrap(v)\n",
		"adopt": "import { expect } from \"tsv:test\"\nconst v = await expect(Promise.resolve(new Uint8Array(4))).resolves.value()\nconst u = new Uint8Array(0)\nu.adopt(v)\n",
	} {
		if _, err := Build(src, "s.tsv"); err == nil || !strings.Contains(err.Error(), "library-internal") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// EventEmitter's keys are one literal at a time.
func TestEventKeyMustBeASingleLiteral(t *testing.T) {
	head := "import { EventEmitter } from \"tsv:events\"\ninterface Ev { a: (n: number) => void; b: (s: string) => void; }\nconst em = new EventEmitter<Ev>()\n"
	for name, body := range map[string]string{
		"explicit": "em.on<\"a\" | \"b\">(\"b\", (n: number): void => { console.log(n + 1) })\n",
		"inferred": "const k: \"a\" | \"b\" = Math.random() > 2 ? \"a\" : \"b\"\nem.on(k, (n: number): void => { console.log(n + 1) })\n",
		"emit":     "const k: \"a\" | \"b\" = Math.random() > 2 ? \"a\" : \"b\"\nem.emit(k, 1)\n",
	} {
		if _, err := Build(head+body, "j.tsv"); err == nil || !strings.Contains(err.Error(), "must be a single key") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Build(head+"em.on(\"a\", (n: number): void => { console.log(n) })\nem.emit(\"b\", \"x\")\n", "j.tsv"); err != nil {
		t.Errorf("a single literal still works: %v", err)
	}
}

// `export internal` follows the real directory of the file, not a symlink's.
func TestInternalThroughSymlink(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"a/x.tsv": "export internal function secret(): string { return \"s\" }\n",
		"b/y.tsv": "import { secret } from \"./link.tsv\"\nconsole.log(secret())\n",
	})
	if err := os.Symlink(filepath.Join(dir, "a", "x.tsv"), filepath.Join(dir, "b", "link.tsv")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	_, err := BuildFile(filepath.Join(dir, "b", "y.tsv"))
	if err == nil || !strings.Contains(err.Error(), "internal") {
		t.Errorf("err = %v", err)
	}
}
