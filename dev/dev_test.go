package dev

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
)

// syncBuf is a writer the program's goroutine and the test both touch.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// project is a temp directory with an entry file and a session over it.
type project struct {
	t           *testing.T
	dir         string
	out, status *syncBuf
	s           *Session
}

func newProject(t *testing.T, files map[string]string, mod func(*Config)) *project {
	t.Helper()
	dir := t.TempDir()
	p := &project{t: t, dir: dir, out: &syncBuf{}, status: &syncBuf{}}
	for name, src := range files {
		p.write(name, src)
	}
	cfg := Config{Entry: filepath.Join(dir, "main.tsv"), Stdout: p.out, Stderr: p.out, Status: p.status,
		Debounce: 20 * time.Millisecond, Poll: 5 * time.Millisecond, Grace: time.Second}
	if mod != nil {
		mod(&cfg)
	}
	p.s = New(cfg)
	t.Cleanup(p.s.Stop)
	return p
}

func (p *project) write(name, src string) {
	p.t.Helper()
	if err := os.WriteFile(filepath.Join(p.dir, name), []byte(src), 0o644); err != nil {
		p.t.Fatal(err)
	}
}

// waitFor polls until the buffer holds want, or fails after a deadline.
func waitFor(t *testing.T, b *syncBuf, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(b.String(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %q in:\n%s", want, b.String())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// ticker is a program that prints label() and a counter every 10 ms.
const tickerMain = `import { label } from "./lib.tsv"
let counter = 0
function tick(): void { counter++; console.log(label() + ":" + String(counter)) }
setInterval(tick, 10)
`

func lib(body string) string { return "export function label(): string { return " + body + " }\n" }

func TestBodyChangeAppliesLiveAndKeepsState(t *testing.T) {
	p := newProject(t, map[string]string{"main.tsv": tickerMain, "lib.tsv": lib(`"one"`)}, nil)
	p.s.Start()
	waitFor(t, p.out, "one:3")
	p.write("lib.tsv", lib(`"two"`))
	ev := p.s.Apply()
	if ev.Kind != Reloaded || ev.Text != "reloaded lib.tsv: 1 function" {
		t.Fatalf("got %v %q", ev.Kind, ev.Text)
	}
	// The counter global was not reset: the next line continues the count.
	waitFor(t, p.out, "two:")
	out := p.out.String()
	i := strings.Index(out, "two:")
	var before, after int
	if _, err := sscan(out[:i], "one:", &before); err != nil {
		t.Fatal(err)
	}
	if _, err := sscan(out[i:], "two:", &after); err != nil || after != before+1 {
		t.Fatalf("counter went from %d to %d (%v):\n%s", before, after, err, out)
	}
	if strings.Contains(p.status.String(), "restarting") {
		t.Errorf("a body change restarted:\n%s", p.status.String())
	}
}

// sscan reads the integer after the last prefix in s.
func sscan(s, prefix string, n *int) (int, error) {
	i := strings.LastIndex(s, prefix)
	*n = 0
	for _, c := range s[i+len(prefix):] {
		if c < '0' || c > '9' {
			break
		}
		*n = *n*10 + int(c-'0')
	}
	return *n, nil
}

func TestActiveFrameFinishesOnOldCode(t *testing.T) {
	src := `function sleep(ms: number): Promise<void> {
  return new Promise<void>((resolve, reject) => { setTimeout(() => resolve(), ms) })
}
async function job(): Promise<void> {
  console.log("start")
  await sleep(150)
  console.log("end-old")
}
function again(): void { console.log("call-old") }
setTimeout(() => again(), 400)
job()
`
	p := newProject(t, map[string]string{"main.tsv": src}, nil)
	p.s.Start()
	waitFor(t, p.out, "start")
	p.write("main.tsv", strings.ReplaceAll(src, "-old", "-new"))
	if ev := p.s.Apply(); ev.Kind != Reloaded {
		t.Fatalf("got %v %q", ev.Kind, ev.Text)
	}
	waitFor(t, p.out, "call-new")
	if out := p.out.String(); !strings.Contains(out, "end-old") || strings.Contains(out, "end-new") {
		t.Errorf("the suspended frame did not finish on its old code:\n%s", out)
	}
}

func TestTypeErrorKeepsTheRunningVersion(t *testing.T) {
	p := newProject(t, map[string]string{"main.tsv": tickerMain, "lib.tsv": lib(`"one"`)}, nil)
	p.s.Start()
	waitFor(t, p.out, "one:2")
	p.write("lib.tsv", lib(`3`))
	ev := p.s.Apply()
	if ev.Kind != Rejected || !strings.Contains(ev.Text, "type error, keeping the running version") ||
		!strings.Contains(ev.Text, "lib.tsv:1:") {
		t.Fatalf("got %v %q", ev.Kind, ev.Text)
	}
	n := strings.Count(p.out.String(), "one:")
	waitFor(t, p.out, fmt.Sprintf("one:%d", n+2))
	if strings.Contains(p.status.String(), "restarting") {
		t.Errorf("a type error restarted:\n%s", p.status.String())
	}
	// Fixing it applies against the version still running.
	p.write("lib.tsv", lib(`"fixed"`))
	if ev := p.s.Apply(); ev.Kind != Reloaded {
		t.Fatalf("got %v %q", ev.Kind, ev.Text)
	}
	waitFor(t, p.out, "fixed:")
}

func TestRestartCases(t *testing.T) {
	const user = `class User { name: string
  constructor(n: string) { this.name = n }
  hi(): string { return "hi " + this.name } }
const u = new User("ana")
setInterval(() => console.log(u.hi()), 10)
`
	for name, c := range map[string]struct{ from, to, why string }{
		"field added": {user, strings.Replace(user, "class User { name: string", "class User { name: string\n  email: string = \"\"", 1),
			`class User changed its fields (added "email")`},
		"signature": {"function f(a: number): number { return a }\nsetInterval(() => console.log(f(1)), 10)\n",
			"function f(a: number, b: number): number { return a + b }\nsetInterval(() => console.log(f(1, 2)), 10)\n",
			"function f changed its signature"},
		"global type": {"let g: number = 1\nsetInterval(() => console.log(g), 10)\n",
			"let g: string = \"x\"\nsetInterval(() => console.log(g), 10)\n", `global "g" changed its type`},
		"module code": {"console.log(\"a\")\nsetInterval(() => {}, 10)\n", "console.log(\"b\")\nsetInterval(() => {}, 10)\n",
			"the top-level code of main.tsv changed"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t, map[string]string{"main.tsv": c.from}, nil)
			p.s.Start()
			waitFor(t, p.out, "\n")
			p.write("main.tsv", c.to)
			ev := p.s.Apply()
			if ev.Kind != Restarted && ev.Kind != Rejected {
				t.Fatalf("got %v %q", ev.Kind, ev.Text)
			}
			waitFor(t, p.status, "restarting: "+c.why)
		})
	}
}

func TestConfigAndManifestChangesRestart(t *testing.T) {
	for _, name := range []string{"tsv.config.json", "tsv.package.json"} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t, map[string]string{"main.tsv": tickerMain, "lib.tsv": lib(`"one"`), name: "{}"}, nil)
			p.s.Start()
			waitFor(t, p.out, "one:1")
			ev := p.s.Handle([]string{filepath.Join(p.dir, name)})
			if ev.Kind != Restarted || !strings.Contains(p.status.String(), "restarting: "+name+" changed") {
				t.Fatalf("got %v %q\n%s", ev.Kind, ev.Text, p.status.String())
			}
			waitFor(t, p.out, "one:1")
		})
	}
}

func TestEnvFileChangeRestartsWithTheNewValue(t *testing.T) {
	const src = `console.log("env=" + String(process.env.get("MODE")))
setInterval(() => {}, 10)
`
	var envPath string
	p := newProject(t, map[string]string{"main.tsv": src, ".env": "MODE=a\n"}, func(c *Config) {
		envPath = filepath.Join(filepath.Dir(c.Entry), ".env")
		c.EnvFiles = []string{envPath}
		c.Perms = vm.AllowAll()
	})
	p.s.Start()
	waitFor(t, p.out, "env=a")
	p.write(".env", "MODE=b\n")
	ev := p.s.Handle([]string{envPath})
	if ev.Kind != Restarted || !strings.Contains(p.status.String(), "restarting: .env changed") {
		t.Fatalf("got %v %q", ev.Kind, ev.Text)
	}
	waitFor(t, p.out, "env=b")
}

const diMain = `import { singleton, container } from "tsv:di"
@singleton() class Counter {
  n: number = 0
  next(): number { this.n++; return this.n }
  label(): string { return "old" }
}
const c = container.resolve(Counter)
setInterval(() => console.log(c.label() + ":" + String(c.next())), 10)
`

func TestDIMethodChangeKeepsTheSingleton(t *testing.T) {
	p := newProject(t, map[string]string{"main.tsv": diMain}, nil)
	p.s.Start()
	waitFor(t, p.out, "old:2")
	p.write("main.tsv", strings.Replace(diMain, `"old"`, `"new"`, 1))
	if ev := p.s.Apply(); ev.Kind != Reloaded {
		t.Fatalf("got %v %q", ev.Kind, ev.Text)
	}
	waitFor(t, p.out, "new:")
	out := p.out.String()
	var before, after int
	i := strings.Index(out, "new:")
	sscan(out[:i], "old:", &before)
	sscan(out[i:], "new:", &after)
	if after != before+1 {
		t.Errorf("the singleton was rebuilt: %d then %d\n%s", before, after, out)
	}
}

func TestDIConstructorChangeRestarts(t *testing.T) {
	p := newProject(t, map[string]string{"main.tsv": diMain}, nil)
	p.s.Start()
	waitFor(t, p.out, "old:1")
	p.write("main.tsv", strings.Replace(diMain, "n: number = 0", "n: number = 100", 1))
	p.s.Apply()
	waitFor(t, p.status, "restarting: ")
	waitFor(t, p.out, "old:101")
}

func TestHTTPServerSurvivesABodyReload(t *testing.T) {
	const src = `function reply(): string { return "one" }
const server = serve({ port: 0 }, async (req: Request): Promise<Response> => new Response(reply()))
setInterval(async (): Promise<void> => {
  const r = await fetch("http://127.0.0.1:" + String(server.port) + "/")
  console.log("got " + await r.text() + " " + String(server.port))
}, 20)
`
	p := newProject(t, map[string]string{"main.tsv": src}, func(c *Config) {
		c.Perms = vm.Permissions{Net: []string{"127.0.0.1"}}
	})
	p.s.Start()
	waitFor(t, p.out, "got one ")
	before := p.out.String()
	port := before[strings.LastIndex(before[:strings.Index(before, "\n")], " ")+1 : strings.Index(before, "\n")]
	p.write("main.tsv", strings.Replace(src, `"one"`, `"two"`, 1))
	if ev := p.s.Apply(); ev.Kind != Reloaded {
		t.Fatalf("got %v %q", ev.Kind, ev.Text)
	}
	waitFor(t, p.out, "got two "+port)
	if strings.Contains(p.status.String(), "restarting") {
		t.Errorf("the server was restarted:\n%s", p.status.String())
	}
}

func TestSIGTERMReachesTheProgramHandlers(t *testing.T) {
	const src = `process.on("SIGTERM", () => { console.log("bye") })
setTimeout(() => console.log("late"), 150)
setInterval(() => {}, 10)
`
	p := newProject(t, map[string]string{"main.tsv": src}, func(c *Config) { c.Grace = 100 * time.Millisecond })
	p.s.Start()
	waitFor(t, p.out, "")
	p.s.Stop()
	if !strings.Contains(p.out.String(), "bye") {
		t.Errorf("the SIGTERM handler did not run:\n%s", p.out.String())
	}
}

// --- the watcher ---

func TestWatcherDebouncesAndIgnoresTouches(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.tsv"), filepath.Join(dir, "b.tsv")
	os.WriteFile(a, []byte("1"), 0o644)
	os.WriteFile(b, []byte("1"), 0o644)
	w := NewWatcher(100 * time.Millisecond)
	w.Set([]string{a, b})
	now := time.Now()
	if got := w.Poll(now); got != nil {
		t.Fatalf("nothing changed, got %v", got)
	}
	// A touch with the same content is not a change.
	later := now.Add(time.Hour)
	os.Chtimes(a, later, later)
	if got := w.Poll(now.Add(time.Second)); got != nil {
		t.Fatalf("a touch is not a change, got %v", got)
	}
	os.WriteFile(a, []byte("22"), 0o644)
	if got := w.Poll(now.Add(2 * time.Second)); got != nil {
		t.Fatalf("reported before the debounce: %v", got)
	}
	os.WriteFile(b, []byte("333"), 0o644) // a second edit restarts the quiet period
	if got := w.Poll(now.Add(2*time.Second + 60*time.Millisecond)); got != nil {
		t.Fatalf("reported during the burst: %v", got)
	}
	got := w.Poll(now.Add(2*time.Second + 200*time.Millisecond))
	if len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatalf("got %v, want both files once", got)
	}
	if got := w.Poll(now.Add(10 * time.Second)); got != nil {
		t.Fatalf("reported twice: %v", got)
	}
	os.Remove(b)
	if got := w.Poll(now.Add(20 * time.Second)); got != nil {
		t.Fatalf("deleted file reported before the debounce: %v", got)
	}
	if got := w.Poll(now.Add(21 * time.Second)); len(got) != 1 || got[0] != b {
		t.Fatalf("got %v, want the deleted file", got)
	}
}

func TestRunWithTheRealWatcher(t *testing.T) {
	p := newProject(t, map[string]string{"main.tsv": tickerMain, "lib.tsv": lib(`"one"`)}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.s.Run(ctx) }()
	waitFor(t, p.out, "one:2")
	p.write("lib.tsv", lib(`"two"`))
	waitFor(t, p.status, "reloaded lib.tsv: 1 function")
	waitFor(t, p.out, "two:")
	p.write("lib.tsv", lib(`7`))
	waitFor(t, p.status, "type error, keeping the running version")
	p.write("tsv.config.json", "{}")
	waitFor(t, p.status, "restarting: tsv.config.json changed")
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop on cancel")
	}
}

// reloadCase starts from, waits for the first output, writes to and reports
// the result of Apply.
func reloadCase(t *testing.T, from, to, first string) (*project, Event) {
	t.Helper()
	p := newProject(t, map[string]string{"main.tsv": from}, nil)
	p.s.Start()
	waitFor(t, p.out, first)
	p.write("main.tsv", to)
	return p, p.s.Apply()
}

const sleepFn = "function sleep(ms: number): Promise<void> {\n  return new Promise<void>((resolve, reject) => { setTimeout(() => resolve(), ms) })\n}\n"

// A frame suspended across a reload resumes on its old code, so its
// MAKE_CLOSURE must still reach the old nested body (B1).
func TestSuspendedFrameMakesItsOldClosure(t *testing.T) {
	cases := map[string]struct{ from, to, want string }{
		"swapped consts": {
			sleepFn + "async function work(): Promise<void> {\n  const s: string = \"hello\"\n  const a: number = 41\n  console.log(\"go\")\n  await sleep(200)\n  const f = (): void => { console.log(\"len\", s.length, \"a\", a) }\n  f()\n}\nwork()\n",
			sleepFn + "async function work(): Promise<void> {\n  const a: number = 41\n  const s: string = \"hello\"\n  console.log(\"go\")\n  await sleep(200)\n  const f = (): void => { console.log(\"len\", s.length, \"a\", a) }\n  f()\n}\nwork()\n",
			"len 5 a 41"},
		"generator": {
			"function* gen(): IterableIterator<number> {\n  yield 1\n  const inner = (x: string): number => x.length\n  console.log(\"resumed\", inner(\"abc\"))\n  yield 2\n}\nconst it = gen()\nconsole.log(it.next().value)\nsetTimeout(() => { console.log(it.next().value) }, 200)\n",
			"function* gen(): IterableIterator<number> {\n  yield 1\n  const k = 7\n  const inner = (x: string): number => x.length + k\n  console.log(\"resumed\", inner(\"abc\"))\n  yield 2\n}\nconst it = gen()\nconsole.log(it.next().value)\nsetTimeout(() => { console.log(it.next().value) }, 200)\n",
			"resumed 3"},
		"more upvalues": {
			sleepFn + "function outer(): void {\n  const a = 1\n  const b = 2\n  const mid = async (): Promise<void> => {\n    console.log(\"go\")\n    await sleep(200)\n    const g = (): number => a\n    console.log(\"g\", g())\n  }\n  mid()\n}\nouter()\n",
			sleepFn + "function outer(): void {\n  const a = 1\n  const b = 2\n  const mid = async (): Promise<void> => {\n    console.log(\"go\")\n    await sleep(200)\n    const g = (): number => a + b\n    console.log(\"g\", g())\n  }\n  mid()\n}\nouter()\n",
			"g 1"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			first := "go\n"
			if name == "generator" {
				first = "1\n"
			}
			p, ev := reloadCase(t, c.from, c.to, first)
			if ev.Kind != Reloaded {
				t.Fatalf("got %v %q", ev.Kind, ev.Text)
			}
			waitFor(t, p.out, c.want)
			if strings.Contains(p.out.String(), "runtime error") || strings.Contains(p.status.String(), "failed") {
				t.Errorf("the resumed frame broke:\n%s\n%s", p.out, p.status)
			}
		})
	}
}

// An enum whose values change has old values in the heap: restart (B2).
func TestEnumValueChangeRestarts(t *testing.T) {
	from := "enum Color { Red, Green }\nconst c: Color = Color.Green\nsetInterval(() => console.log(c), 10)\n"
	p, _ := reloadCase(t, from, strings.Replace(from, "{ Red, Green }", "{ Red = 5, Green = 6 }", 1), "\n")
	waitFor(t, p.status, "restarting: enum Color changed its members")
}

// Adding an override changes the dispatch: never "no change" (B3).
func TestOverrideAddedIsNotUnchanged(t *testing.T) {
	from := "class A { greet(): string { return \"A\" } }\nclass B extends A {}\nconst b: A = new B()\nsetInterval(() => console.log(b.greet()), 10)\n"
	to := strings.Replace(from, "class B extends A {}", "class B extends A { override greet(): string { return \"B\" } }", 1)
	p, ev := reloadCase(t, from, to, "A\n")
	if ev.Kind == Unchanged {
		t.Fatalf("reported %q", ev.Text)
	}
	waitFor(t, p.out, "B\n")
}

// A change to the top-level code of an imported file names that file.
func TestModuleCodeChangeNamesTheUserFile(t *testing.T) {
	p := newProject(t, map[string]string{
		"main.tsv": "import \"./lib.tsv\"\nsetInterval(() => {}, 10)\n",
		"lib.tsv":  "console.log(\"a\")\n",
	}, nil)
	p.s.Start()
	waitFor(t, p.out, "a\n")
	p.write("lib.tsv", "console.log(\"b\")\n")
	p.s.Apply()
	waitFor(t, p.status, "the top-level code of ")
	if s := p.status.String(); strings.Contains(s, "@std") || !strings.Contains(s, "lib.tsv changed") {
		t.Errorf("wrong file named:\n%s", s)
	}
}

func TestTypeErrorMessageIsPrintedOnce(t *testing.T) {
	p := newProject(t, map[string]string{"main.tsv": "const x: number = \"a\"\n"}, nil)
	p.s.Start()
	if n := strings.Count(p.status.String(), "nothing is running"); n != 1 {
		t.Errorf("printed %d times:\n%s", n, p.status)
	}
}

// Ctrl-C reaches the program as SIGINT, not as SIGTERM.
func TestSIGINTIsForwardedAsSIGINT(t *testing.T) {
	const src = `process.on("SIGINT", () => { console.log("got-int"); process.exit(0) })
process.on("SIGTERM", () => { console.log("got-term"); process.exit(0) })
setInterval(() => {}, 10)
console.log("up")
`
	p := newProject(t, map[string]string{"main.tsv": src}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.s.Run(ctx) }()
	waitFor(t, p.out, "up")
	p.s.SetSignal("SIGINT")
	cancel()
	<-done
	if out := p.out.String(); !strings.Contains(out, "got-int") || strings.Contains(out, "got-term") {
		t.Errorf("wrong signal:\n%s", out)
	}
}

func TestManifestPermissionChangeAppliesOnRestart(t *testing.T) {
	const src = `import * as fs from "tsv:fs"
try { fs.readFileSync("/etc/hostname", "utf8"); console.log("read ok") } catch (e) { console.log("denied") }
setInterval(() => {}, 10)
`
	man := func(perm string) string { return `{"tsv":{"permissions":` + perm + `}}` }
	p := newProject(t, map[string]string{"main.tsv": src, "tsv.package.json": man(`{}`)}, func(c *Config) {
		dir := filepath.Dir(c.Entry)
		c.Resolve = func() (vm.Permissions, string, compiler.BuildOptions, error) {
			proj, err := compiler.FindProject(dir)
			if err != nil {
				return vm.Permissions{}, "", compiler.BuildOptions{}, err
			}
			spec, err := proj.Manifest.Effective("")
			return spec.VM(), "tsv.package.json", compiler.BuildOptions{}, err
		}
	})
	p.s.Start()
	waitFor(t, p.out, "denied")
	p.write("tsv.package.json", man(`{"read": true}`))
	if ev := p.s.Handle([]string{filepath.Join(p.dir, "tsv.package.json")}); ev.Kind != Restarted {
		t.Fatalf("got %v %q", ev.Kind, ev.Text)
	}
	waitFor(t, p.out, "read ok")
	p.write("tsv.package.json", man(`{}`))
	p.s.Handle([]string{filepath.Join(p.dir, "tsv.package.json")})
	waitFor(t, p.out, "denied\nread ok\ndenied")
}

// A getter body change is live; adding or removing an accessor changes the
// class layout and restarts.
func TestAccessorChanges(t *testing.T) {
	const base = "class A { n = 1\n  get v(): number { return this.n * K } }\nconst K = 2\nconst a = new A()\nsetInterval(() => console.log(\"v=\" + String(a.v)), 10)\n"
	live := strings.Replace(base, "this.n * K", "this.n * 10", 1)
	p, ev := reloadCase(t, base, live, "v=2")
	if ev.Kind == Restarted || ev.Kind == Rejected || ev.Kind == Unchanged {
		t.Fatalf("a getter body change reported %v %q", ev.Kind, ev.Text)
	}
	waitFor(t, p.out, "v=10")
	p.s.Stop()
	added := strings.Replace(base, "get v()", "set v(x: number) { this.n = x }\n  get v()", 1)
	_, ev = reloadCase(t, base, added, "v=2")
	if ev.Kind != Restarted {
		t.Fatalf("adding a setter reported %v %q", ev.Kind, ev.Text)
	}
}

func TestAutoImportedFileAddedRestarts(t *testing.T) {
	p := newProject(t, map[string]string{"main.tsv": tickerMain, "lib.tsv": lib(`"one"`),
		"tsv.package.json": `{"tsv": {"autoImport": {"include": ["extra/*.tsv"]}}}`}, nil)
	p.s.Start()
	waitFor(t, p.out, "one:1")
	if err := os.MkdirAll(filepath.Join(p.dir, "extra"), 0o755); err != nil {
		t.Fatal(err)
	}
	p.write("extra/e.tsv", "console.log(\"extra loaded\")\n")
	ev := p.s.Poll(time.Now().Add(time.Second))
	if ev == nil || ev.Kind != Restarted || !strings.Contains(p.status.String(), "tsv.autoImport was added or removed") {
		t.Fatalf("got %v\n%s", ev, p.status.String())
	}
	waitFor(t, p.out, "extra loaded")
}
