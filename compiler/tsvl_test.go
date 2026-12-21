package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

const libFixture = `import { helper } from "./helper.tsv"

/** Adds two numbers.
 * @param a the first */
export function add(a: number, b: number): number { return helper(a) + b } // trailing

export interface Point { x: number; y: number }

let hits = 0

/** A counter. */
export class Counter {
  private n = 0
  /** Starts at a value. */
  constructor(start: number) { this.n = start }
  /** Bumps it. */
  inc(): number { hits++; this.n++; return this.n }
  get value(): number { return this.n }
  static make(): Counter { return new Counter(1) }
}

export function total(): number { return hits }

/** The first one. */
export function first<T>(xs: T[]): T | null {
  // a comment that must not ship
  return xs.length === 0 ? null : xs[0]
}

export async function later(x: number): Promise<number> { return x * 2 }
export function fails(): void { throw new RangeError("bad") }
`

const libHelper = `export function helper(x: number): number { return x * 10 }
export function unused(): string { return "never declared" }
`

// writeLib writes the files of a project into a new directory and returns it.
func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// buildLib compiles dir/<entry> as a library and writes it next to the source.
func buildLib(t *testing.T, dir, entry string) *LibraryResult {
	t.Helper()
	r, err := BuildLibrary(filepath.Join(dir, entry))
	if err != nil {
		t.Fatalf("BuildLibrary: %v", err)
	}
	if _, _, err := WriteLibrary(r, filepath.Join(dir, r.Name+LibSuffix)); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestDeclarationsAreTheExportsWithTheirDocs(t *testing.T) {
	dir := writeFiles(t, map[string]string{"lib.tsv": libFixture, "helper.tsv": libHelper})
	r := buildLib(t, dir, "lib.tsv")
	for _, want := range []string{
		"/** Adds two numbers.\n * @param a the first */\nexport declare function add(a: number, b: number): number;",
		"export interface Point { x: number; y: number }",
		"/** A counter. */\nexport declare class Counter {\n  private n: number;",
		"  /** Starts at a value. */\n  constructor(start: number);",
		"  /** Bumps it. */\n  inc(): number;",
		"  get value(): number;",
		"  static make(): Counter;",
		"/** The first one. */\nexport declare function first<T>(xs: T[]): T | null;",
		"export declare async function later(x: number): Promise<number>;",
	} {
		if !strings.Contains(r.Decl, want) {
			t.Errorf("the .d.tsv lacks %q:\n%s", want, r.Decl)
		}
	}
	for _, bad := range []string{"return", "helper", "unused", "hits", "trailing", "a comment that must not ship", "this.n"} {
		if strings.Contains(r.Decl, bad) {
			t.Errorf("the .d.tsv leaks %q:\n%s", bad, r.Decl)
		}
	}
	if strings.Contains(r.Lib.IR, "comment") || !strings.Contains(r.Lib.IR, "function first<T>") || strings.Contains(r.Lib.IR, "add") {
		t.Errorf("IR should hold the generic function only, without comments:\n%s", r.Lib.IR)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "lib.d.tsv")); string(got) != r.Decl {
		t.Errorf("the .d.tsv written differs from the one in the library")
	}
}

func TestLibraryBuildIsDeterministic(t *testing.T) {
	dir := writeFiles(t, map[string]string{"lib.tsv": libFixture, "helper.tsv": libHelper})
	var images [2][]byte
	for i := range images {
		r, err := BuildLibrary(filepath.Join(dir, "lib.tsv"))
		if err != nil {
			t.Fatal(err)
		}
		if images[i], err = r.Lib.Marshal(); err != nil {
			t.Fatal(err)
		}
	}
	if string(images[0]) != string(images[1]) {
		t.Error("two builds of the same library differ")
	}
}

const consumerSrc = `import { add, Counter, first, total, later, fails, Point } from "./lib.tsvl"
const p: Point = { x: 1, y: 2 }
const c = new Counter(5)
console.log(add(1, 2), c.inc(), c.value, Counter.make().inc(), total(), first<string>(["a"]), first<number>([]), p.x)
later(2)
try { fails() } catch (e) { console.log(e instanceof RangeError) }
`

func TestConsumerLinksAndVerifies(t *testing.T) {
	dir := writeFiles(t, map[string]string{"lib.tsv": libFixture, "helper.tsv": libHelper})
	buildLib(t, dir, "lib.tsv")
	os.WriteFile(filepath.Join(dir, "main.tsv"), []byte(consumerSrc), 0o644)
	p, err := BuildFile(filepath.Join(dir, "main.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	if err := vm.Verify(p); err != nil {
		t.Fatal(err)
	}
	for _, f := range p.Functions {
		if f.Stub != "" {
			t.Errorf("function %q is still a stub", f.Name)
		}
	}
	var names []string
	for _, f := range p.Functions {
		names = append(names, f.Name)
	}
	if !strings.Contains(strings.Join(names, " "), "Counter.inc") || !strings.Contains(strings.Join(names, " "), "helper") {
		t.Errorf("the library's functions are not in the program: %v", names)
	}
	// The consumer's own build works from a .tsvc too.
	image, err := p.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vm.Unmarshal(image); err != nil {
		t.Fatal(err)
	}
}

// consume builds main.tsv against the library with edit applied to it.
func consume(t *testing.T, dir string, edit func(*vm.Library)) error {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "lib.tsvl"))
	if err != nil {
		t.Fatal(err)
	}
	lib, err := vm.UnmarshalLibrary(data)
	if err != nil {
		t.Fatal(err)
	}
	edit(lib)
	data, err = lib.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lib.tsvl"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "main.tsv"), []byte(consumerSrc), 0o644)
	_, err = BuildFile(filepath.Join(dir, "main.tsv"))
	return err
}

func TestLinkRefusesWhatTheDeclarationsGotWrong(t *testing.T) {
	cases := []struct {
		name string
		edit func(*vm.Library)
		want string
	}{
		{"a result type", func(l *vm.Library) {
			l.Decl = strings.Replace(l.Decl, "(a: number, b: number): number;", "(a: number, b: number): string;", 1)
		}, `lib.d.tsv:6:25: "add" is declared (number, number) => string but the bytecode is (number, number) => number`},
		{"a parameter type", func(l *vm.Library) {
			l.Decl = strings.Replace(l.Decl, "(a: number, b: number)", "(a: number, b: number | null)", 1)
		}, `"add" is declared (number, number | null) => number`},
		{"a field type", func(l *vm.Library) {
			l.Decl = strings.Replace(l.Decl, "private n: number;", "private n: boolean;", 1)
		}, `class Counter: field "n" is declared as boolean but compiled as number`},
		{"a field kind", func(l *vm.Library) {
			l.Decl = strings.Replace(l.Decl, "private n: number;", "private n: string;", 1)
		}, `field "n" is declared with a different kind of type`},
		{"a method that is not there", func(l *vm.Library) {
			l.Decl = strings.Replace(l.Decl, "  inc(): number;", "  inc(): number;\n  dec(): number;", 1)
		}, `the declaration does not match the bytecode`},
		{"a function the library lacks", func(l *vm.Library) {
			l.Decl += "\nexport declare function ghost(): void;\n"
		}, `lib.d.tsv:`},
		{"a class the library lacks", func(l *vm.Library) {
			l.Decl = strings.ReplaceAll(l.Decl, "Counter", "Counterx")
		}, `has no export "Counter"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeFiles(t, map[string]string{"lib.tsv": libFixture, "helper.tsv": libHelper})
			buildLib(t, dir, "lib.tsv")
			err := consume(t, dir, tc.edit)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestLinkVerifiesTheLibrarysBytecode(t *testing.T) {
	dir := writeFiles(t, map[string]string{"lib.tsv": libFixture, "helper.tsv": libHelper})
	buildLib(t, dir, "lib.tsv")
	err := consume(t, dir, func(l *vm.Library) {
		for _, f := range l.Prog.Functions {
			if f.Name == "add" {
				for i, b := range f.Code {
					if vm.Opcode(b) == vm.OpAddNum {
						f.Code[i] = byte(vm.OpConcatStr) // a number sum made of strings
					}
				}
			}
		}
	})
	if err == nil || !strings.Contains(err.Error(), "verify") {
		t.Errorf("error = %v, want a verifier error", err)
	}
}

func TestLinkRefusesANativeTheHostDoesNotHave(t *testing.T) {
	dir := writeFiles(t, map[string]string{"lib.tsv": libFixture, "helper.tsv": libHelper})
	buildLib(t, dir, "lib.tsv")
	err := consume(t, dir, func(l *vm.Library) {
		l.Prog.Natives = append(l.Prog.Natives, vm.NativeRef{Name: "Os.exec", ArgCount: 1})
	})
	if err == nil || !strings.Contains(err.Error(), `native "Os.exec"`) {
		t.Errorf("error = %v, want the unknown native named", err)
	}
}

func TestLibraryImportResolution(t *testing.T) {
	dir := writeFiles(t, map[string]string{"lib.tsv": libFixture, "helper.tsv": libHelper,
		"tsv.config.json": `{"compilerOptions": {"paths": {"@lib": ["./out/lib.tsvl"]}}}`})
	r := buildLib(t, dir, "lib.tsv")
	os.MkdirAll(filepath.Join(dir, "out", "pkg"), 0o755)
	data, _ := r.Lib.Marshal()
	os.WriteFile(filepath.Join(dir, "out", "lib.tsvl"), data, 0o644)
	os.WriteFile(filepath.Join(dir, "out", "pkg", "index.tsvl"), data, 0o644)
	for spec, ok := range map[string]bool{"./lib.tsvl": true, "@lib": true, "./out/pkg": true, "./out/pkg/index.tsvl": true, "./nope.tsvl": false, "./lib": false} {
		src := `import { add } from "` + spec + `"` + "\nconsole.log(add(1, 2))\n"
		os.WriteFile(filepath.Join(dir, "main.tsv"), []byte(src), 0o644)
		_, err := BuildFile(filepath.Join(dir, "main.tsv"))
		if ok != (err == nil) {
			t.Errorf("import %q: err = %v, want ok=%v", spec, err, ok)
		}
	}
}

func TestBuildLibraryRefusals(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"a remote import", "import { x } from \"github.com/a/b\"\nexport function f(): number { return 1 }\n", "github.com/a/b"},
		{"optional parameters in an inherited constructor", "class B { constructor(public x: number = 1) {} }\nexport class A extends B {}\n", "write its constructor"},
		{"a generic class without a typed field", "export class Box<T> { n = 0; constructor() {} }\n", "needs a type annotation"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeFiles(t, map[string]string{"lib.tsv": tc.src, "other.tsv": "export const x = 1\n"})
			_, err := BuildLibrary(filepath.Join(dir, "lib.tsv"))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestDeclarationsAloneAreNotALibrary(t *testing.T) {
	dir := writeFiles(t, map[string]string{"lib.tsv": libFixture, "helper.tsv": libHelper})
	buildLib(t, dir, "lib.tsv")
	os.WriteFile(filepath.Join(dir, "main.tsv"), []byte("import { add } from \"./lib.d.tsv\"\nconsole.log(add(1, 2))\n"), 0o644)
	_, err := BuildFile(filepath.Join(dir, "main.tsv"))
	if err == nil || !strings.Contains(err.Error(), "import the .tsvl") {
		t.Errorf("error = %v", err)
	}
}

func TestDeclareSyntaxOnlyInDeclarationFiles(t *testing.T) {
	src := "export declare function f(a: number): number;\nexport declare class C { x: number; constructor(x: number); m(): void; }\n"
	if _, err := Parse(src, "x.d.tsv"); err != nil {
		t.Errorf("a .d.tsv: %v", err)
	}
	if _, err := Parse(src, "x.tsv"); err == nil || !strings.HasPrefix(err.Error(), "x.tsv:1:") {
		t.Errorf("a .tsv must refuse `declare`: %v", err)
	}
	if _, err := Parse("function f(): number;\n", "x.tsv"); err == nil {
		t.Error("a function without a body is an error outside a .d.tsv")
	}
}

func TestHotReloadRefusesLibraries(t *testing.T) {
	dir := writeFiles(t, map[string]string{"lib.tsv": libFixture, "helper.tsv": libHelper})
	buildLib(t, dir, "lib.tsv")
	main := filepath.Join(dir, "main.tsv")
	os.WriteFile(main, []byte(consumerSrc), 0o644)
	img, _, err := BuildImage(main, osRead, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := BuildImage(main, osRead, img); err == nil || !strings.Contains(err.Error(), "not supported by `tsv dev`") {
		t.Errorf("a seeded rebuild: %v", err)
	}
}

func TestLibraryMergesStdlibImportsOfSeveralFiles(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		"lib.tsv": "import { TdbcError } from \"tsv:tdbc/core\"\nimport { A } from \"./a.tsv\"\nexport { A }\nexport function f(): TdbcError { return new TdbcError(\"x\") }\n",
		"a.tsv":   "import { TdbcError, DbErrorKind } from \"tsv:tdbc/core\"\nexport class A extends TdbcError {\n  k: DbErrorKind = \"other\"\n  constructor() { super(\"a\") }\n}\n",
	})
	r := buildLib(t, dir, "lib.tsv")
	if err := CheckLibrary(filepath.Join(dir, "lib"+LibSuffix)); err != nil {
		t.Fatalf("the library does not link against its own declarations: %v", err)
	}
	if !strings.Contains(r.Decl, "import { TdbcError, DbErrorKind } from \"tsv:tdbc/core\"\n") || strings.Count(r.Decl, "TdbcError,") != 1 {
		t.Fatalf("stdlib imports not merged:\n%s", r.Decl)
	}
}

func TestDeclarationsKeepTSDoc(t *testing.T) {
	src := "/**\n * Twice.\n * {@link other | the other}\n * @typeParam T - item\n * @param xs - the list\n * @beta\n */\nexport function twice<T>(xs: T[]): T[] { return xs }\n\nexport function other(): void {}\n"
	dir := writeFiles(t, map[string]string{"lib.tsv": src})
	r := buildLib(t, dir, "lib.tsv")
	for _, want := range []string{"{@link other | the other}", "@typeParam T - item", "@param xs - the list", "@beta"} {
		if !strings.Contains(r.Decl, want) {
			t.Errorf("the .d.tsv lost %q:\n%s", want, r.Decl)
		}
	}
	f, err := Parse(r.Decl, "lib.d.tsv")
	if err != nil {
		t.Fatal(err)
	}
	if d := ParseDoc(f.docs[key(f.Funcs[0].NamePos)]); len(d.TypeParams) != 1 || len(d.Modifiers) != 1 || d.Modifiers[0] != "beta" {
		t.Errorf("parsed doc %+v", d)
	}
}

func TestLinkKeepsTheFieldsOfALibraryClass(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		"lib.tsv":  "export class Pt { readonly x: number = 0\n  tags: string[] = [] }\n",
		"main.tsv": "import { Pt } from \"./lib.tsvl\"\nconsole.log(new Pt().x)\n",
	})
	buildLib(t, dir, "lib.tsv")
	p, err := BuildFile(filepath.Join(dir, "main.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	if err := vm.Verify(p); err != nil {
		t.Fatal(err)
	}
	for _, c := range p.Classes {
		if p.Types[c.Type].Name == "Pt" {
			if len(c.Fields) != 2 || c.Fields[0].Name != "x" || !c.Fields[0].Readonly || c.Fields[1].Type.String() != "Array<string>" {
				t.Errorf("fields = %+v", c.Fields)
			}
			return
		}
	}
	t.Error("class Pt has no metadata after the link")
}
