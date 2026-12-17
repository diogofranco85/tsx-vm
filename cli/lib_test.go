package main_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The example library is rebuilt and must equal the one committed (a stale
// examples/lib/geometry.tsvl would fail every example), then the consumer
// runs against it.
func TestCompiledLibraryExample(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "geometry.tsvl")
	runOK(t, "build", "--lib", "examples/lib/geometry.tsv", "-o", out)
	for _, ext := range []string{".tsvl", ".d.tsv"} {
		built, err := os.ReadFile(filepath.Join(dir, "geometry"+ext))
		if err != nil {
			t.Fatal(err)
		}
		committed, err := os.ReadFile("../examples/lib/geometry" + ext)
		if err != nil {
			t.Fatal(err)
		}
		if string(built) != string(committed) {
			t.Errorf("examples/lib/geometry%s is stale: run `tsv build --lib examples/lib/geometry.tsv`", ext)
		}
	}
	want := `distance: 5
area: 12.566 size: 2 unit: 1
built: 2
longest: banana
empty: null
style: 1
later: 42
`
	if got := runOK(t, "run", "examples/lib/main.tsv"); got != want {
		t.Errorf("run examples/lib/main.tsv:\n%s\nwant:\n%s", got, want)
	}
	// The same program from bytecode, and with the verifier forced on.
	image := filepath.Join(dir, "main.tsvc")
	runOK(t, "build", "examples/lib/main.tsv", "-o", image)
	if got := runOK(t, "run", image); got != want {
		t.Errorf("run of the .tsvc:\n%s", got)
	}
	if got := runOK(t, "run", "--verify", "examples/lib/main.tsv"); got != want {
		t.Errorf("run --verify:\n%s", got)
	}
}

func TestCompiledLibraryKeepsErrorIdentityAndStdState(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) { os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644) }
	write("util.tsv", `export class Base {
  constructor(protected name: string) {}
  hello(): string { return "hi " + this.name }
  fail(): void { throw new TypeError("boom " + this.name) }
}
`)
	write("lib.tsv", `import { Base } from "./util.tsv"
export { Base }
const cache = new Map<string, number>()
export function memo(k: string, v: number): number {
  const got = cache.get(k)
  if (got !== null) { return got }
  cache.set(k, v * 2)
  return cache.get(k) ?? 0
}
export function fails(): void { throw new RangeError("bad") }
export function mapOf(): Map<string, number> { const m = new Map<string, number>(); m.set("a", 1); return m }
`)
	write("main.tsv", `import { memo, Base, mapOf, fails } from "./lib.tsvl"
class Child extends Base {
  constructor() { super("kid") }
  override hello(): string { return super.hello() + "!" }
}
console.log(memo("a", 4), memo("a", 9), new Child().hello(), mapOf().get("a"))
try { fails() } catch (e) { console.log(e instanceof RangeError, e instanceof Error) }
try { new Child().fail() } catch (e) { console.log(e instanceof TypeError, e.message) }
`)
	runOK(t, "build", "--lib", filepath.Join(dir, "lib.tsv"))
	want := "8 8 hi kid! 1\ntrue true\ntrue boom kid\n"
	if got := runOK(t, "run", filepath.Join(dir, "main.tsv")); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestDisasmOfALibrary(t *testing.T) {
	out := runOK(t, "disasm", "examples/lib/geometry.tsvl")
	for _, want := range []string{"TSX-VM library geometry", "== declarations", "export declare class Circle", "== generic bodies", "function maxBy<T>", "== program", "function Circle.area"} {
		if !strings.Contains(out, want) {
			t.Errorf("disasm lacks %q", want)
		}
	}
}

func TestLibraryErrorsAreCompileErrors(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "lib.tsv"), []byte("export const x = 1\n"), 0o644)
	_, stderr, code := tsv(t, "build", "--lib", filepath.Join(dir, "lib.tsv"))
	if code == 0 || !strings.Contains(stderr, "lib.tsv:") || !strings.Contains(stderr, "cannot export a variable") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

func TestCorruptLibraryIsRefused(t *testing.T) {
	dir := t.TempDir()
	data, err := os.ReadFile("../examples/lib/geometry.tsvl")
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)/2] ^= 0xff
	os.WriteFile(filepath.Join(dir, "geometry.tsvl"), data, 0o644)
	os.WriteFile(filepath.Join(dir, "main.tsv"), []byte("import { distance } from \"./geometry.tsvl\"\nconsole.log(distance)\n"), 0o644)
	_, stderr, code := tsv(t, "run", filepath.Join(dir, "main.tsv"))
	if code == 0 || !strings.Contains(stderr, "geometry.tsvl:1:1: checksum mismatch") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

// A generic function ships without its local names, and linked it behaves as
// the source does: shadowing, closures, `{ x }` shorthand, named arguments to
// a local function, catch and loop variables, match bindings.
func TestGenericIRHasNoLocalNames(t *testing.T) {
	dir := t.TempDir()
	body := `
interface Box<T> { value: T; label: string }
function twice(amount: number, extra: number = 0): number { return amount * 2 + extra }
export function probe<T>(items: T[], seed: T, outer: number): Box<T>[] {
  const secretTotal = outer
  const out: Box<T>[] = []
  for (const secretItem of items) {
    const label = "item"
    const value = secretItem
    out.push({ value, label })
  }
  let secretSum = 0
  for (let secretIdx = 0; secretIdx < items.length; secretIdx++) { secretSum += secretIdx }
  const secretAdder = (secretX: number): ((y: number) => number) => (secretY: number) => secretX + secretY + secretTotal
  function secretHelper(secretLeft: number, secretRight: number): number { return secretLeft - secretRight + secretLater }
  const secretLater = 100
  {
    const secretTotal = 1000
    secretSum += secretTotal
  }
  try { throw new Error("secretMessage") } catch (secretErr) { secretSum += secretErr.message.length }
  const secretShape = { kind: 1, part: 7 }
  const secretMatched = match (secretShape) {
    when { kind: 1, part }: part + secretTotal
    default: 0
  }
  out.push({ value: seed, label: BQseed ${secretAdder(1)(2)} ${secretHelper(10, 1)} ${secretSum} ${secretMatched} ${twice(amount: 4, extra: 1)}BQ })
  return out
}
`
	write := func(name, text string) { os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644) }
	write("lib.tsv", strings.ReplaceAll(body, "BQ", "`"))
	user := func(path string) string {
		return "import { probe } from \"" + path + "\"\nconst r = probe<string>([\"a\", \"b\"], \"s\", 5)\nfor (const b of r) { console.log(b.label, b.value) }\n"
	}
	write("src.tsv", user("./lib.tsv"))
	want := runOK(t, "run", filepath.Join(dir, "src.tsv"))
	runOK(t, "build", "--lib", filepath.Join(dir, "lib.tsv"))
	write("main.tsv", user("./lib.tsvl"))
	if got := runOK(t, "run", filepath.Join(dir, "main.tsv")); got != want {
		t.Errorf("linked:\n%s\nsource:\n%s", got, want)
	}
	lib, err := os.ReadFile(filepath.Join(dir, "lib.tsvl"))
	if err != nil {
		t.Fatal(err)
	}
	ir := runOK(t, "disasm", filepath.Join(dir, "lib.tsvl"))
	if !strings.Contains(ir, "function probe<T>(items: T[], seed: T, outer: number)") || !strings.Contains(ir, "$0") {
		t.Errorf("the IR is not there:\n%s", ir)
	}
	for _, name := range []string{"secretTotal", "secretItem", "secretSum", "secretIdx", "secretAdder", "secretX", "secretY", "secretHelper", "secretLeft", "secretRight", "secretLater", "secretErr", "secretShape", "secretMatched"} {
		if strings.Contains(string(lib), name) {
			t.Errorf("the library leaks the local name %q", name)
		}
	}
}

// A record exported from a library is declared as a record in the .d.tsv
// (its generated members are not text of the source) and works linked.
func TestCompiledLibraryRecord(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) { os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644) }
	write("p.tsv", "/** A point. */\nexport record Pt(x: number, y: number) {\n  /** Sum. */\n  sum(): number { return this.x + this.y }\n}\nexport function mk(): Pt { return new Pt(1, 2) }\n")
	runOK(t, "build", "--lib", filepath.Join(dir, "p.tsv"), "-o", filepath.Join(dir, "p.tsvl"))
	decl, _ := os.ReadFile(filepath.Join(dir, "p.d.tsv"))
	if !strings.Contains(string(decl), "export declare record Pt(x: number, y: number) {\n  /** Sum. */\n  sum(): number;\n}") {
		t.Errorf("declarations:\n%s", decl)
	}
	write("main.tsv", "import { Pt, mk } from \"./p.tsvl\"\nconst a = mk()\nconsole.log(a.sum(), a.equals(new Pt(1, 2)), a.copy(y: 9))\n")
	if got := runOK(t, "run", filepath.Join(dir, "main.tsv")); got != "3 true Pt { x: 1, y: 9 }\n" {
		t.Errorf("run:\n%s", got)
	}
}
