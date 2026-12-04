package repl

import (
	"errors"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

func run(t *testing.T, host *vm.Host, input string) string {
	t.Helper()
	var out strings.Builder
	err := Run(Config{Dir: t.TempDir(), Host: host, Clock: vm.NewVirtualClock()}, strings.NewReader(input), &out, &out)
	var exit *ExitError
	if err != nil && !errors.As(err, &exit) { // process.exit is a result, not a failure
		t.Fatal(err)
	}
	return out.String()
}

func TestPersistenceAndPrinting(t *testing.T) {
	got := run(t, nil, "let x = 1\nconsole.log(\"side\")\nx = x + 1\nx\nfunction f(n: number): number { return n * x }\nf(10)\n\"hi\"\n[1, 2]\n")
	want := "side\n2\n2\n20\n'hi'\n[ 1, 2 ]\n"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestSideEffectsRunOnce(t *testing.T) {
	got := run(t, nil, "let n = 0\nfunction bump(): number { n = n + 1; return n }\nbump()\nconsole.log(\"once\")\nbump()\nn\n")
	if got != "1\nonce\n2\n2\n" {
		t.Errorf("got %q", got)
	}
}

func TestClassesAndTypes(t *testing.T) {
	got := run(t, nil, "interface P { x: number }\ntype Id = number\nclass A implements P { x = 3 }\nconst a = new A()\na.x\nlet i: Id = 4\ni\n")
	if got != "3\n4\n" {
		t.Errorf("got %q", got)
	}
}

func TestRedeclarationAndErrorsContinue(t *testing.T) {
	got := run(t, nil, "let x = 1\nlet x = 2\nlet y: string = 3\nx + 1\nundefinedName\nx\n")
	for _, want := range []string{"<repl>:1:5: ", "already declared", "<repl>:1:17: ", "cannot assign a value of type number", "<repl>:1:1: "} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	if !strings.Contains(got, "2\n") || !strings.HasSuffix(got, "1\n") {
		t.Errorf("session did not continue: %q", got)
	}
}

func TestRuntimeErrorContinues(t *testing.T) {
	got := run(t, nil, "let a = [1]\nfunction boom(): number { throw new Error(\"bad\") }\nboom()\na.length\n")
	if !strings.Contains(got, "bad") || !strings.HasSuffix(got, "1\n") {
		t.Errorf("got %q", got)
	}
}

func TestMultiLine(t *testing.T) {
	got := run(t, nil, "function add(a: number,\n  b: number): number {\n  return a + b\n}\nadd(2,\n 3)\nconst o = {\n  k: 1,\n}\no.k\n")
	if got != "5\n1\n" {
		t.Errorf("got %q", got)
	}
}

func TestTypeAndHelp(t *testing.T) {
	got := run(t, nil, "let s = \"a\"\n.type s\n.type [1, 2]\n.type nope\n.help\n.bogus\n.exit\ns\n")
	if !strings.Contains(got, "string\nnumber[]\n") || !strings.Contains(got, "<repl>:1:1:") || !strings.Contains(got, ".exit") || !strings.Contains(got, "unknown command .bogus") {
		t.Errorf("got %q", got)
	}
	if strings.Contains(got, "'a'") {
		t.Errorf(".exit did not stop: %q", got)
	}
}

func TestTopLevelAwait(t *testing.T) {
	got := run(t, nil, "async function f(): Promise<number> { await sleep(5); return 7 }\nawait f()\nconst p = f()\nawait p\n")
	if got != "7\n7\n" {
		t.Errorf("got %q", got)
	}
}

func TestPermissions(t *testing.T) {
	denied := run(t, &vm.Host{}, "import { readFileSync } from \"tsv:fs\"\nreadFileSync(\"/etc/hostname\", \"utf8\")\n")
	if !strings.Contains(denied, "denied") {
		t.Errorf("read should be denied: %q", denied)
	}
	allowed := &vm.Host{}
	allowed.Perms = vm.AllowAll()
	got := run(t, allowed, "import { existsSync } from \"tsv:fs\"\nexistsSync(\"/\")\n")
	if got != "true\n" {
		t.Errorf("got %q", got)
	}
}

func TestImportsPersist(t *testing.T) {
	got := run(t, nil, "import { basename } from \"tsv:path\"\nbasename(\"/a/b.txt\")\nbasename(\"/c\")\n")
	if got != "'b.txt'\n'c'\n" {
		t.Errorf("got %q", got)
	}
}

func TestProcessExit(t *testing.T) {
	got := run(t, nil, "1\nprocess.exit(0)\n2\n")
	if got != "1\n" {
		t.Errorf("got %q", got)
	}
}

func TestPrompt(t *testing.T) {
	var out strings.Builder
	Run(Config{Dir: t.TempDir(), Prompt: true}, strings.NewReader("1 +\n2\n"), &out, &out)
	if !strings.HasPrefix(out.String(), "> ") {
		t.Errorf("got %q", out.String())
	}
}

func TestNarrowingDoesNotCrossInputs(t *testing.T) {
	got := run(t, nil, "let w: string | null = null\nfunction t(): void { throw new Error(\"t\") }\nt(); w = \"s\"\nw.length\n")
	if !strings.Contains(got, "possibly null") || strings.Contains(got, "internal") {
		t.Errorf("got %q", got)
	}
	got = run(t, nil, "let w: string | null = \"a\"\nasync function g(): Promise<void> { await Promise.resolve(1); w = null }\ng(); w = \"x\"\nw.length\n")
	if !strings.Contains(got, "possibly null") || strings.Contains(got, "internal") {
		t.Errorf("async: got %q", got)
	}
}

func TestReachabilityDoesNotCrossInputs(t *testing.T) {
	for _, in := range []string{"throw new Error(\"x\")\n", "let q = 1\nq = 2; throw new Error(\"x\")\n", "let c = true\nif (c) { throw new Error(\"x\") } else { throw new Error(\"y\") }\n"} {
		got := run(t, nil, in+"console.log(\"after\")\n")
		if strings.Contains(got, "unreachable") || !strings.HasSuffix(got, "after\n") {
			t.Errorf("%q: got %q", in, got)
		}
	}
}

func TestExitCodeIsPropagated(t *testing.T) {
	var out strings.Builder
	err := Run(Config{Dir: t.TempDir()}, strings.NewReader("process.exit(3)\n"), &out, &out)
	var ee *ExitError
	if !errors.As(err, &ee) || ee.Code != 3 {
		t.Errorf("got %v", err)
	}
}

func TestSpread(t *testing.T) {
	got := run(t, nil, "const xs = [1, 2]\n[...xs, 3]\n")
	if got != "[ 1, 2, 3 ]\n" {
		t.Errorf("got %q", got)
	}
}

func TestAccessors(t *testing.T) {
	got := run(t, nil, "class T { c = 0\n get f(): number { return this.c + 32 }\n set f(v: number) { this.c = v - 32 } }\nconst t = new T()\nt.f = 100\nt.f\nt.f += 1\nt.c\n")
	if got != "100\n100\n101\n69\n" {
		t.Errorf("got %q", got)
	}
}

func TestTaggedTemplate(t *testing.T) {
	got := run(t, nil, "function t(s: string[], v: number[]): string { return s.join(\"|\") + String(v.length) }\nt`a${1}b`\n")
	if got != "'a|b1'\n" {
		t.Errorf("got %q", got)
	}
}
