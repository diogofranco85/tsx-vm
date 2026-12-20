package main_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// project writes files into a fresh directory and returns it.
func runnerProject(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, src := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// tsvTest runs `tsv test` in dir with a short wall-clock backstop.
func tsvTest(t *testing.T, dir string, args ...string) (stdout string, code int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, tsvBinary, append([]string{"test"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TSV_TEST_BACKSTOP=1s", "NO_COLOR=1")
	var out strings.Builder
	cmd.Stdout = &out
	err := cmd.Run()
	if exit, ok := err.(*exec.ExitError); ok {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return out.String(), code
}

func mustContain(t *testing.T, got string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(got, p) {
			t.Errorf("output lacks %q:\n%s", p, got)
		}
	}
}

const head = "import { test, describe, expect, beforeEach, afterEach, beforeAll, afterAll } from \"tsv:test\"\n"

func TestRunnerPassingExitsZero(t *testing.T) {
	dir := runnerProject(t, map[string]string{"a.test.tsv": head + `test("ok", () => { expect(1 + 1).toBe(2) })` + "\n"})
	out, code := tsvTest(t, dir)
	mustContain(t, out, "✓ ok", "Files 1 | Tests 1 passed, 0 failed, 0 skipped")
	if code != 0 {
		t.Errorf("exit %d", code)
	}
}

func TestRunnerFailureShowsDiffLocationAndExitsOne(t *testing.T) {
	dir := runnerProject(t, map[string]string{"a.test.tsv": head + "test(\"bad\", () => {\n  expect({ a: 1, b: [1, 2] }).toEqual({ a: 1, b: [1, 3] })\n})\ntest(\"good\", () => { expect(1).toBe(1) })\n"})
	out, code := tsvTest(t, dir)
	mustContain(t, out, "✗ bad", "✓ good", "- Expected  + Received", "-     3,", "+     2,", "a.test.tsv:3:3", "1 passed, 1 failed")
	if code != 1 {
		t.Errorf("exit %d", code)
	}
}

func TestRunnerTypeErrorsAreCompileErrors(t *testing.T) {
	dir := runnerProject(t, map[string]string{
		"a.test.tsv": head + `test("x", () => { expect(1).toBe("a") })` + "\n",
		"b.test.tsv": head + `test("y", () => { expect(1).toThrow() })` + "\n",
	})
	out, code := tsvTest(t, dir)
	mustContain(t, out, `a.test.tsv:2:`, `expects number, found string`, `b.test.tsv:2:`, "does not satisfy the constraint", "2 file(s) with errors")
	if code != 1 {
		t.Errorf("exit %d", code)
	}
}

func TestRunnerTimeoutHangRejectionAndLoop(t *testing.T) {
	dir := runnerProject(t, map[string]string{"a.test.tsv": head + `
test("slow", async () => { await new Promise<void>((res, rej) => { setTimeout(() => { res() }, 99999) }) })
test("custom", async () => { await new Promise<void>((res, rej) => { setTimeout(() => { res() }, 50) }) }, { timeout: 10 })
test("hang", async () => { await new Promise<void>((res, rej) => {}) })
test("reject", async () => { Promise.reject(new Error("nobody")) })
test("loop", () => { while (true) {} })
test("after", () => { expect(1).toBe(1) })
`})
	out, code := tsvTest(t, dir)
	mustContain(t, out, "✗ slow", "✗ custom", "timed out after 5000 ms", "timed out after 10 ms", "✗ hang", "✗ reject", "nobody", "✗ loop", "wall-clock backstop", "✓ after", "1 passed, 5 failed")
	if code != 1 {
		t.Errorf("exit %d", code)
	}
}

func TestRunnerOnlySkipTodoAndFilter(t *testing.T) {
	src := head + `
test("a", () => {})
test.only("b", () => {})
test.skip("c", () => {})
test.todo("d")
describe("g", () => { test("e", () => {}) })
`
	dir := runnerProject(t, map[string]string{"a.test.tsv": src})
	out, _ := tsvTest(t, dir)
	mustContain(t, out, "○ a (skipped)", "✓ b", "○ c (skipped)", "✎ d (todo)", "○ g > e (skipped)", "1 passed, 0 failed, 4 skipped")
	nonly := runnerProject(t, map[string]string{"a.test.tsv": head + "test(\"a\", () => {})\ndescribe(\"g\", () => { test(\"e\", () => {}) })\n"})
	out, _ = tsvTest(t, nonly, "-t", "g >")
	mustContain(t, out, "✓ g > e", "Tests 1 passed")
	if strings.Contains(out, "✓ a") {
		t.Errorf("the filter let a run:\n%s", out)
	}
	out, code := tsvTest(t, dir, "--only")
	mustContain(t, out, "✓ b")
	if code != 0 {
		t.Errorf("exit %d", code)
	}
	plain := runnerProject(t, map[string]string{"a.test.tsv": head + `test("a", () => {})` + "\n"})
	if _, code := tsvTest(t, plain, "--only"); code != 1 {
		t.Errorf("--only with no .only: exit %d, want 1", code)
	}
}

func TestRunnerHooksOrder(t *testing.T) {
	dir := runnerProject(t, map[string]string{"a.test.tsv": head + `
const log: string[] = []
beforeAll(() => { log.push("beforeAll") })
afterAll(() => { console.log(log.join(",")) })
beforeEach(() => { log.push("be") })
afterEach(() => { log.push("ae") })
describe("inner", () => {
  beforeEach(async () => { log.push("ibe") })
  afterEach(() => { log.push("iae") })
  test("t", () => { log.push("t") })
})
test("u", () => { log.push("u") })
`})
	out, code := tsvTest(t, dir)
	mustContain(t, out, "beforeAll,be,ibe,t,iae,ae,be,u,ae")
	if code != 0 {
		t.Errorf("exit %d\n%s", code, out)
	}
}

func TestRunnerDoctests(t *testing.T) {
	dir := runnerProject(t, map[string]string{
		"lib.tsv": "/**\n * ```tsv\n * import { dbl } from \"./lib.tsv\"\n * dbl(2)\n * //=> 4\n * ```\n */\nexport function dbl(n: number): number { return n * 2 }\n" +
			"/**\n * ```tsv\n * import { dbl } from \"./lib.tsv\"\n * dbl(1)\n * //=> 3\n * ```\n */\nexport function bad(): void {}\n",
	})
	out, code := tsvTest(t, dir)
	mustContain(t, out, "lib.tsv:2 doctest", "lib.tsv:10 doctest", "expected 3, got 2")
	if code != 1 {
		t.Errorf("exit %d", code)
	}
	out, code = tsvTest(t, dir, "--no-doctests")
	if code != 1 || !strings.Contains(out, "") {
		t.Errorf("--no-doctests with nothing else must exit 1, got %d", code)
	}
	if _, code := tsvTest(t, dir, "--no-doctests", "--pass-with-no-tests"); code != 0 {
		t.Errorf("--pass-with-no-tests: exit %d", code)
	}
}

func TestRunnerDIIsolationAndTestClient(t *testing.T) {
	dir := runnerProject(t, map[string]string{"a.test.tsv": head + `
import { container } from "tsv:di"
import { testContainer } from "tsv:test/di"
import { testClient } from "tsv:test/http"
import { Response } from "tsv:http"
interface Clock { now(): number }
class Fake implements Clock { now(): number { return 99 } }
test("override", () => {
  container.override<Clock>("clock", { useValue: new Fake() })
  expect(container.resolve<Clock>("clock").now()).toBe(99)
})
test("undone", () => { expect(container.isRegistered<Clock>("clock")).toBe(false) })
test("child", () => { expect(testContainer().isRegistered<Clock>("clock")).toBe(false) })
test("client", async () => {
  const res = await testClient((req) => Response.json({ path: new URL(req.url).pathname })).get("/x")
  expect(res.status).toBe(200)
  expect(await res.text()).toBe("{\"path\":\"/x\"}")
})
`})
	out, code := tsvTest(t, dir)
	mustContain(t, out, "4 passed, 0 failed")
	if code != 0 {
		t.Errorf("exit %d\n%s", code, out)
	}
}

func TestRunnerNoTestsAndMissingFile(t *testing.T) {
	dir := runnerProject(t, map[string]string{"x.txt": ""})
	if _, code := tsvTest(t, dir); code != 1 {
		t.Errorf("no tests: exit %d, want 1", code)
	}
	if _, code := tsvTest(t, dir, "--pass-with-no-tests"); code != 0 {
		t.Errorf("--pass-with-no-tests: exit %d, want 0", code)
	}
}

func TestRunnerPermissionsDeniedByDefault(t *testing.T) {
	dir := runnerProject(t, map[string]string{"a.test.tsv": head + "import { readFileSync } from \"tsv:fs\"\n" +
		`test("read", () => { readFileSync("a.test.tsv", "utf8") })` + "\n"})
	out, code := tsvTest(t, dir)
	mustContain(t, out, "✗ read")
	if code != 1 {
		t.Errorf("exit %d", code)
	}
	if out, code := tsvTest(t, dir, "--allow-read"); code != 0 {
		t.Errorf("--allow-read: exit %d\n%s", code, out)
	}
}

func TestRunnerJSONReporter(t *testing.T) {
	dir := runnerProject(t, map[string]string{"a.test.tsv": head + `test("ok", () => {})` + "\n" + `test("no", () => { expect(1).toBe(2) })` + "\n"})
	out, code := tsvTest(t, dir, "--reporter=json")
	var doc struct {
		Files []struct {
			Tests []struct{ Name, State string }
		}
		Summary map[string]int
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if doc.Summary["passed"] != 1 || doc.Summary["failed"] != 1 || len(doc.Files[0].Tests) != 2 || code != 1 {
		t.Errorf("unexpected: %+v exit %d", doc, code)
	}
}

func TestExamplesTesting(t *testing.T) {
	out, errOut, code := tsv(t, "test", "examples/testing", "examples/interpreter")
	if code != 0 {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	if !strings.Contains(out, "doctest") || !strings.Contains(out, "interpreter > precedence") {
		t.Errorf("unexpected report:\n%s", out)
	}
}

// The project-API example (docs/guides/project-structure.mdx): manifest,
// aliases, autoImport and DI, with its own tests.
func TestExampleProjectAPI(t *testing.T) {
	out, code := tsvTest(t, "../examples/project-api")
	if code != 0 || !strings.Contains(out, "API de usuários > cria, lê e lista") {
		t.Fatalf("exit %d\n%s", code, out)
	}
}

// An explicit type argument cannot loosen a matcher's bound: it is tied to
// the receiver's type.
func TestRunnerExplicitMatcherTypeArgumentsAreErrors(t *testing.T) {
	for _, body := range []string{
		`expect(1).toThrow<() => void>()`,
		`expect(1).rejects.toThrow<Promise<null>>()`,
		`expect(1).toThrowError<Error, () => void>()`,
		`expect(1).toMatch<string>("x")`,
		`expect("a").toBeCloseTo<number>(1)`,
		`expect(1).toHaveLength<string>(1)`,
		`expect(1).resolves.toBe<Promise<number>>(1)`,
		`expect("a").toBeGreaterThan<number>("b")`,
		`expect(1).toBeTruthy<boolean>()`,
		`expect(5).toContain<string>("x")`,
		`const f = (s: string | null): void => { expect(s).toMatch<string>("a") }`,
		`expect(5).toContain("x")`,
	} {
		dir := runnerProject(t, map[string]string{"a.test.tsv": head + `test("t", () => { ` + body + ` })` + "\n"})
		out, code := tsvTest(t, dir)
		if code != 1 || !strings.Contains(out, "1 file(s) with errors") {
			t.Errorf("%s: want a compile error, got code %d:\n%s", body, code, out)
		}
	}
	ok := runnerProject(t, map[string]string{"a.test.tsv": head + `test("t", () => { expect("a").toMatch<string>("a"); expect([1]).toContain(1) })` + "\n"})
	if out, code := tsvTest(t, ok); code != 0 {
		t.Errorf("repeating the receiver type must work:\n%s", out)
	}
}

// A test that loops on microtasks is stopped by the backstop too.
func TestRunnerMicrotaskLoopHitsBackstop(t *testing.T) {
	dir := runnerProject(t, map[string]string{"a.test.tsv": head + `
test("loop async", async () => { while (true) { await Promise.resolve(null) } })
test("after", () => { expect(1).toBe(1) })
`})
	out, code := tsvTest(t, dir)
	mustContain(t, out, "✗ loop async", "wall-clock backstop", "✓ after")
	if code != 1 {
		t.Errorf("exit %d", code)
	}
}

func TestRunnerFailingHooksFailTheTests(t *testing.T) {
	dir := runnerProject(t, map[string]string{"a.test.tsv": head + `
describe("outer", () => {
  beforeAll(() => { throw new Error("setup broke") })
  describe("inner", () => { test("t1", () => {}) })
  test("t2", () => {})
})
describe("be", () => {
  beforeEach(() => { throw new Error("be broke") })
  test("t3", () => {})
})
describe("ae", () => {
  afterEach(() => { throw new Error("ae broke") })
  test("t4", () => {})
})
`})
	out, code := tsvTest(t, dir)
	mustContain(t, out, "✗ outer > inner > t1", "✗ outer > t2", "✗ be > t3", "✗ ae > t4",
		"setup broke", "be broke", "ae broke", "(beforeAll): Error: setup broke", "0 passed, 4 failed")
	if code != 1 {
		t.Errorf("exit %d", code)
	}
}

func TestRunnerLocationHoldsWithAndWithoutDI(t *testing.T) {
	body := "\ntest(\"x\", () => {\n  expect(1).toBe(2)\n})\n"
	dir := runnerProject(t, map[string]string{
		"plain.test.tsv": head + body,
		"di.test.tsv":    head + "import { container } from \"tsv:di\"\n" + body,
	})
	out, _ := tsvTest(t, dir)
	mustContain(t, out, "at plain.test.tsv:4:3", "at di.test.tsv:5:3")
}

func TestRunnerLateTimerFaultIsBlamedOnItsTest(t *testing.T) {
	dir := runnerProject(t, map[string]string{"a.test.tsv": head + `
const sleep = (ms: number): Promise<void> => new Promise<void>((r, j) => { setTimeout(() => { r() }, ms) })
test("a", () => { setTimeout(() => { throw new Error("late") }, 100) })
test("innocent", async () => { await sleep(200); expect(1).toBe(1) })
test("two", async () => { Promise.reject(new Error("r1")); Promise.reject(new Error("r2")) })
`})
	out, code := tsvTest(t, dir)
	mustContain(t, out, "✗ a ", "✓ innocent", "Uncaught Error: late", "r1", "r2", "1 passed, 2 failed")
	if code != 1 {
		t.Errorf("exit %d", code)
	}
}

func TestRunnerDoctestErrorsAreLocated(t *testing.T) {
	dir := runnerProject(t, map[string]string{"lib.tsv": "/**\n * ```tsv\n * const x: number = \"a\"\n * ```\n * ```tsv\n * //=> 1\n * ```\n * ```tsv\n * const y = 1\n * //=> 1\n * ```\n */\nexport function f(): number { return 1 }\n"})
	out, code := tsvTest(t, dir)
	mustContain(t, out, "lib.tsv:3:19: cannot assign", "lib.tsv:6:1: `//=>` must follow an expression, and there is no line above it", "lib.tsv:10:1: `//=>` must follow an expression")
	if code != 1 {
		t.Errorf("exit %d", code)
	}
}

func TestRunnerAcceptsMaxMemoryAndRunAllFailsCleanlyUnderRun(t *testing.T) {
	dir := runnerProject(t, map[string]string{
		"a.test.tsv": head + `test("t", () => { expect(Date.now() > 0).toBe(true) })` + "\n",
		"run.tsv":    "import { runAll } from \"tsv:test\"\nawait runAll()\n",
	})
	out, code := tsvTest(t, dir, "--max-memory", "100000000", "a.test.tsv")
	if code != 0 {
		t.Errorf("--max-memory: exit %d\n%s", code, out)
	}
	cmd := exec.Command(tsvBinary, "run", "run.tsv")
	cmd.Dir = dir
	b, _ := cmd.CombinedOutput()
	if !strings.Contains(string(b), "belongs to `tsv test`") {
		t.Errorf("runAll under run:\n%s", b)
	}
}

func TestRecordsExample(t *testing.T) {
	out, code := tsvTest(t, "..", "examples/records.test.tsv")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	mustContain(t, out, "16 passed, 0 failed")
}

const netHead = head + "import { listen, connect, MessageReader } from \"tsv:net\"\nimport { AbortSignal } from \"tsv:flow\"\n"

// A Socket is a ByteSource, and a read that no peer answers loses against a
// timer on the virtual clock instead of hanging the test.
func TestRunnerSocketReaderAndVirtualTimeoutWithPendingIO(t *testing.T) {
	dir := runnerProject(t, map[string]string{"n.test.tsv": netHead + `
test("socket as ByteSource", async () => {
  const server = listen({ port: 0 })
  const client = await connect({ host: "127.0.0.1", port: server.port })
  const peer = await server.accept()
  if (peer === null) { throw new Error("no peer") }
  await peer.write(Buffer.from([0, 0, 0, 6, 1, 2]))
  const m = await new MessageReader(client, { lengthSize: 4, lengthIncludesSelf: true }).read()
  expect(m === null ? -1 : m.length).toBe(6)
  client.close(); peer.close(); server.close()
})
test("timeout beats a silent peer", async () => {
  const server = listen({ port: 0 })
  const client = await connect({ host: "127.0.0.1", port: server.port })
  let failed = false
  try { await client.read(AbortSignal.timeout(200)) } catch (e) { failed = true }
  expect(failed).toBe(true)
  client.close(); server.close()
})
`})
	out, code := tsvTest(t, dir, "--allow-net=127.0.0.1")
	mustContain(t, out, "✓ socket as ByteSource", "✓ timeout beats a silent peer", "2 passed, 0 failed")
	if code != 0 {
		t.Errorf("exit %d", code)
	}
}
