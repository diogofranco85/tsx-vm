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
