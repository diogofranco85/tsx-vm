// Package main_test runs the CLI end to end: it builds the toolchain binary
// once, then drives it the way a user would.
package main_test

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var tsvBinary string

// TestMain builds bin/tsv once for the whole suite. Running the real binary is
// the point: it covers argument handling, file IO and exit codes, which a
// library-level test cannot.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "tsv-e2e")
	if err != nil {
		panic(err)
	}
	tsvBinary = filepath.Join(dir, "tsv")
	os.Setenv("TSV_HOME", filepath.Join(dir, "home")) // never the real ~/.tsv

	build := exec.Command("go", "build", "-o", tsvBinary, ".")
	build.Env = append(os.Environ(), "GOTOOLCHAIN=local")
	if out, err := build.CombinedOutput(); err != nil {
		os.RemoveAll(dir)
		panic("building the CLI failed: " + string(out))
	}

	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// tsv runs the CLI and returns stdout, stderr and the exit code.
func tsv(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(tsvBinary, args...)
	cmd.Dir = ".." // run from the repo root so examples/ resolves
	var out, errb strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	if exit, ok := err.(*exec.ExitError); ok {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatalf("running tsv %v: %v", args, err)
	}
	return out.String(), errb.String(), code
}

// runOK requires a successful run and returns stdout.
func runOK(t *testing.T, args ...string) string {
	t.Helper()
	stdout, stderr, code := tsv(t, args...)
	if code != 0 {
		t.Fatalf("tsv %v exited %d\nstderr: %s", args, code, stderr)
	}
	return stdout
}

func TestRunFib(t *testing.T) {
	want := `fib 0 = 0
fib 1 = 1
fib 2 = 1
fib 3 = 2
fib 4 = 3
fib 5 = 5
fib 6 = 8
fib 7 = 13
fib 8 = 21
fib 9 = 34
`
	if got := runOK(t, "run", "examples/fib.tsv"); got != want {
		t.Errorf("fib output:\n got %q\nwant %q", got, want)
	}
}

func TestRunFizzBuzz(t *testing.T) {
	var lines []string
	for i, label := range []string{
		"", "", "Fizz", "", "Buzz", "Fizz", "", "", "Fizz", "Buzz",
		"", "Fizz", "", "", "FizzBuzz", "", "", "Fizz", "", "Buzz",
	} {
		if label == "" {
			lines = append(lines, fmt.Sprintf("valor retornado %d", i+1))
		} else {
			lines = append(lines, label+" teste teste")
		}
	}
	want := strings.Join(lines, "\n") + "\n"
	if got := runOK(t, "run", "examples/fizzbuzz.tsv"); got != want {
		t.Errorf("fizzbuzz output:\n got %q\nwant %q", got, want)
	}
}

func TestRunFactorial(t *testing.T) {
	out := runOK(t, "run", "examples/factorial.tsv")
	for _, want := range []string{
		"0 ! = 1 (recursive: 1 )",
		"5 ! = 120 (recursive: 120 )",
		"10 ! = 3628800 (recursive: 3628800 )",
		// 18! is the largest factorial that is exact in float64. Printing it
		// in full proves `number` really carries 53 bits of mantissa.
		"18! = 6402373705728000",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("factorial output is missing %q:\n%s", want, out)
		}
	}
}

func TestRunOperators(t *testing.T) {
	want := "n = 56\n2 ** 3 ** 2 = 512, ok: true\nab! null=null nested=[112]\n"
	if got := runOK(t, "run", "examples/operators.tsv"); got != want {
		t.Errorf("operators output:\n got %q\nwant %q", got, want)
	}
}

func TestRunCollections(t *testing.T) {
	want := strings.Join([]string{
		"[ 3, 3, 5, 5, 5 ] max 5",
		"4.20",
		"-1",
		"6 OLÁ 😀 true",
		"[ [ 1, 2 ], [ 13, 4 ] ]",
		"bigint 18446744073709551616n 18446744073709552000 true",
		"42 41! 255",
		"float 3.44345",
	}, "\n") + "\n"
	if got := runOK(t, "run", "examples/collections.tsv"); got != want {
		t.Errorf("collections output:\n got %q\nwant %q", got, want)
	}
}

// TestArrayIndexOutOfRangeTraps: there is no undefined, so a bad index is a
// runtime error with a located trace instead of a silent value.
func TestArrayIndexOutOfRangeTraps(t *testing.T) {
	src := filepath.Join(t.TempDir(), "oob.tsv")
	if err := os.WriteFile(src, []byte("const xs = [1, 2, 3]\nconsole.log(xs[3])\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stderr, code := tsv(t, "run", src)
	if code == 0 {
		t.Fatal("expected a non-zero exit code")
	}
	for _, want := range []string{
		"runtime error: index 3 is out of range for an array of length 3",
		"at <module> (oob.tsv:2)",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr is missing %q:\n%s", want, stderr)
		}
	}
}

func TestRunClosures(t *testing.T) {
	want := strings.Join([]string{
		"counters 2 1 [Function (anonymous)]",
		"per-iteration [ 0, 1, 2 ]",
		"identity true false",
		"ops [ 9, 18, 3 ]",
		"twice 20 [ 2, 4, 6 ] [Function: double]",
		"recursion odd 3628800",
		"filter [ 5, 3, 8 ] 8 null",
		"index 2 1 -1",
		"tests true true",
		"reduce 17 >5381",
		"reduceRight <1835 [ 5, -5, 3, -3, 8, -8, 1, -1 ]",
		"forEach 0:5 1:3 2:8 3:1 ",
		"sorted edu bia duda ana caio",
		"chain 5 null 0",
		"call null",
		"call 42",
	}, "\n") + "\n"
	if got := runOK(t, "run", "examples/closures.tsv"); got != want {
		t.Errorf("closures output:\n got %q\nwant %q", got, want)
	}
}

func TestRunClasses(t *testing.T) {
	want := strings.Join([]string{
		"circle with area 3.14",
		"rect with area 6.00",
		"square: rect with area 4.00",
		"created 3",
		"rect is a rect 2 x 3",
		"rect is a rect 2 x 2",
		"sum { x: 14, y: 26 }",
		"{ label: 'origin', note: null } no note",
		"lengths [ 5, 10 ] [ 5, 5 ] (3, 4) (6, 8)",
		"{ x: 42, y: 'a', inner: { ok: true } } Circle { name: 'circle', r: 2 } true false",
		"[ 'cat with 9 lives', 'fish with 2 fins' ]",
		"downcast 2",
		"counter 3 Counter { n: 3 }",
	}, "\n") + "\n"
	if got := runOK(t, "run", "examples/classes.tsv"); got != want {
		t.Errorf("classes output:\n got %q\nwant %q", got, want)
	}
	// The compiled image runs the same, through the loader's checks.
	out := filepath.Join(t.TempDir(), "classes.tsvc")
	runOK(t, "build", "examples/classes.tsv", "-o", out)
	if got := runOK(t, "run", out); got != want {
		t.Errorf("classes from bytecode:\n got %q\nwant %q", got, want)
	}
}

func TestRunUnions(t *testing.T) {
	want := strings.Join([]string{
		"circle r=1 3.14",
		"square 2 4.00",
		"rect 2x3 6.00",
		"0 11 green south sideways",
		"favorite is green",
		"number 42; string of length 5; yes",
		"idle -> running -> done",
		"one two | two | three | many",
		"4",
	}, "\n") + "\n"
	if got := runOK(t, "run", "examples/unions.tsv"); got != want {
		t.Errorf("unions output:\n got %q\nwant %q", got, want)
	}
	// The switch tables go through the loader's checks when run from bytecode.
	out := filepath.Join(t.TempDir(), "unions.tsvc")
	runOK(t, "build", "examples/unions.tsv", "-o", out)
	if got := runOK(t, "run", out); got != want {
		t.Errorf("unions from bytecode:\n got %q\nwant %q", got, want)
	}
}

// TestTrapInsideACallbackHasTheFullTrace: the callback, the synthesized
// helper and the caller all appear, with real lines where there is source.
func TestTrapInsideACallbackHasTheFullTrace(t *testing.T) {
	src := filepath.Join(t.TempDir(), "cb.tsv")
	program := `const xs = [1, 2]
function at(i: number): number {
  return xs[i]
}
console.log(xs.map(x => at(x)))
const empty: number[] = []
console.log(empty.reduce((s, x) => s + x))`
	if err := os.WriteFile(src, []byte(program), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stderr, code := tsv(t, "run", src)
	if code == 0 {
		t.Fatal("an out-of-range index in a callback should exit non-zero")
	}
	want := "runtime error: index 2 is out of range for an array of length 2\n" +
		"\tat at (cb.tsv:3)\n" +
		"\tat <anonymous> (cb.tsv:5)\n" +
		"\tat <Array.map:(number) => number>\n" +
		"\tat <module> (cb.tsv:5)\n"
	if stderr != want {
		t.Errorf("trace:\n got %q\nwant %q", stderr, want)
	}

	program = "const empty: number[] = []\nconsole.log(empty.reduce((s, x) => s + x))"
	if err := os.WriteFile(src, []byte(program), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stderr, _ = tsv(t, "run", src)
	want = "runtime error: Array.reduce: reduce of an empty array with no initial value\n" +
		"\tat <Array.reduce:(number, number) => number>\n" +
		"\tat <module> (cb.tsv:2)\n"
	if stderr != want {
		t.Errorf("reduce trace:\n got %q\nwant %q", stderr, want)
	}
}

func TestRunNullable(t *testing.T) {
	want := "ana\nanon\n(nobody)\nlength 3\ngreeted 2 times\n"
	if got := runOK(t, "run", "examples/nullable.tsv"); got != want {
		t.Errorf("nullable output:\n got %q\nwant %q", got, want)
	}
}

// TestReadingAGlobalBeforeItsDeclarationTraps: a function may run before the
// top-level `const` it reads has been initialized. That is JavaScript's
// temporal dead zone, and it is a runtime error with a stack trace.
func TestReadingAGlobalBeforeItsDeclarationTraps(t *testing.T) {
	src := filepath.Join(t.TempDir(), "tdz.tsv")
	program := "show()\nconst limit = 3\nfunction show(): void {\n  console.log(limit)\n}\n"
	if err := os.WriteFile(src, []byte(program), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stderr, code := tsv(t, "run", src)
	if code == 0 {
		t.Fatal("expected a non-zero exit code")
	}
	for _, want := range []string{
		`runtime error: cannot access "limit" before its declaration runs`,
		"at show (tdz.tsv:4)",
		"at <module> (tdz.tsv:1)",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr is missing %q:\n%s", want, stderr)
		}
	}
}

func TestRunLoops(t *testing.T) {
	out := runOK(t, "run", "examples/loops.tsv")
	for _, want := range []string{
		"sum of even numbers up to 20: 110",
		"float total: 2.5",
		// Short-circuiting is observable, not an optimization: the skipped
		// side divides by zero.
		"short-circuit on && worked",
		"short-circuit on || worked",
		"primes found: 10",

		// The numeric semantics of v2, end to end. In v1 "7 / 2" was 3.
		"7 / 2 = 3.5",
		"-7 / 2 = -3.5",
		"7 % 2 = 1",
		"-7 % 2 = -1",   // remainder keeps the dividend's sign
		"7.5 % 2 = 1.5", // and is defined for non-integers
		"1 / 0 = Infinity",
		"-1 / 0 = -Infinity",
		"0 / 0 = NaN",
		"4 / 2 = 2", // an integral result prints without a decimal point

		"hello world true",
		"null === null: true",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("loops output is missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "unreachable") {
		t.Errorf("short-circuit failed, the skipped branch ran:\n%s", out)
	}
	// Go prints these as +Inf and NaN; JavaScript prints Infinity.
	if strings.Contains(out, "+Inf") {
		t.Errorf("output uses Go's float formatting rather than JavaScript's:\n%s", out)
	}
}

func TestBuildThenRunBytecode(t *testing.T) {
	// Compiling to .tsvc and running the image must match running the source.
	out := filepath.Join(t.TempDir(), "fib.tsvc")
	msg := runOK(t, "build", "examples/fib.tsv", "-o", out)
	if !strings.Contains(msg, "wrote "+out) {
		t.Errorf("build did not report the output file: %q", msg)
	}

	info, err := os.Stat(out)
	if err != nil {
		t.Fatalf("build produced no file: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("build produced an empty file")
	}

	fromSource := runOK(t, "run", "examples/fib.tsv")
	fromBytecode := runOK(t, "run", out)
	if fromSource != fromBytecode {
		t.Errorf("source and bytecode disagree:\n source: %q\n bytecode: %q",
			fromSource, fromBytecode)
	}
}

func TestBuildDefaultsOutputName(t *testing.T) {
	src := filepath.Join(t.TempDir(), "hello.tsv")
	if err := os.WriteFile(src, []byte(`console.log("hi")`), 0o644); err != nil {
		t.Fatal(err)
	}
	runOK(t, "build", src)
	if _, err := os.Stat(strings.TrimSuffix(src, ".tsv") + ".tsvc"); err != nil {
		t.Errorf("build did not default to <name>.tsvc: %v", err)
	}
}

func TestDisasmIsReadable(t *testing.T) {
	out := runOK(t, "disasm", "examples/fib.tsv")
	for _, want := range []string{
		"TSX-VM bytecode v13  entry=<module>  globals=0",
		"function <module>/0",
		"constants:",
		"function fib/1",
		"function main/0",
		"PUSH_CONST",
		"CALL",
		"line ",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("disassembly is missing %q:\n%s", want, out)
		}
	}
}

func TestDisasmWorksOnBytecode(t *testing.T) {
	out := filepath.Join(t.TempDir(), "fib.tsvc")
	runOK(t, "build", "examples/fib.tsv", "-o", out)
	fromBytecode := runOK(t, "disasm", out)
	// Only a loaded image has a checksum; the rest must match.
	head, rest, _ := strings.Cut(fromBytecode, "\n")
	sum, rest, _ := strings.Cut(rest, "\n")
	if !strings.HasPrefix(sum, "checksum sha256:") || len(sum) != len("checksum sha256:")+64 {
		t.Errorf("disasm of a .tsvc lacks the checksum line: %q", sum)
	}
	if runOK(t, "disasm", "examples/fib.tsv") != head+"\n"+rest {
		t.Error("disassembling the source and the bytecode gave different output")
	}
}

func TestRunRejectsModifiedBytecode(t *testing.T) {
	out := filepath.Join(t.TempDir(), "fib.tsvc")
	runOK(t, "build", "examples/fib.tsv", "-o", out)
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)/2] ^= 0xff
	if err := os.WriteFile(out, data, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"run", "disasm"} {
		_, stderr, code := tsv(t, cmd, out)
		if code == 0 || !strings.Contains(stderr, "fib.tsvc: checksum mismatch (the file was modified or is corrupt)") {
			t.Errorf("%s: code=%d stderr=%q", cmd, code, stderr)
		}
	}
}

func TestCompileErrorsGoToStderrWithExitCode(t *testing.T) {
	cases := []struct {
		name, src, want string
	}{
		{"lex", `function main(): void { let x = #; }`, "unexpected character '#'"},
		{"parse", `function main(): void { let x = ; }`, "expected an expression"},
		{"type", `function main(): void { console.log("a" + 1); }`,
			"operator '+' cannot be applied to string and number"},
		{"possibly null", `function f(s: string | null): string { return s + "a"; }`,
			"'s' is possibly null"},

		// The omitted constructs are named, with the replacement, instead of
		// failing as an unexpected token later on.
		{"loose equality", `function main(): void { console.log(1 == 1); }`,
			"use '===' instead of '=='"},
		{"undefined", `function main(): void { const x = undefined; }`,
			"there is no 'undefined' in TSX-VM; use 'null'"},
		{"any", `function main(): void { const x: any = 1; }`,
			"'any' is not available"},
		{"truthiness", `function main(): void { if (1) { } }`,
			"'if' condition must be boolean, found number"},
	}

	for _, c := range cases {
		src := filepath.Join(t.TempDir(), "bad.tsv")
		if err := os.WriteFile(src, []byte(c.src), 0o644); err != nil {
			t.Fatal(err)
		}
		stdout, stderr, code := tsv(t, "run", src)
		if code == 0 {
			t.Errorf("%s: expected a non-zero exit code", c.name)
		}
		if stdout != "" {
			t.Errorf("%s: errors must not go to stdout, got %q", c.name, stdout)
		}
		if !strings.Contains(stderr, c.want) {
			t.Errorf("%s: stderr %q does not mention %q", c.name, stderr, c.want)
		}
		// Every diagnostic carries file:line:column.
		if !strings.Contains(stderr, "bad.tsv:1:") {
			t.Errorf("%s: diagnostic is not located: %q", c.name, stderr)
		}
	}
}

// TestNumberDivisionByZeroDoesNotTrap: with `number` as float64, 1 / 0 is
// Infinity, exactly as in JavaScript. This is the visible consequence of the
// v1-to-v2 numeric change, so it is pinned end to end.
func TestNumberDivisionByZeroDoesNotTrap(t *testing.T) {
	src := filepath.Join(t.TempDir(), "inf.tsv")
	program := `function main(): void {
  console.log(1 / 0);
  console.log(-1 / 0);
  console.log(0 / 0);
  console.log(7 / 2);
}
main()`
	if err := os.WriteFile(src, []byte(program), 0o644); err != nil {
		t.Fatal(err)
	}
	got := runOK(t, "run", src)
	want := "Infinity\n-Infinity\nNaN\n3.5\n"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRuntimeErrorHasStackTrace(t *testing.T) {
	src := filepath.Join(t.TempDir(), "boom.tsv")
	// A stack overflow is the trap reachable from the stage-7 subset: integer
	// division by zero needs i32, which has no literal form yet, and `number`
	// division never traps.
	program := `function down(n: number): number {
  return down(n + 1);
}

function main(): void {
  console.log("before");
  console.log(down(0));
}
main()`
	if err := os.WriteFile(src, []byte(program), 0o644); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := tsv(t, "run", src)
	if code == 0 {
		t.Fatal("runaway recursion should exit non-zero")
	}
	// Output produced before the fault must survive the buffered writer.
	if !strings.Contains(stdout, "before") {
		t.Errorf("output before the error was lost: %q", stdout)
	}
	if !strings.Contains(stderr, "call stack overflow") {
		t.Errorf("stderr does not explain the fault: %q", stderr)
	}
	// The trace is innermost first and resolves lines through the line table.
	if !strings.Contains(stderr, "at down (boom.tsv:2)") {
		t.Errorf("trace is missing the faulting frame: %q", stderr)
	}
	if !strings.Contains(stderr, "at main (boom.tsv:7)") {
		t.Errorf("trace is missing the caller: %q", stderr)
	}
}

// TestDeepRecursionSucceeds: frames live on the VM heap and the interpreter
// loop is not recursive, so a deep but bounded call chain must work.
func TestDeepRecursionSucceeds(t *testing.T) {
	src := filepath.Join(t.TempDir(), "deep.tsv")
	program := `function down(n: number): number {
  if (n === 0) {
    return 0;
  }
  return down(n - 1);
}

function main(): void {
  console.log(down(5000));
}
main()`
	if err := os.WriteFile(src, []byte(program), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := runOK(t, "run", src); got != "0\n" {
		t.Errorf("5000 frames gave %q, want 0", got)
	}
}

func TestConsoleErrorGoesToStderr(t *testing.T) {
	src := filepath.Join(t.TempDir(), "streams.tsv")
	program := `function main(): void {
  console.log("out");
  console.error("err");
  console.warn("warn");
}
main()`
	if err := os.WriteFile(src, []byte(program), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := tsv(t, "run", src)
	if code != 0 {
		t.Fatalf("exited %d: %s", code, stderr)
	}
	if stdout != "out\n" {
		t.Errorf("stdout = %q, want only the console.log output", stdout)
	}
	if stderr != "err\nwarn\n" {
		t.Errorf("stderr = %q, want the error and warning", stderr)
	}
}

func TestBadBytecodeIsRejected(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "junk.tsvc")
	if err := os.WriteFile(bad, []byte("this is not bytecode"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stderr, code := tsv(t, "run", bad)
	if code == 0 {
		t.Fatal("a corrupt image should exit non-zero")
	}
	if !strings.Contains(stderr, "not a .tsvc file") {
		t.Errorf("stderr does not explain the rejection: %q", stderr)
	}
}

func TestMissingFileIsReported(t *testing.T) {
	_, stderr, code := tsv(t, "run", "examples/does-not-exist.tsv")
	if code == 0 {
		t.Fatal("a missing file should exit non-zero")
	}
	if !strings.Contains(stderr, "no such file") {
		t.Errorf("stderr does not mention the missing file: %q", stderr)
	}
}

func TestUsage(t *testing.T) {
	// No arguments prints usage and succeeds; a bad command fails.
	out := runOK(t)
	if !strings.Contains(out, "tsv run") || !strings.Contains(out, "tsv build") {
		t.Errorf("usage does not list the commands:\n%s", out)
	}
	if _, _, code := tsv(t, "nonsense"); code == 0 {
		t.Error("an unknown command should exit non-zero")
	}
	for _, args := range [][]string{{"run"}, {"build"}, {"disasm"}, {"run", "a", "b"}} {
		if _, _, code := tsv(t, args...); code == 0 {
			t.Errorf("tsv %v should have failed", args)
		}
	}
}

func TestRunGenerics(t *testing.T) {
	want := `1 a true [ 2, 2 ]
6 s
2 1 null
3 [ 'a', 'b' ] 3 4
[ 'n1', 'n2', 'n3' ]
`
	if got := runOK(t, "run", "examples/generics.tsv"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRunSpread(t *testing.T) {
	want := "0,1,2,3,4\n3 4\n1,2,3,x\n3\n1,2\nana 30\n3,2,1,0\na,b\n"
	if got := runOK(t, "run", "examples/spread.tsv"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRunSpreadObject(t *testing.T) {
	want := "1 20 3\nlocalhost 8080 true\n80\n7 8 0 0\n1 ana\n1 2 3 3\n1 99\n"
	if got := runOK(t, "run", "--verify", "examples/spread_object.tsv"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRunRestParams(t *testing.T) {
	want := "0 1 6\na:0 b:2 c:2\n0 2\nz7\n2 1 p!\n"
	if got := runOK(t, "run", "--verify", "examples/rest_params.tsv"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRunDestructuring(t *testing.T) {
	want := "ana 31\n10 20 null\n10 20 3\n1 [ 2, 3, 4 ] 2 4\n1 2 3\n1 2 origin\n1 { y: 2, label: null }\nbia { age: 41 }\n3 4 a\n7 1 1\n5 [ 2, 1 ]\n?\n1 1\n2 4\ntea 3\ncake 5\n3\n7\n2 1\n1 [ 8, 9 ]\n[ 1, 2 ]\n"
	if got := runOK(t, "run", "--verify", "examples/destructuring.tsv"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRunKeyof(t *testing.T) {
	want := "emit greet 1\nemit add 2\nemit close 0\nclose\n[ 'greet', 'add', 'close' ]\na0 b3 c15\n"
	if got := runOK(t, "run", "examples/keyof.tsv"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRunHTTPApp(t *testing.T) {
	want := `hello 200 "hello ana maria"
bad percent 400 "Bad Request"
catch-all 200 "file a/b/c.txt"
static wins 200 "new item"
constraint 200 "item#42"
falls to param 200 "slug abc"
optional absent 200 "page first"
optional given 200 "page 7"
not found 404 "{\"error\":\"no route\",\"path\":\"/api/nothing\"}"
error 500 "{\"error\":\"kaput\"}"
http error 403 "{\"error\":\"Forbidden\"}"
group 200 "org acme"
group error 502 "org error: org kaput"
nested 200 "{\"org\":\"acme\",\"team\":\"core\",\"user\":\"ana\"}"
get 200 "list"
post 201 "{\"created\":\"x\"}"
put 200 "put 1"
patch 200 "patch 2"
delete 204 ""
query 200 "{\"q\":\"find me\"}"
405 405 PUT, DELETE, PATCH, OPTIONS
head 200 text/plain;charset=UTF-8 ""
options 204 GET, HEAD, POST, OPTIONS
cookies 200 seen abc ["a=1; Path=/; Max-Age=60; HttpOnly; SameSite=Lax","b=2; Path=/; HttpOnly; Secure; SameSite=None","old=; Path=/; Max-Age=0; Expires=Thu, 01 Jan 1970 00:00:00 GMT; HttpOnly; SameSite=Lax"]
cookie injection 500 "{\"error\":\"cookie value has an invalid character at 1; use encodeCookieValue() for arbitrary text\"}"
redirect 301 /api/hello/redirected
static 200 "static hello"
static missing 404 "{\"error\":\"no route\",\"path\":\"/api/assets/nope.txt\"}"
static post 405 GET, HEAD
onRequest GET /api/orgs/acme/boom | global in | org in | global out | onResponse 502
`
	got := runOK(t, "run", "--allow-net=127.0.0.1", "--allow-read=examples/http_app_assets", "examples/http_app.tsv")
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestEveryExampleRuns(t *testing.T) {
	// A new example in examples/ is covered automatically.
	entries, err := os.ReadDir("../examples")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".tsv") || e.Name() == "error.tsv" || strings.HasSuffix(e.Name(), ".test.tsv") { // error.tsv is a deliberately invalid sample; *.test.tsv belong to `tsv test`
			continue
		}
		found++
		name := "examples/" + e.Name()
		args := []string{"run", name}
		if e.Name() == "http.tsv" {
			args = []string{"run", "--allow-net=127.0.0.1", name} // its server listens on the loopback
		}
		if e.Name() == "os.tsv" {
			args = []string{"run", "--allow-sys", name} // reads the machine's facts
		}
		if e.Name() == "child_process.tsv" {
			args = []string{"run", "--allow-run", name} // starts echo, cat and sh
		}
		if e.Name() == "cluster.tsv" {
			args = []string{"run", "--allow-net=127.0.0.1", name} // workers share a loopback port
		}
		if e.Name() == "http_app.tsv" {
			args = []string{"run", "--allow-net=127.0.0.1", "--allow-read=examples/http_app_assets", name}
		}
		stdout, stderr, code := tsv(t, args...)
		if code != 0 {
			t.Errorf("%s exited %d\nstderr: %s", name, code, stderr)
		}
		if stdout == "" {
			t.Errorf("%s printed nothing", name)
		}
	}
	if found < 4 {
		t.Errorf("only %d examples found, expected at least 4", found)
	}
}

func TestRunErrors(t *testing.T) {
	want := `age 42
ValidationError on age: not an age: '-1'
ValidationError on age: not an age: 'abc'
try
finally
from try
finally wins
loop 0
cleanup 0
cleanup 1
loop 2
cleanup 2
cleanup 3
true index 3 is out of range for an array of length 3
RangeError after deep recursion
TypeError: Array.reduce: reduce of an empty array with no initial value
TypeError: no twenties
    at <anonymous> (errors.tsv:94)
    at <Array.map:(number) => number>
    at <module> (errors.tsv:92)
outer saw: deep down
RangeError: deep down
    at inner (errors.tsv:104)
    at outer (errors.tsv:108)
    at <module> (errors.tsv:115)
checked failed
tries 3
6 p 2
a 1
b 2
`
	if got := runOK(t, "run", "examples/errors.tsv"); got != want {
		t.Errorf("errors output:\n got %q\nwant %q", got, want)
	}
}

// TestUncaughtErrorStopsTheProgram: an uncaught Error prints like Node,
// `Uncaught Name: message` and its stack, after the output so far; an
// uncaught trap keeps the `runtime error:` format even when a finally ran
// on its way out.
func TestUncaughtErrorStopsTheProgram(t *testing.T) {
	src := filepath.Join(t.TempDir(), "uncaught.tsv")
	program := "class MyError extends Error {\n  constructor(m: string) { super(m); this.name = \"MyError\" }\n}\n" +
		"function f(): void {\n  throw new MyError(\"bad\")\n}\nconsole.log(\"before\")\nf()\n"
	if err := os.WriteFile(src, []byte(program), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := tsv(t, "run", src)
	if code != 1 || stdout != "before\n" {
		t.Fatalf("exit %d, stdout %q", code, stdout)
	}
	if want := "Uncaught MyError: bad\n    at f (uncaught.tsv:5)\n    at <module> (uncaught.tsv:8)\n"; stderr != want {
		t.Errorf("stderr:\n got %q\nwant %q", stderr, want)
	}

	program = "const xs = [1]\ntry {\n  console.log(xs[1])\n} finally {\n  console.log(\"cleanup\")\n}\n"
	if err := os.WriteFile(src, []byte(program), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code = tsv(t, "run", src)
	if code != 1 || stdout != "cleanup\n" {
		t.Fatalf("exit %d, stdout %q", code, stdout)
	}
	if want := "runtime error: index 1 is out of range for an array of length 1\n\tat <module> (uncaught.tsv:3)\n"; stderr != want {
		t.Errorf("stderr:\n got %q\nwant %q", stderr, want)
	}
}

func TestFmtCheckAndWrite(t *testing.T) {
	dir := t.TempDir()
	messy := filepath.Join(dir, "a.tsv")
	if err := os.WriteFile(messy, []byte("let x=1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, _, code := tsv(t, "fmt", "--check", messy)
	if code != 1 || strings.TrimSpace(stdout) != messy {
		t.Fatalf("--check: code %d, stdout %q", code, stdout)
	}
	if b, _ := os.ReadFile(messy); string(b) != "let x=1;\n" {
		t.Fatalf("--check rewrote the file: %q", b)
	}
	if _, _, code := tsv(t, "fmt", messy); code != 0 {
		t.Fatalf("fmt exited %d", code)
	}
	if b, _ := os.ReadFile(messy); string(b) != "let x = 1\n" {
		t.Fatalf("fmt wrote %q", b)
	}
	if stdout, _, code := tsv(t, "fmt", "--check", dir); code != 0 || stdout != "" {
		t.Fatalf("formatted tree: code %d, stdout %q", code, stdout)
	}
}

func TestFmtSyntaxError(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "bad.tsv")
	if err := os.WriteFile(bad, []byte("let x = )\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stderr, code := tsv(t, "fmt", bad)
	if code != 1 || !strings.Contains(stderr, "bad.tsv:1:9: expected an expression, found ')'") {
		t.Fatalf("code %d, stderr %q", code, stderr)
	}
}

func TestRunAsync(t *testing.T) {
	want := `a
fetch 1
c
Promise { <pending> }
sync end
microtask
timer
user1
fetch 1
fetch 2
[ 'user1', 'user2' ]
fetch 3
caught: user 3 does not exist
cleanup
[ 2, 4, 6 ]
fetch 1
fetch 3
[ { status: 'fulfilled', value: 'user1' }, { status: 'rejected', reason: [Error: user 3 does not exist] } ]
fast
`
	if got := runOK(t, "run", "examples/async.tsv"); got != want {
		t.Errorf("async output:\n got %q\nwant %q", got, want)
	}
}

func TestUnhandledRejectionExitsOne(t *testing.T) {
	src := filepath.Join(t.TempDir(), "r.tsv")
	prog := "async function bad(): Promise<void> { throw new Error(\"boom\") }\nsetTimeout(() => { bad() }, 1)\n"
	if err := os.WriteFile(src, []byte(prog), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stderr, code := tsv(t, "run", src)
	if code != 1 || !strings.Contains(stderr, "Uncaught Error: boom") || !strings.Contains(stderr, "at bad (r.tsv:1)") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

func TestDeadlockExitsOne(t *testing.T) {
	src := filepath.Join(t.TempDir(), "d.tsv")
	prog := "const p = new Promise<number>((resolve, reject) => { })\nconsole.log(await p)\n"
	if err := os.WriteFile(src, []byte(prog), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stderr, code := tsv(t, "run", src)
	if code != 1 || !strings.Contains(stderr, "deadlock: every fiber is blocked") || !strings.Contains(stderr, "fiber #1 (entry) awaiting a promise created at <module> (d.tsv:1)") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

// Stage 14: the larger examples, with exact output.

func TestRunInterpreterExample(t *testing.T) {
	want := `1 + 2 * 3  =>  7
(1 + 2) * 3  =>  9
let x = 10 % 4  =>  ok
fn sq(n) = n * n  =>  ok
fn hyp(a, b) = sq(a) + sq(b)  =>  ok
hyp(3, 4) - x  =>  23
-sq(3) / 4  =>  -2.25
fn loop(n) = loop(n + 1)  =>  ok
loop(0)  =>  error at col 14: call stack too deep
10 / (x - 2)  =>  error at col 4: division by zero
y + 1  =>  error at col 1: undefined variable 'y'
sq(1, 2)  =>  error at col 1: sq expects 1 argument(s), got 2
3 $ 4  =>  error at col 3: unexpected character '$'
let = 5  =>  error at col 5: expected a name
(1 + 2  =>  error at col 7: expected ')'
`
	if got := runOK(t, "run", "examples/interpreter/main.tsv"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRunInventoryExample(t *testing.T) {
	want := `loaded 3 [ 'food', 'tool', 'toy' ]
order 1: 36.50
order 2 failed on T1: only 2 of robot left, wanted 3
order 3 failed on Z9: unknown item Z9
order 4: 97.25
hammer (H1): 0 left
fresh apple (A1): 90 left
robot (T1): 0 left
Z9: missing
{"sku":"T1","name":"robot","price":30,"stock":0,"category":"toy"}
TypeError: $[0].price: expected number, found string
TypeError: $[0].stock: missing field
`
	if got := runOK(t, "run", "examples/inventory.tsv"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRunJobsExample(t *testing.T) {
	want := `batch 1: limit 2, 2 retries
  job 1 attempt 1 starts
  job 2 attempt 1 starts
  job 2 flaked, retrying
  job 2 attempt 2 starts
  job 2 flaked, retrying
  job 3 attempt 1 starts
  job 2 attempt 3 starts
  job 4 attempt 1 starts
  job 5 attempt 1 starts
  job 4 flaked, retrying
  job 4 attempt 2 starts
  job 5 flaked, retrying
  job 4 flaked, retrying
  job 5 attempt 2 starts
  job 4 attempt 3 starts
job 1 done after 1 attempt(s)
job 3 done after 1 attempt(s)
job 2 done after 3 attempt(s)
Error: job 4 flaked
job 5 done after 2 attempt(s)
batch 2: cancelled after 25ms
  job 10 attempt 1 starts
  job 11 attempt 1 starts
job 10 done after 1 attempt(s)
job 11 done after 1 attempt(s)
Cancelled: job 12 cancelled
Cancelled: job 13 cancelled
race and timeout
fast
timed out after 20ms
`
	// The output is the order of the timers, so it runs on the virtual clock.
	if got := runOK(t, "run", "--virtual-clock", "examples/jobs.tsv"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRunDecoratorsExample(t *testing.T) {
	want := strings.Join([]string{
		"registering route list",
		"registering route show",
		"registering controller UserController",
		"module code starts",
		"GET /users/ -> list",
		"GET /users/:id -> show",
		"Repo class Repo",
		"Logger interface -",
		"Array<string> | null array -",
	}, "\n") + "\n"
	if got := runOK(t, "run", "examples/decorators.tsv"); got != want {
		t.Errorf("decorators output:\n got %q\nwant %q", got, want)
	}
	out := filepath.Join(t.TempDir(), "d.tsvc")
	runOK(t, "build", "examples/decorators.tsv", "-o", out)
	if got := runOK(t, "run", out); got != want {
		t.Errorf("decorators from bytecode:\n got %q\nwant %q", got, want)
	}
	if dis := runOK(t, "disasm", out); !strings.Contains(dis, "@get on method list") || !strings.Contains(dis, "constructor(repo: Repo, logger: Logger, tags: Array<string> | null)") {
		t.Errorf("disasm lacks the metadata table:\n%s", dis)
	}
}

func TestADecoratorThatThrowsNamesItsSite(t *testing.T) {
	src := filepath.Join(t.TempDir(), "boom.tsv")
	program := "import { ClassDecorator } from \"tsv:decorators\"\nfunction boom(ctx: ClassDecorator): void { throw new Error(\"no\") }\nconsole.log(\"start\")\n@boom\nclass A {}\n"
	if err := os.WriteFile(src, []byte(program), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := tsv(t, "run", src)
	if code != 1 || stdout != "start\n" || !strings.Contains(stderr, "Uncaught Error: decorator @boom on A (boom.tsv:4:1) threw Error: no") ||
		!strings.Contains(stderr, "at <module> (boom.tsv:4)") {
		t.Errorf("exit %d stdout %q stderr %q", code, stdout, stderr)
	}
}

func TestRunFeatures(t *testing.T) {
	want := `{ ok: true, value: 3 } { ok: false, error: 'not a number: z' }
12 9 10
one
ok 9
1 2 + 3 -4
{ $tag: 'Expr.Add', l: 1, r: 2 }
big 15
32
HELLO!
Hello, Ann. Hi, Bob. Hello, Cy! Yo, Di.
[1,2]
[tag]
(4, 6) (8, 12) true false
3 [ 2, 3 ] 0 h
`
	if got := runOK(t, "run", "examples/features.tsv"); got != want {
		t.Errorf("features output:\n got %q\nwant %q", got, want)
	}
}

func TestRunExtensionsAreScopedByImport(t *testing.T) {
	if got, want := runOK(t, "run", "examples/extensions/main.tsv"), "HELLO!\nplain: X\n"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
	dir := t.TempDir()
	write := func(name, src string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.tsv", "export extension string { shout(): string { return this + \"!\" } }\n")
	write("b.tsv", "export extension string { shout(): string { return this + \"?\" } }\n")
	write("none.tsv", "console.log(\"x\".shout())\n")
	write("both.tsv", "import \"./a.tsv\"\nimport \"./b.tsv\"\nconsole.log(\"x\".shout())\n")
	for file, want := range map[string]string{
		"none.tsv": "none.tsv:1:17: property 'shout' does not exist on type string",
		"both.tsv": "both.tsv:2:1: extension method \"shout\" of string is provided by both a.tsv and b.tsv; import only one of them",
	} {
		_, stderr, code := tsv(t, "run", filepath.Join(dir, file))
		if code == 0 || !strings.Contains(stderr, want) {
			t.Errorf("%s: exit %d, stderr %q, want %q", file, code, stderr, want)
		}
	}
}

func TestStage20Review(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"readonly interface with a method", `interface I { x: number; m(): number }
const r: Readonly<I> = { x: 1, m: (): number => 2 }
const i: I = { x: 5, m: (): number => 7 }
const q: Readonly<I> = i
console.log(r.m(), q.m(), q.x)
`, "2 7 5\n"},
		{"named arguments run in source order", `function p(s: string): string { console.log(s); return s }
function f(a: string, b: string): string { return a + b }
class K { constructor(public a: string, public b: string) {} m(x: string, y: string): string { return x + y } }
console.log(f(b: p("b"), a: p("a")))
const k = new K(b: p("B"), a: p("A"))
console.log(k.a, k.b, k.m(y: p("Y"), x: p("X")))
`, "b\na\nab\nB\nA\nY\nX\nA B XY\n"},
		{"a variant pattern names its enum", `enum Http { Ok(c: number), Err(m: string) }
enum Db { Ok(c: number), Err(m: string) }
function f(v: Http | Db): number { return match (v) { when Http.Ok(c): c; default: -1 } }
console.log(f(Db.Ok(5)), f(Http.Ok(7)), Db.Ok(1))
`, "-1 7 { $tag: 'Db.Ok', c: 1 }\n"},
	}
	for _, c := range cases {
		if got, stderr, _ := runSrc(t, c.src); got != c.want {
			t.Errorf("%s: got %q want %q (stderr %q)", c.name, got, c.want, stderr)
		}
	}
}

// Stage 21: generators, channels, a task group with cancellation and defer,
// on the virtual clock, from source and from a built image.
func TestRunConcurrencyExample(t *testing.T) {
	want := strings.Join([]string{
		"fib closed",
		"fib: 0 1 1 2 3 5 8 13",
		"squares: 1 4 9 16 25",
		"quick done",
		"quick finished",
		"broken finished",
		"slow finished",
		"group failed: broken failed",
		"select got job-1",
		"select timed out",
	}, "\n") + "\n"
	if got := runOK(t, "run", "--virtual-clock", "examples/concurrency.tsv"); got != want {
		t.Errorf("concurrency output:\n got %q\nwant %q", got, want)
	}
	out := filepath.Join(t.TempDir(), "c.tsvc")
	runOK(t, "build", "examples/concurrency.tsv", "-o", out)
	if got := runOK(t, "run", "--virtual-clock", out); got != want {
		t.Errorf("concurrency from bytecode:\n got %q\nwant %q", got, want)
	}
	if dis := runOK(t, "disasm", out); !strings.Contains(dis, "GEN_YIELD") || !strings.Contains(dis, "GEN_RESUME") || !strings.Contains(dis, "finally") {
		t.Errorf("disasm lacks the generator opcodes or the finally handlers")
	}
}

func TestBuildReleaseDropsDebugInfo(t *testing.T) {
	dir := t.TempDir()
	dbg, rel := filepath.Join(dir, "d.tsvc"), filepath.Join(dir, "r.tsvc")
	runOK(t, "build", "--debug", "examples/fib.tsv", "-o", dbg)
	runOK(t, "build", "--release", "examples/fib.tsv", "-o", rel)
	a, _ := os.ReadFile(dbg)
	b, _ := os.ReadFile(rel)
	if len(b) >= len(a) {
		t.Errorf("release image %d bytes, debug %d", len(b), len(a))
	}
	if d := runOK(t, "disasm", rel); strings.Contains(d, "  local ") || strings.Contains(d, "line 2:") {
		t.Errorf("release disassembly shows debug info:\n%s", d)
	}
	if !strings.Contains(runOK(t, "disasm", dbg), "  local n: number") {
		t.Error("debug disassembly lacks the locals table")
	}
	if runOK(t, "run", dbg) != runOK(t, "run", rel) {
		t.Error("release and debug images print different output")
	}
}

func TestDebugCommandOverStdio(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "p.tsv")
	if err := os.WriteFile(src, []byte("const x = 40\nconsole.log(x + 2)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	frame := func(s string) string { return fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(s), s) }
	in := frame(`{"seq":1,"type":"request","command":"initialize"}`) +
		frame(`{"seq":2,"type":"request","command":"launch","arguments":{"program":"`+src+`"}}`) +
		frame(`{"seq":3,"type":"request","command":"configurationDone"}`)
	cmd := exec.Command(tsvBinary, "debug")
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	io.WriteString(stdin, in)
	// Closing stdin is a disconnect, so keep it open until the program ended.
	var got strings.Builder
	buf := make([]byte, 4096)
	for !strings.Contains(got.String(), `"event":"terminated"`) {
		n, err := stdout.Read(buf)
		got.Write(buf[:n])
		if err != nil {
			break
		}
	}
	stdin.Close()
	cmd.Wait()
	out := []byte(got.String())
	for _, want := range []string{`"event":"initialized"`, `"output":"42\n"`, `"event":"exited"`, `"exitCode":0`, `"event":"terminated"`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("DAP output lacks %s:\n%s", want, out)
		}
	}
}

func TestAccessorsExample(t *testing.T) {
	want := strings.Join([]string{
		"square 9",
		"make",
		"231 3",
		"6",
		"ab",
		`{"celsius":110.55555555555556,"reads":3}`,
	}, "\n") + "\n"
	if got := runOK(t, "run", "examples/accessors.tsv"); got != want {
		t.Errorf("accessors output:\n got %q\nwant %q", got, want)
	}
}

func TestRunEvents(t *testing.T) {
	want := `welcome ana
first join: ana
welcome bo
true true
false 0
[ 'message' ]
handled one
thrown two
dee: hello
once() got dee hello
once() rejected: boom
beforeExit 0 0
more work
beforeExit 0 1
more work
beforeExit 0 2
exit 0
`
	if got := runOK(t, "run", "examples/events.tsv"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRunOnEvent(t *testing.T) {
	want := `audit: ana
mail: welcome ana #1
mail: first user was ana
true
audit: bo
mail: welcome bo #2
true
2
plain: stop
false
0 false
`
	if got := runOK(t, "run", "examples/onevent.tsv"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestVersion(t *testing.T) {
	out := runOK(t, "--version")
	if !regexp.MustCompile(`^tsv \S+ \(commit \S+, built .+, go\S+ \w+/\w+\)\n$`).MatchString(out) {
		t.Fatalf("tsv --version printed %q", out)
	}
}

func TestPromiseCatchUnionRuns(t *testing.T) {
	src := filepath.Join(t.TempDir(), "c.tsv")
	prog := `Promise.resolve(1).then((v: number): string => "v=" + String(v)).catch((e) => console.log(e.message))
const r = await Promise.reject<number>(new Error("boom")).then((v: number): string => "v=" + String(v)).catch((e): string => { console.log(e.message); return "falhou" })
console.log(r)
const u: number = await Promise.reject<number>(new Error("x")).catch((e) => 0)
const w = await Promise.resolve("a").catch((e) => { })
console.log(u, w)
`
	if err := os.WriteFile(src, []byte(prog), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, want := runOK(t, "run", "--verify", src), "boom\nfalhou\n0 a\n"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

// Stage 43: `using` disposes last-in first-out on every way out and chains
// SuppressedError; the program also passes the verifier.
func TestUsingOrder(t *testing.T) {
	src := "class R {\n constructor(public n: string, public bad: boolean = false) {}\n" +
		" dispose(): void { console.log(\"d\", this.n); if (this.bad) { throw new Error(\"bad \" + this.n) } }\n}\n" +
		"function f(k: number): number {\n using a = new R(\"a\")\n using b = new R(\"b\")\n if (k === 1) { return 1 }\n if (k === 2) { throw new Error(\"x\") }\n return 0\n}\n" +
		"function g(): void {\n using a = new R(\"ga\", true)\n using b = new R(\"gb\", true)\n throw new Error(\"body\")\n}\n" +
		"console.log(f(0)); console.log(f(1))\ntry { f(2) } catch (e) { console.log(e.message) }\n" +
		"try { g() } catch (e) { if (e instanceof SuppressedError) { const i = e.suppressed; if (i instanceof SuppressedError) { console.log(e.name, e.error.message, i.error.message, i.suppressed.message) } } }\n"
	want := "d b\nd a\n0\nd b\nd a\n1\nd b\nd a\nx\nd gb\nd ga\nSuppressedError bad ga bad gb body\n"
	out, errs, code := runSrc(t, src, "--verify")
	if code != 0 || out != want {
		t.Errorf("code %d\n got %q\nwant %q\nstderr %s", code, out, want, errs)
	}
}
