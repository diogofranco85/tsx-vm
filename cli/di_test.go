package main_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// diRun runs a program of the "di" module and returns stdout; the program
// must succeed.
func diRun(t *testing.T, src string) string {
	t.Helper()
	out, errOut, code := runSrc(t, `import { injectable, singleton, scoped, container, Container, Token, Resolver, inject, injectAll, registry, provide } from "tsv:di"
`+src)
	if code != 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	return out
}

func TestDIAutowiringAndLifecycles(t *testing.T) {
	got := diRun(t, `
interface Logger { log(s: string): void }
let made = 0
@singleton() class Clock { id: number = ++made }
@injectable() class Plain { id: number = ++made }
@scoped("req") class Per { id: number = ++made }
@injectable({ lifecycle: "singleton" }) class Opt implements Logger { id: number = ++made; log(s: string): void {} }
@injectable() class Svc { constructor(public clock: Clock, public plain: Plain, public l: Logger) {} }
const a = container.resolve(Svc)
const b = container.resolve(Svc)
console.log(a === b, a.clock === b.clock, a.plain === b.plain, a.l === b.l)
console.log(container.resolve(Opt) === container.resolve(Opt))
async function main(): Promise<void> {
  await container.scope("req", async (): Promise<void> => {
    console.log(container.resolve(Per) === container.resolve(Per))
  })
}
main()
`)
	if want := "false true false true\ntrue\ntrue\n"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestDIScopedPerFiberAndInherited(t *testing.T) {
	got := diRun(t, `
let n = 0
@scoped("request") class Ctx { id: number = ++n }
async function work(tag: string): Promise<void> {
  await container.scope("request", async (): Promise<void> => {
    const c = container.resolve(Ctx)
    await Promise.resolve(1)
    await Promise.resolve(1)
    const child = (async (): Promise<number> => { await Promise.resolve(1); return container.resolve(Ctx).id })()
    console.log(tag, c.id, container.resolve(Ctx) === c, await child === c.id)
  })
}
async function main(): Promise<void> {
  await Promise.all([work("a"), work("b")])
  try { container.resolve(Ctx) } catch (e) { console.log(e.toString()) }
}
main()
`)
	want := "a 1 true true\nb 2 true true\n" +
		"DiError: Ctx: no active scope \"request\" to create Ctx; run the code inside container.scope(\"request\", ...)\n"
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestDIScopeReachesTimers(t *testing.T) {
	got := diRun(t, `
@scoped("r") class Ctx {}
async function main(): Promise<void> {
  await container.scope("r", async (): Promise<void> => {
    const c = container.resolve(Ctx)
    setTimeout((): void => { console.log("timer", container.resolve(Ctx) === c) }, 1)
    await new Promise<void>((resolve) => setTimeout(resolve, 5))
  })
}
main()
`)
	if got != "timer true\n" {
		t.Errorf("got %q", got)
	}
}

func TestDIInterfaceInferenceInjectAllAndContextual(t *testing.T) {
	got := diRun(t, `
interface Logger { log(s: string): void }
interface Plugin { name(): string }
@singleton() class FileLogger implements Logger { log(s: string): void { console.log("file", s) } }
@singleton() class ConsoleLogger implements Logger { log(s: string): void { console.log("console", s) } }
@injectable() class PA implements Plugin { name(): string { return "A" } }
@injectable() class PB implements Plugin { name(): string { return "B" } }
@injectable() class Host { constructor(@injectAll(Plugin) public ps: Plugin[], @inject(FileLogger) public l: Logger, @inject("PORT") public port: number) {} }
@injectable() class Other { constructor(public l: Logger) {} }
container.register<number>("PORT", { useValue: 80 })
const h = container.resolve(Host)
console.log(h.ps.length, h.ps[0].name(), h.ps[1].name(), h.port)
h.l.log("x")
container.when(Other).needs(Logger).give({ useClass: ConsoleLogger })
container.resolve(Other).l.log("y")
`)
	if want := "2 A B 80\nfile x\nconsole y\n"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestDIProvidersAndContainerAPI(t *testing.T) {
	got := diRun(t, `
interface Logger { log(s: string): void }
class Fake implements Logger { log(s: string): void { console.log("fake", s) } }
class Real implements Logger { log(s: string): void { console.log("real", s) } }
const c = new Container()
c.register<Logger>(Logger, { useValue: new Real() })
c.register<string>("NAME", { useFactory: (r: Resolver): string => "n" })
c.register<string>("ALIAS", { useToken: "NAME" })
c.registerSingleton<number>("ONE", { useFactory: (r: Resolver): number => 1 })
c.registerInstance<boolean>("FLAG", true)
console.log(c.resolve<string>("ALIAS"), c.resolve<number>("ONE"), c.resolve<boolean>("FLAG"), c.isRegistered(Logger), c.isRegistered<string>("X"))
c.resolve(Logger).log("a")
const child = c.createChildContainer()
child.override<Logger>(Logger, { useValue: new Fake() })
child.resolve(Logger).log("b")
c.resolve(Logger).log("c")
const undo = c.swap<Logger>(Logger, { useValue: new Fake() })
c.resolve(Logger).log("d")
undo()
c.resolve(Logger).log("e")
console.log(c.call((r: Resolver): string => r.get<string>("NAME")))
c.clearInstances()
console.log(c.resolveAll(Logger).length)
`)
	if want := "n 1 true true false\nreal a\nfake b\nreal c\nfake d\nreal e\nn\n1\n"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestDIAsyncProvidersHooksAndReverseShutdown(t *testing.T) {
	got := diRun(t, `
@singleton() class Db {
  async onInit(): Promise<void> { await Promise.resolve(1); console.log("db init") }
  async onDestroy(): Promise<void> { console.log("db destroy") }
}
@singleton() class Cache { constructor(public db: Db) {} onDestroy(): void { console.log("cache destroy") } }
@singleton({ eager: true }) class Warm { onInit(): void { console.log("warm init") } onDestroy(): void { console.log("warm destroy") } }
async function main(): Promise<void> {
  container.register<string>("TOKEN", { useAsync: async (r: Resolver): Promise<string> => { await Promise.resolve(1); return "t" } })
  await container.start()
  console.log(await container.resolveAsync<string>("TOKEN"))
  const c = await container.resolveAsync(Cache)
  console.log(c.db === (await container.resolveAsync(Db)))
  await container.dispose()
  try { container.resolve(Db) } catch (e) { console.log(e.toString()) }
}
main()
`)
	want := "warm init\nt\ndb init\ntrue\ncache destroy\ndb destroy\nwarm destroy\nDiError: the container is disposed\n"
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestDIRuntimeErrorsCarryTheChain(t *testing.T) {
	got := diRun(t, `
interface Logger { log(s: string): void }
class Late implements Logger { log(s: string): void {} }
@injectable() class Svc { constructor(@inject("DB") public db: string) {} }
@injectable() class Top { constructor(public s: Svc) {} }
try { container.resolve(Top) } catch (e) { console.log(e.toString()) }
try { container.resolve<number>("NOPE") } catch (e) { console.log(e.toString()) }
container.register<Logger>(Logger, { useClass: Late })
container.register<Logger>(Logger, { useClass: Late })
container.register<string>("CYC", { useFactory: (r: Resolver): string => r.get<string>("CYC") })
try { container.resolve<string>("CYC") } catch (e) { console.log(e.toString()) }
`)
	want := "DiError: Top -> Svc -> \"DB\": no provider registered for \"DB\"\n" +
		"DiError: \"NOPE\": no provider registered for \"NOPE\"\n" +
		"DiError: \"CYC\" -> \"CYC\": circular dependency\n"
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestDIManyTransientResolutionsAreCollected(t *testing.T) {
	src := `import { injectable, container } from "tsv:di"
@injectable() class Leaf { pad: number[] = [1, 2, 3] }
@injectable() class Node { constructor(public a: Leaf, public b: Leaf) {} }
let n = 0
for (let i = 0; i < 30000; i++) { n += container.resolve(Node).a.pad.length }
console.log(n)
`
	out, errOut, code := runSrc(t, src, "--gc-stats")
	if code != 0 || out != "90000\n" {
		t.Fatalf("exit %d, out %q, err %q", code, out, errOut)
	}
	if stat(t, errOut, "collections") == 0 || stat(t, errOut, "freed") < 30000 {
		t.Errorf("transient instances were not collected: %s", errOut)
	}
	if peak := stat(t, errOut, "peak"); peak > 8<<20 {
		t.Errorf("peak %d bytes: live heap is not bounded", peak)
	}
}

func TestDIGraphErrorsAtCompileTime(t *testing.T) {
	head := "import { injectable, singleton, scoped, inject, injectAll } from \"tsv:di\"\ninterface Logger { log(s: string): void }\n"
	cases := []struct{ name, src, want string }{
		{"missing implementation", `@injectable() class S { constructor(public l: Logger) {} }
@injectable() class U { constructor(public s: S) {} }`,
			"p.tsv:3:44: U -> S -> Logger: no implementation registered for interface Logger"},
		{"ambiguity", `@injectable() class F implements Logger { log(s: string): void {} }
@injectable() class C implements Logger { log(s: string): void {} }
@injectable() class S { constructor(public l: Logger) {} }`,
			"p.tsv:5:44: S -> Logger: several implementations of Logger (F, C): use @inject(Class) or @inject(\"name\")"},
		{"cycle", `@injectable() class A { constructor(public b: B) {} }
@injectable() class B { constructor(public c: C) {} }
@injectable() class C { constructor(public a: A) {} }`,
			"p.tsv:5:44: A -> B -> C -> A: circular dependency"},
		{"not injectable", `class Plain {}
@injectable() class A { constructor(public p: Plain) {} }`,
			"p.tsv:4:44: A -> Plain: Plain is not injectable: mark it @injectable, @singleton or @scoped, or register it with container.register"},
		{"two lifecycles", `@injectable() @singleton() class A {}`,
			"p.tsv:3:15: a class takes one of @injectable, @singleton and @scoped, not both @injectable and @singleton"},
		{"scoped eager", `@injectable({ lifecycle: "scoped", scope: "r", eager: true }) class A {}`,
			"p.tsv:3:1: a scoped class cannot be eager: its instance belongs to a scope that does not exist yet"},
		{"inject without injectable", `class A { constructor(@inject("X") public x: string) {} }`,
			"p.tsv:3:43: @inject only works on a class marked @injectable, @singleton or @scoped"},
		{"injectAll type", `interface P { n(): string }
@injectable() class A { constructor(@injectAll(P) public x: P) {} }`,
			"p.tsv:4:58: parameter x of A must be typed P[] to take @injectAll(P), found P"},
		{"rest constructor", `@injectable() class A { constructor(...xs: string[]) {} }`,
			"p.tsv:3:40: the constructor of A cannot take a rest parameter: the container resolves each parameter as a dependency"},
		{"primitive without inject", `@injectable() class A { constructor(public port: number) {} }`,
			"p.tsv:3:44: cannot inject parameter port of A of type number: only a class or an interface is resolved by its type; name it with @inject(\"name\")"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "p.tsv")
			if err := os.WriteFile(path, []byte(head+tc.src+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			_, errOut, code := tsv(t, "run", path)
			if code == 0 || !strings.Contains(errOut, tc.want) {
				t.Errorf("exit %d, stderr %q, want it to contain %q", code, errOut, tc.want)
			}
		})
	}
}

func TestRunDIExample(t *testing.T) {
	want := strings.Join([]string{
		"[console] request 1 asks for 1",
		"user-1",
		"[file] audit 1: show 1",
		"[console] request 2 asks for 2",
		"user-2",
		"[file] audit 2: show 2",
		"true",
		"console logger closed",
	}, "\n") + "\n"
	if got := runOK(t, "run", "examples/di.tsv"); got != want {
		t.Errorf("di output:\n got %q\nwant %q", got, want)
	}
	out := filepath.Join(t.TempDir(), "d.tsvc")
	runOK(t, "build", "examples/di.tsv", "-o", out)
	if got := runOK(t, "run", out); got != want {
		t.Errorf("di from bytecode:\n got %q\nwant %q", got, want)
	}
	if dis := runOK(t, "disasm", out); !strings.Contains(dis, "provider singleton") || !strings.Contains(dis, "dep[0] interface UserRepo") {
		t.Errorf("disasm lacks the providers table:\n%s", dis)
	}
}

func TestDIReviewFixes(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"closure assignment in user code does not cancel di narrowing", `
@singleton() class Q { onDestroy(): void {} }
let d = 0
const gg = (): void => { d = 1 }
console.log(container.resolve(Q) === container.resolve(Q))`, "true\n"},
		{"concurrent resolveAsync builds one singleton", `
let n = 0
@singleton() class Db { id: number = ++n
  async onInit(): Promise<void> { await Promise.resolve(1) }
  onDestroy(): void { console.log("destroy", this.id) } }
async function main(): Promise<void> {
  const r = await Promise.all([container.resolveAsync(Db), container.resolveAsync(Db)])
  console.log(r[0].id, r[1].id, container.resolve(Db).id)
  await container.dispose()
}
main()`, "1 1 1\ndestroy 1\n"},
		{"a failed onInit is not cached", `
let n = 0
@singleton() class Db { id: number = ++n
  async onInit(): Promise<void> { if (this.id === 1) { throw new Error("boom") } } }
async function main(): Promise<void> {
  try { await container.resolveAsync(Db) } catch (e) { console.log("failed") }
  console.log((await container.resolveAsync(Db)).id)
}
main()`, "failed\n2\n"},
		{"a child dispose leaves the parent's singleton alone", `
@singleton() class Db { open: boolean = true
  onDestroy(): void { this.open = false; console.log("Db destroyed") } }
async function main(): Promise<void> {
  const child = container.createChildContainer()
  const d = child.resolve(Db)
  await child.dispose()
  console.log(container.resolve(Db) === d, container.resolve(Db).open)
}
main()`, "true true\n"},
		{"registering an interface replaces its static implementations", `
interface Logger { log(s: string): void }
@injectable() class L1 implements Logger { log(s: string): void { console.log("L1", s) } }
class L2 implements Logger { log(s: string): void { console.log("L2", s) } }
container.register<Logger>(Logger, { useValue: new L2() })
container.resolve(Logger).log("x")
console.log(container.resolveAll(Logger).length)`, "L2 x\n2\n"},
		{"a class is registered before its declaration runs", `
@injectable() class A { constructor(public b: B) {} }
console.log(container.resolve(A).b.v)
@injectable() class B { v: number = 1 }`, "1\n"},
		{"a class token where its interface is expected", `
interface Logger { log(s: string): void }
@injectable() class L1 implements Logger { log(s: string): void { console.log("L1", s) } }
container.resolve<Logger>(L1).log("x")`, "L1 x\n"},
		{"the expected type flows into a provider literal", `
interface Logger { log(s: string): void }
class Fake implements Logger { log(s: string): void { console.log("fake", s) } }
container.override(Logger, { useValue: new Fake() })
container.resolve(Logger).log("a")`, "fake a\n"},
		{"a nested scope does not hide the outer one", `
@scoped("req") class R { id: number = 1 }
async function main(): Promise<void> {
  await container.scope("req", async (): Promise<void> => {
    const r = container.resolve(R)
    await container.scope("tx", async (): Promise<void> => { console.log(container.resolve(R) === r) })
  })
}
main()`, "true\n"},
		{"a transient is destroyed with its scope", `
@injectable() class T { onDestroy(): void { console.log("T destroyed") } }
async function main(): Promise<void> {
  await container.scope("s", async (): Promise<void> => { container.resolve(T) })
  console.log("after")
}
main()`, "T destroyed\nafter\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := diRun(t, tc.src); got != tc.want {
				t.Errorf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestDIReviewCompileErrors(t *testing.T) {
	head := "import { injectable, singleton, scoped, container } from \"tsv:di\"\n"
	cases := []struct{ name, src, want string }{
		{"register a supertype under a subclass token", `class Animal {}
@injectable() class Dog extends Animal {}
container.register<Animal>(Dog, { useValue: new Animal() })`,
			"p.tsv:4:28: a provider registered under Dog must give a Dog, not a Animal"},
		{"singleton on a scoped class", `@scoped("r") class S {}
@singleton() class A { constructor(public s: S) {} }`,
			"p.tsv:3:43: A is a singleton and depends on the scoped S"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "p.tsv")
			if err := os.WriteFile(path, []byte(head+tc.src+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			_, errOut, code := tsv(t, "run", path)
			if code == 0 || !strings.Contains(errOut, tc.want) {
				t.Errorf("exit %d, stderr %q, want it to contain %q", code, errOut, tc.want)
			}
		})
	}
}

func TestDICallNeedsNoResolverImport(t *testing.T) {
	out, errOut, code := runSrc(t, "import { container } from \"tsv:di\"\nconsole.log(container.call((r) => 5))\n")
	if code != 0 || out != "5\n" {
		t.Fatalf("exit %d, %q, %q", code, out, errOut)
	}
}

// An EventEmitter<E> parameter needs no registration: the container gives its
// own emitter of E, the one @OnEvent<E> handlers are subscribed to; a child
// container shares it, and useEvents replaces it.
func TestDIInjectsTheContainerEmitter(t *testing.T) {
	got := diRun(t, `import { EventEmitter, OnEvent } from "tsv:events"
interface Ev { ping: (n: number) => void }
interface Other { pong: () => void }
@singleton() class Handler { @OnEvent<Ev>("ping") got(n: number): void { console.log("got", n) } }
@injectable() class Svc {
  constructor(public bus: EventEmitter<Ev>, public h: Handler, public other: EventEmitter<Other> | null) {}
}
const s = container.resolve(Svc)
s.bus.emit("ping", 1)
console.log(s.bus === container.events<Ev>(), s.other === container.events<Other>())
console.log(container.createChildContainer().resolve(Svc).bus === s.bus)
const mine = new EventEmitter<Ev>()
const child = container.createChildContainer()
child.useEvents<Ev>(mine)
console.log(child.resolve(Svc).bus === mine)
`)
	if want := "got 1\ntrue true\ntrue\ntrue\n"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
}
