package compiler

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Stage 55a: the limits of 39b that are gone. Each test builds a library with
// the feature, links a consumer against it, verifies and runs the result.

// libRun builds lib.tsv of files as a library, compiles main as its consumer
// and returns what the program prints. The linked program is verified.
func libRun(t *testing.T, files map[string]string, main string) string {
	t.Helper()
	dir := writeFiles(t, files)
	r := buildLib(t, dir, "lib.tsv")
	if err := CheckLibrary(filepath.Join(dir, "lib"+LibSuffix)); err != nil {
		t.Fatalf("the library does not link against its declarations: %v\n%s", err, r.Decl)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.tsv"), []byte(main), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := BuildFile(filepath.Join(dir, "main.tsv"))
	if err != nil {
		t.Fatalf("consumer: %v\n%s", err, r.Decl)
	}
	if err := vm.Verify(p); err != nil {
		t.Fatal(err)
	}
	for _, f := range p.Functions {
		if f.Stub != "" {
			t.Errorf("function %q is still a stub", f.Name)
		}
	}
	var out bytes.Buffer
	if err := vm.RunWith(p, &out, &out, vm.Options{Clock: vm.NewVirtualClock()}); err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	return out.String()
}

func TestLibExportedVariablesAndInitOrder(t *testing.T) {
	got := libRun(t, map[string]string{
		"lib.tsv": `import { helper } from "./helper.tsv"
export const LIMIT = 10
export let hits = 0
export const names: string[] = ["a", "b"]
export const twice = (x: number): number => x * 2
let secret = helper(2)
console.log("lib init")
export function bump(): number { hits++; return hits + secret }
`,
		"helper.tsv": "console.log(\"helper init\")\nexport function helper(x: number): number { return x * 10 }\n",
	}, `import { LIMIT, hits, names, twice, bump } from "./lib.tsvl"
console.log("main", LIMIT, hits, names, twice(4))
console.log(bump(), bump(), hits)
`)
	want := "helper init\nlib init\nmain 10 0 [ 'a', 'b' ] 8\n21 22 2\n"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestLibVariableDeclarationMismatchIsALinkError(t *testing.T) {
	dir := writeFiles(t, map[string]string{"lib.tsv": "export const x = 1\n"})
	buildLib(t, dir, "lib.tsv")
	err := consumeWith(t, dir, "import { x } from \"./lib.tsvl\"\nconsole.log(x)\n", func(l *vm.Library) {
		l.Decl = strings.Replace(l.Decl, "x: number", "x: string", 1)
	})
	if err == nil || !strings.Contains(err.Error(), `lib.d.tsv:`) || !strings.Contains(err.Error(), `variable "x" is declared as string but compiled as number`) {
		t.Errorf("error = %v", err)
	}
	buildLib(t, dir, "lib.tsv")
	err = consumeWith(t, dir, "import { x } from \"./lib.tsvl\"\nconsole.log(x)\n", func(l *vm.Library) {
		l.Decl += "export declare const ghost: number;\n"
	})
	if err == nil || !strings.Contains(err.Error(), `does not export the variable "ghost"`) {
		t.Errorf("error = %v", err)
	}
}

// consumeWith is consume with the consumer's source given.
func consumeWith(t *testing.T, dir, src string, edit func(*vm.Library)) error {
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
	if data, err = lib.Marshal(); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "lib.tsvl"), data, 0o644)
	os.WriteFile(filepath.Join(dir, "main.tsv"), []byte(src), 0o644)
	_, err = BuildFile(filepath.Join(dir, "main.tsv"))
	return err
}

func TestLibGenericClassesAndMethods(t *testing.T) {
	got := libRun(t, map[string]string{"lib.tsv": `let made = 0
export class Box<T> {
  private items: T[] = []
  constructor(private first: T) { this.items.push(first); made++ }
  add(x: T): Box<T> { this.items.push(x); return this }
  get size(): number { return this.items.length }
  map<U>(f: (x: T) => U): Box<U> { const out = new Box<U>(f(this.first)); for (const v of this.items) { out.add(f(v)) } return out }
  static of<V>(v: V): Box<V> { return new Box<V>(v) }
  all(): T[] { return this.items }
}
export class Util {
  constructor() {}
  pick<T>(xs: T[], i: number): T | null { made++; if (i < xs.length) { return xs[i] } return null }
  static twice<T>(x: T): [T, T] { return [x, x] }
}
export const id = <T>(x: T): T => x
export function numbers(): Box<number> { return new Box<number>(1).add(2) }
export function total(b: Box<number>): number { let s = 0; for (const x of b.all()) { s += x } return s }
export function madeCount(): number { return made }
`}, `import { Box, Util, numbers, total, madeCount, id } from "./lib.tsvl"
const b = new Box<number>(5).add(6)
console.log(b.size, total(b), total(numbers()), numbers().map<string>((x) => "n" + String(x)).all())
console.log(new Util().pick<string>(["a", "b"], 1), Util.twice<number>(3), Box.of<string>("z").size, madeCount(), id<string>("q"))
`)
	// The library's Box<number> and the consumer's are one type: numbers() flows into total().
	want := "2 11 3 [ 'n1', 'n1', 'n2' ]\nb [ 3, 3 ] 1 6 q\n"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestLibStaticFieldsAndAccessors(t *testing.T) {
	got := libRun(t, map[string]string{"lib.tsv": `export class Reg {
  static count = 0
  static readonly NAME = "reg"
  private static secret: number[] = [1, 2]
  static items: string[] = []
  static get total(): number { return Reg.count * 2 }
  static set total(v: number) { Reg.count = v / 2 }
  static add(s: string): number { Reg.items.push(s); Reg.count++; return Reg.secret.length }
  constructor() {}
}
export class Sib { static n = 5; static twice(): number { return Sib.n * 2 }; constructor() {} }
`}, `import { Reg, Sib } from "./lib.tsvl"
Reg.add("a"); Reg.add("b")
console.log(Reg.count, Reg.NAME, Reg.items, Reg.total)
Reg.total = 10
Reg.count++
console.log(Reg.count, Sib.n, Sib.twice())
Sib.n = 7
console.log(Sib.twice())
`)
	if want := "2 reg [ 'a', 'b' ] 4\n6 5 10\n14\n"; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestLibDecoratorsDIAndOnEvent(t *testing.T) {
	got := libRun(t, map[string]string{"lib.tsv": `import { injectable, singleton, inject } from "tsv:di"
import { OnEvent } from "tsv:events"
import { MetadataKey, MethodDecorator } from "tsv:decorators"
export interface AppEvents { "user.created": (name: string) => void }
export interface Logger { log(line: string): void }
export const Route = new MetadataKey<string>("route")
function route(path: string): (ctx: MethodDecorator) => void {
  return (ctx: MethodDecorator): void => { ctx.metadata.set(Route, path) }
}
let created = 0
@singleton()
export class ConsoleLogger implements Logger {
  log(line: string): void { console.log("[lib]", line) }
}
@injectable()
export class Service {
  constructor(@inject(ConsoleLogger) private logger: Logger) {}
  @route("/hello")
  hello(): string { this.logger.log("hello"); return "hi" }
  @OnEvent<AppEvents>("user.created")
  onUser(name: string): void { created++; this.logger.log("created " + name) }
}
export function count(): number { return created }
`}, `import { container } from "tsv:di"
import { metadataOf } from "tsv:decorators"
import { Service, AppEvents, Route, count } from "./lib.tsvl"
const bus = container.events<AppEvents>()
const s = container.resolve(Service)
console.log(s.hello(), metadataOf(Service).member("hello").get(Route))
bus.emit("user.created", "ana")
console.log(count())
`)
	if want := "[lib] hello\nhi /hello\n[lib] created ana\n1\n"; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestLibTraitsEnumsExtensions(t *testing.T) {
	got := libRun(t, map[string]string{"lib.tsv": `let calls = 0
export trait Show {
  label(): string
  banner(): string { const l = this.label(); calls++; return "[" + l + "]" }
}
export class Tag implements Show {
  constructor(private n: string) {}
  label(): string { return this.n }
}
export class Plain { constructor(public v: number) {} }
export trait Named { name(): string; greet(): string { return "hi " + this.name() } }
impl Named for Plain { name(): string { return "plain" + String(this.v) } }
export enum Shape { Circle(r: number), Rect(w: number, h: number), Dot() }
export function area(s: Shape): number {
  return match (s) { when Shape.Circle(r): r * r * 3; when Shape.Rect(w, h): w * h; default: 0 }
}
export extension string { shout(): string { const u = this.toUpperCase(); return u + "!" } }
export extension<T> T[] { second(): T | null { const n = this.length; return n > 1 ? this[1] : null } }
export function banners(): number { return calls }
`}, `import { Show, Tag, Plain, Shape, area, banners } from "./lib.tsvl"
const t = new Tag("x")
console.log(t.banner(), t.label(), banners())
const p = new Plain(3)
console.log(p.greet(), p.name())
console.log(area(Shape.Rect(2, 3)), area(Shape.Circle(2)), area(Shape.Dot))
const sh: Show = t
console.log(sh.banner(), "hey".shout(), [1, 2, 3].second(), (["a"]).second())
`)
	if want := "[x] x 1\nhi plain3 plain3\n6 12 0\n[x] HEY! 2 null\n"; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	dir := writeFiles(t, map[string]string{"lib.tsv": "export trait T { a(): number; b(): number { const secretLocal = this.a(); return secretLocal } }\n"})
	if r := buildLib(t, dir, "lib.tsv"); strings.Contains(r.Decl, "secretLocal") {
		t.Errorf("a trait default leaks a local name:\n%s", r.Decl)
	}
}

func TestLibRenamedAndReexportedNamesArrowGenericsSubclassCtor(t *testing.T) {
	got := libRun(t, map[string]string{
		"lib.tsv": `import { Base } from "./base.tsv"
export { bump as inc, bump }
export { helper } from "./helper.tsv"
export { Base }
export class Sub extends Base { extra = 1 }
export const pair = <A, B>(a: A, b: B): [A, B] => { const r: [A, B] = [a, b]; return r }
function bump(): number { return 7 }
`,
		"base.tsv":   "export class Base { constructor(public name: string, public n: number) {} hello(): string { return this.name + String(this.n) } }\n",
		"helper.tsv": "export function helper(x: number): number { return x * 10 }\n",
	}, `import { inc, bump, helper, Sub, Base, pair } from "./lib.tsvl"
const s: Base = new Sub("x", 2)
console.log(inc(), bump(), helper(1), s.hello(), pair<string, number>("a", 1))
`)
	if want := "7 7 10 x2 [ 'a', 1 ]\n"; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestLibDispatchStaysVirtualAcrossTheBoundary(t *testing.T) {
	got := libRun(t, map[string]string{"lib.tsv": `export class Animal {
  constructor() {}
  name(): string { return "animal" }
  describe(): string { return "I am " + this.name() }
}
export function intro(a: Animal): string { return a.describe() }
export function nameOf(a: Animal): string { return a.name() }
`}, `import { Animal, intro, nameOf } from "./lib.tsvl"
class Dog extends Animal {
  constructor() { super() }
  override name(): string { return "dog" }
}
console.log(intro(new Dog()), nameOf(new Dog()), intro(new Animal()))
`)
	if want := "I am dog dog I am animal\n"; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestLibImageIsMarkedAndNeverRuns(t *testing.T) {
	dir := writeFiles(t, map[string]string{"lib.tsv": "export function f(): number { return 1 }\nconsole.log(\"init\")\n"})
	buildLib(t, dir, "lib.tsv")
	data, _ := os.ReadFile(filepath.Join(dir, "lib.tsvl"))
	lib, err := vm.UnmarshalLibrary(data)
	if err != nil {
		t.Fatal(err)
	}
	if lib.Prog.Flags&vm.FlagLibrary == 0 {
		t.Fatal("the embedded image lacks the library flag")
	}
	if !strings.Contains(lib.Prog.Disassemble(), "library image") {
		t.Error("the disassembly does not show the flag")
	}
	image, err := lib.Prog.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vm.Unmarshal(image); err == nil || !strings.Contains(err.Error(), "compiled package (library)") {
		t.Errorf("an extracted image must be refused: %v", err)
	}
	if _, err := vm.Unmarshal(data); err == nil || !strings.Contains(err.Error(), "compiled package (library) file") {
		t.Errorf("a .tsvl read as a program: %v", err)
	}
	os.WriteFile(filepath.Join(dir, "main.tsv"), []byte("import { f } from \"./lib.tsvl\"\nconsole.log(f())\n"), 0o644)
	p, err := BuildFile(filepath.Join(dir, "main.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Flags&vm.FlagLibrary != 0 {
		t.Error("the linked program keeps the library flag")
	}
	if linked, err := p.Marshal(); err != nil {
		t.Fatal(err)
	} else if _, err := vm.Unmarshal(linked); err != nil {
		t.Errorf("the linked program must load: %v", err)
	}
}

func TestBytecodeIsNotASourceEntry(t *testing.T) {
	dir := writeFiles(t, map[string]string{"lib.tsv": "export function f(): number { return 1 }\n", "a.tsv": "console.log(1)\n"})
	buildLib(t, dir, "lib.tsv")
	p, _ := BuildFile(filepath.Join(dir, "a.tsv"))
	image, _ := p.Marshal()
	os.WriteFile(filepath.Join(dir, "a.tsvc"), image, 0o644)
	os.WriteFile(filepath.Join(dir, "renamed.txt"), image, 0o644)
	lib, _ := os.ReadFile(filepath.Join(dir, "lib.tsvl"))
	os.WriteFile(filepath.Join(dir, "pkg.txt"), lib, 0o644)
	for file, want := range map[string]string{
		"a.tsvc":      "a.tsvc is already compiled bytecode; build takes a .tsv source file",
		"renamed.txt": "renamed.txt is already compiled bytecode; build takes a .tsv source file",
		"lib.tsvl":    "lib.tsvl is a compiled package; build takes a .tsv source file (import the package from your .tsv instead)",
		"pkg.txt":     "pkg.txt is a compiled package; build takes a .tsv source file",
	} {
		for name, build := range map[string]func() error{
			"BuildFile":    func() error { _, err := BuildFile(filepath.Join(dir, file)); return err },
			"BuildLibrary": func() error { _, err := BuildLibrary(filepath.Join(dir, file)); return err },
		} {
			if err := build(); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s %s: %v, want %q", name, file, err, want)
			}
		}
	}
}
