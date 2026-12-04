package main_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRunCryptoExample(t *testing.T) {
	want := strings.Join([]string{
		"<Buffer 54 53 58 2d 56 4d> 5453582d564d VFNYLVZN",
		"eb742b9853a38e24eca4e5a658df4f9dd99648f7247d1893ef0f7d3c20c66a8f",
		"9dd0afcb63a43aa1",
		"VFNYLVZN TSX-VM é€",
		"example.com:8443 /api/v1/items [ 'a b' ] https://user@example.com:8443/api/v1/items?sort=asc&tag=a+b&page=2#top",
		"8080 hello tsx vm",
		`{"level":30,"time":1700000000000,"msg":"starting","port":"8080"}`,
		"true 97",
		"true false",
		"36 8",
	}, "\n") + "\n"
	got := runOK(t, "run", "examples/crypto.tsv")
	i := strings.LastIndex(strings.TrimSuffix(got, "\n"), "\n") + 1
	uuid := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}\n$`)
	if got[:i] != want || !uuid.MatchString(got[i:]) {
		t.Errorf("crypto output:\n got %q\nwant %q + a UUID v4", got, want)
	}
}

func TestEnvFileFlag(t *testing.T) {
	dir := project(t, map[string]string{
		"a.env": "X=a\nONLY_A=1\nY=$X-y\n",
		"b.env": "X=b\n",
		"m.tsv": `console.log(process.env.get("X"), process.env.get("ONLY_A"), process.env.get("Y"), process.env.get("TSV_FROM_PROCESS"))` + "\n",
	})
	run := func(env []string, args ...string) (string, string, int) {
		cmd := exec.Command(tsvBinary, args...)
		cmd.Env = append(os.Environ(), env...)
		var out, errb strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &errb
		err := cmd.Run()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
		return out.String(), errb.String(), code
	}
	a, b, m := filepath.Join(dir, "a.env"), filepath.Join(dir, "b.env"), filepath.Join(dir, "m.tsv")
	// The last file wins among files; the process environment wins over both.
	out, errs, code := run([]string{"TSV_FROM_PROCESS=proc"}, "run", "--allow-env", "--env-file="+a, "--env-file="+b, m)
	if code != 0 || out != "b 1 b-y proc\n" {
		t.Errorf("files: exit %d out %q err %q", code, out, errs)
	}
	out, _, _ = run([]string{"X=process"}, "run", "--allow-env", "--env-file="+a, m)
	if out != "process 1 process-y null\n" {
		t.Errorf("process env must win: %q", out)
	}
	// Reading the variables still needs --allow-env.
	out, errs, code = run(nil, "run", "--env-file="+a, m)
	if code == 0 || !strings.Contains(errs, "env access to \"X\" denied; run with --allow-env=X") {
		t.Errorf("without --allow-env: exit %d out %q err %q", code, out, errs)
	}
	if _, errs, code = run(nil, "run", "--env-file="+filepath.Join(dir, "none.env"), m); code == 0 || !strings.Contains(errs, "--env-file:") {
		t.Errorf("a missing env file must fail: exit %d err %q", code, errs)
	}
}

func TestFsReadsBuffersAndStringsEndToEnd(t *testing.T) {
	dir := project(t, map[string]string{"data.bin": "hi!"})
	src := `import { readFileSync, writeFileSync } from "tsv:fs"
const raw = readFileSync("` + dir + `/data.bin")
console.log(raw, readFileSync("` + dir + `/data.bin", "utf8"))
writeFileSync("` + dir + `/out.bin", new Uint8Array([104, 105]))
console.log(readFileSync("` + dir + `/out.bin", "utf8"))
`
	file := filepath.Join(dir, "m.tsv")
	os.WriteFile(file, []byte(src), 0o644)
	out := runOK(t, "run", "--allow-read="+dir, "--allow-write="+dir, file)
	if out != "<Buffer 68 69 21> hi!\nhi\n" {
		t.Errorf("got %q", out)
	}
}

// One end-to-end signal test: a real SIGTERM to a child `tsv run`. The unit
// tests inject signals with Machine.Signal; this one proves the OS wiring.
func TestSigtermReachesAHandler(t *testing.T) {
	// Like Node, a signal handler does not keep the process alive by itself:
	// the interval stands for the server socket that would.
	dir := project(t, map[string]string{"m.tsv": `
const keepAlive = setInterval(() => { }, 1000)
process.on("SIGTERM", () => {
  console.log("got SIGTERM")
  clearInterval(keepAlive)
})
console.log("ready")
`})
	cmd := exec.Command(tsvBinary, "run", filepath.Join(dir, "m.tsv"))
	var out strings.Builder
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Output is buffered until exit, so there is no line to wait for; give the
	// program time to register its handler.
	time.Sleep(500 * time.Millisecond)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("exit: %v", err)
		}
	case <-time.After(10 * time.Second):
		cmd.Process.Kill()
		t.Fatal("the process did not stop after SIGTERM")
	}
	if out.String() != "ready\ngot SIGTERM\n" {
		t.Errorf("output %q", out.String())
	}
}

// A program must not reach the library's $any-typed entry points: the host
// would panic on a value that is not a *Bytes.
func TestProgramsCannotCallOpaqueEntryPoints(t *testing.T) {
	for name, src := range map[string]string{
		"adopt":  "const u = new Uint8Array(3); u.adopt(5)\n",
		"wrap":   "Buffer.wrap(7)\n",
		"handle": "class X extends Uint8Array { constructor() { super(2) } poke(): void { this.h = \"x\" } }\nnew X().poke()\n",
	} {
		dir := project(t, map[string]string{"m.tsv": src})
		_, errs, code := tsv(t, "run", filepath.Join(dir, "m.tsv"))
		if code != 1 || !strings.Contains(errs, "m.tsv:") || strings.Contains(errs, "goroutine") {
			t.Errorf("%s: exit %d err %q", name, code, errs)
		}
	}
}

func TestEnvFileNeedsEqualsForm(t *testing.T) {
	_, errs, code := tsv(t, "run", "--env-file", "x.env", "x.tsv")
	if code == 0 || !strings.Contains(errs, "--env-file needs a file: --env-file=<file>") {
		t.Errorf("exit %d err %q", code, errs)
	}
}

// The memory limit is checked before the big allocations of concat and
// toString, so the program gets a RangeError instead of a 5x overshoot.
func TestBytesBuildersHonourMaxMemory(t *testing.T) {
	dir := project(t, map[string]string{"m.tsv": `const a = Buffer.alloc(20000000)
try { Buffer.concat([a, a, a, a, a]) } catch (e) { console.log(e.name) }
try { a.toString("hex") } catch (e) { console.log(e.name) }
`})
	out, errs, code := tsv(t, "run", "--max-memory", "67108864", filepath.Join(dir, "m.tsv"))
	if code != 0 || out != "RangeError\nRangeError\n" {
		t.Errorf("exit %d out %q err %q", code, out, errs)
	}
}

// TestLibraryInternalEntryPointsAreNamed: calling a library-internal entry
// point from a program is a compile error that says what the slot is.
func TestLibraryInternalEntryPointsAreNamed(t *testing.T) {
	dir := project(t, map[string]string{"t.tsv": "const u = new Uint8Array(3)\nu.adopt(5)\n"})
	_, stderr, code := tsv(t, "run", filepath.Join(dir, "t.tsv"))
	want := `t.tsv:2:9: argument 1 of "adopt" expects a library-internal value, found number`
	if code == 0 || strings.TrimSpace(stderr) != want {
		t.Errorf("exit %d\n got %q\nwant %q", code, strings.TrimSpace(stderr), want)
	}
}
