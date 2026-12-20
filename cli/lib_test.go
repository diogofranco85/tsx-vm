package main_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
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
	os.WriteFile(filepath.Join(dir, "lib.tsv"), []byte("import { x } from \"github.com/a/b\"\nexport function f(): number { return x }\n"), 0o644)
	_, stderr, code := tsv(t, "build", "--lib", filepath.Join(dir, "lib.tsv"))
	if code == 0 || !strings.Contains(stderr, "lib.tsv:") || !strings.Contains(stderr, "github.com/a/b") {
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

// A compiled package is never a program (stage 55a): not to run, debug, dev or
// build, whatever it is called and whichever version wrote it; and its image,
// pulled out and renamed, does not run either.
func TestCompiledPackageIsNotAProgram(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, data, 0o644)
		return p
	}
	write("lib.tsv", []byte("export function f(): number { return 1 }\n"))
	lib := filepath.Join(dir, "lib.tsvl")
	runOK(t, "build", "--lib", filepath.Join(dir, "lib.tsv"), "-o", lib)
	data, _ := os.ReadFile(lib)
	old := append([]byte(nil), data...)
	old[4] = 2 // a container of an older version
	renamed := write("lib.txt", data)
	want := "is a compiled package (library), not a program: import it from a .tsv entry file"
	for _, cmd := range [][]string{{"run"}, {"run", "--no-cache"}, {"dev"}, {"debug", "--repl"}} {
		for _, f := range []string{lib, renamed, write("old.tsvl", old), write("old.tsvc", old)} {
			if cmd[0] == "dev" && strings.HasSuffix(f, ".tsvc") {
				continue // dev takes no bytecode at all
			}
			_, stderr, code := tsv(t, append(append([]string{}, cmd...), f)...)
			if code == 0 || !strings.Contains(stderr, want) {
				t.Errorf("tsv %v %s: exit %d, stderr %q", cmd, filepath.Base(f), code, stderr)
			}
		}
	}
	// A package renamed .tsvc, and the image inside it renamed .tsvc.
	for name, content := range map[string][]byte{"pkg.tsvc": data, "old2.tsvc": old} {
		_, stderr, code := tsv(t, "run", write(name, content))
		if code == 0 || !strings.Contains(stderr, "is a compiled package (library), not a program") {
			t.Errorf("run %s: exit %d, stderr %q", name, code, stderr)
		}
	}
	extracted := filepath.Join(dir, "image.tsvc")
	parsed, err := vm.UnmarshalLibrary(data)
	if err != nil {
		t.Fatal(err)
	}
	img, err := parsed.Prog.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(extracted, img, 0o644)
	if _, stderr, code := tsv(t, "run", extracted); code == 0 || !strings.Contains(stderr, "compiled package (library), not a program") {
		t.Errorf("run of the extracted image: exit %d, stderr %q", code, stderr)
	}
	if out := runOK(t, "disasm", lib); !strings.Contains(out, "library image") {
		t.Errorf("disasm of the package does not show the flag:\n%s", out)
	}
	// The linked program is a program.
	write("main.tsv", []byte("import { f } from \"./lib.tsvl\"\nconsole.log(f())\n"))
	if got := runOK(t, "run", filepath.Join(dir, "main.tsv")); got != "1\n" {
		t.Errorf("linked run = %q", got)
	}
	linked := filepath.Join(dir, "main.tsvc")
	runOK(t, "build", filepath.Join(dir, "main.tsv"), "-o", linked)
	if got := runOK(t, "run", linked); got != "1\n" {
		t.Errorf("run of the linked image = %q", got)
	}
	if out := runOK(t, "disasm", linked); strings.Contains(out, "library image") {
		t.Errorf("the linked program shows the library flag:\n%s", out)
	}
}

func TestBuildTakesSourceOnly(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.tsv")
	os.WriteFile(src, []byte("export function f(): number { return 1 }\nconsole.log(1)\n"), 0o644)
	image := filepath.Join(dir, "a.tsvc")
	runOK(t, "build", src, "-o", image)
	lib := filepath.Join(dir, "a.tsvl")
	runOK(t, "build", "--lib", src, "-o", lib)
	imageData, _ := os.ReadFile(image)
	libData, _ := os.ReadFile(lib)
	os.WriteFile(filepath.Join(dir, "sniffed.bin"), imageData, 0o644)
	os.WriteFile(filepath.Join(dir, "sniffed.dat"), libData, 0o644)
	for _, args := range [][]string{{"build"}, {"build", "--lib"}, {"build", "--release"}} {
		for file, want := range map[string]string{
			"a.tsvc":      "a.tsvc is already compiled bytecode; build takes a .tsv source file",
			"sniffed.bin": "sniffed.bin is already compiled bytecode; build takes a .tsv source file",
			"a.tsvl":      "a.tsvl is a compiled package; build takes a .tsv source file (import the package from your .tsv instead)",
			"sniffed.dat": "sniffed.dat is a compiled package; build takes a .tsv source file (import the package from your .tsv instead)",
		} {
			_, stderr, code := tsv(t, append(append([]string{}, args...), filepath.Join(dir, file))...)
			if code == 0 || !strings.Contains(stderr, want) {
				t.Errorf("tsv %v %s: exit %d, stderr %q", args, file, code, stderr)
			}
		}
	}
}

// The stage 55a example library (variables, generic class, statics, trait,
// renamed export, extension) is rebuilt and must equal the committed one.
func TestToolkitLibraryExample(t *testing.T) {
	dir := t.TempDir()
	runOK(t, "build", "--lib", "examples/lib/toolkit.tsv", "-o", filepath.Join(dir, "toolkit.tsvl"))
	for _, ext := range []string{".tsvl", ".d.tsv"} {
		built, _ := os.ReadFile(filepath.Join(dir, "toolkit"+ext))
		committed, err := os.ReadFile("../examples/lib/toolkit" + ext)
		if err != nil {
			t.Fatal(err)
		}
		if string(built) != string(committed) {
			t.Errorf("examples/lib/toolkit%s is stale: run `tsv build --lib examples/lib/toolkit.tsv`", ext)
		}
	}
	want := "size: 3 limit: 3 made: 1\nnames: [ 'x', 'y' ] registered: 2\nhello ana 42 OK!\n"
	for _, flag := range []string{"--no-cache", "--verify"} {
		if got := runOK(t, "run", flag, "examples/lib/toolkit_main.tsv"); got != want {
			t.Errorf("run %s:\n%s", flag, got)
		}
	}
}
