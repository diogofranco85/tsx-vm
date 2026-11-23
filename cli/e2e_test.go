// Package main_test runs the CLI end to end: it builds the toolchain binary
// once, then drives it the way a user would.
package main_test

import (
	"os"
	"os/exec"
	"path/filepath"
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
	want := strings.Join([]string{
		"1", "2", "Fizz", "4", "Buzz", "Fizz", "7", "8", "Fizz", "Buzz",
		"11", "Fizz", "13", "14", "FizzBuzz", "16", "17", "Fizz", "19", "Buzz",
	}, "\n") + "\n"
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
		"at show (line 4)",
		"at <module> (line 1)",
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
		"TSX-VM bytecode v3  entry=<module>  globals=0",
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
	if runOK(t, "disasm", "examples/fib.tsv") != runOK(t, "disasm", out) {
		t.Error("disassembling the source and the bytecode gave different output")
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
	if !strings.Contains(stderr, "at down (line 2)") {
		t.Errorf("trace is missing the faulting frame: %q", stderr)
	}
	if !strings.Contains(stderr, "at main (line 7)") {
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

func TestEveryExampleRuns(t *testing.T) {
	// A new example in examples/ is covered automatically.
	entries, err := os.ReadDir("../examples")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".tsv") {
			continue
		}
		found++
		name := "examples/" + e.Name()
		stdout, stderr, code := tsv(t, "run", name)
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
