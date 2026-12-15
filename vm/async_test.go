package vm_test

import (
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
)

// runAsync compiles src and runs it on a virtual clock, so no test sleeps.
// Expected outputs are what Node prints for the same program.
func runAsync(t *testing.T, src string, budget int, gcEvery bool) (string, string, error) {
	t.Helper()
	p, err := compiler.Build(src, "t.tsv")
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	var out, errOut strings.Builder
	m, err := vm.New(p, &out, &errOut)
	if err != nil {
		t.Fatal(err)
	}
	m.SetClock(vm.NewVirtualClock())
	if budget > 0 {
		m.SetStepBudget(budget)
	}
	if gcEvery {
		m.SetGCThreshold(1)
	}
	runErr := m.Run()
	m.Flush()
	return out.String(), errOut.String(), runErr
}

func wantOut(t *testing.T, src, want string) {
	t.Helper()
	for _, c := range []struct {
		name   string
		budget int
		gc     bool
	}{{"default", 0, false}, {"budget 7", 7, false}, {"gc on every allocation", 0, true}} {
		got, _, err := runAsync(t, src, c.budget, c.gc)
		if err != nil {
			t.Fatalf("%s: %v\noutput: %q", c.name, err, got)
		}
		if got != want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, want)
		}
	}
}

// Owner decision 1: an async function runs up to its first await on the
// caller's fiber.
func TestAsyncRunsSynchronouslyUntilFirstAwait(t *testing.T) {
	wantOut(t, `
async function f(): Promise<void> {
  console.log("b")
  await Promise.resolve(0)
  console.log("d")
}
console.log("a")
f()
console.log("c")
`, "a\nb\nc\nd\n")
}

// Owner decision 2: microtasks run before timers, even setTimeout(0).
func TestMicrotasksBeforeTimers(t *testing.T) {
	wantOut(t, `
setTimeout(() => console.log("t"), 0)
await Promise.resolve(0)
console.log("p")
`, "p\nt\n")
}

func TestPromiseThenOrderMatchesNode(t *testing.T) {
	wantOut(t, `
setTimeout(() => console.log("timeout"), 0)
Promise.resolve(1).then((v: number): void => console.log("then", v))
async function f(): Promise<void> { console.log("f start"); await Promise.resolve(0); console.log("f end") }
f()
console.log("sync")
`, "f start\nsync\nthen 1\nf end\ntimeout\n")
}

func TestPromiseInspect(t *testing.T) {
	wantOut(t, `
const p = new Promise<number>((resolve, reject) => { })
console.log(p)
console.log(Promise.resolve(1))
const r = Promise.reject(new Error("x"))
console.log(r)
r.catch((e: Error): number => 0)
`, "Promise { <pending> }\nPromise { 1 }\nPromise { <rejected> Error: x }\n")
}

func TestAwaitRejectionThrowsAtTheAwaitSite(t *testing.T) {
	wantOut(t, `
async function bad(): Promise<number> { throw new Error("no") }
async function main(): Promise<void> {
  try { await bad() } catch (e) { console.log("caught", e.message) } finally { console.log("finally") }
}
main()
`, "caught no\nfinally\n")
}

func TestAwaitInLoopAndAcrossFinally(t *testing.T) {
	wantOut(t, `
async function step(n: number): Promise<number> { await Promise.resolve(0); return n * 2 }
async function main(): Promise<void> {
  let total = 0
  for (let i = 1; i <= 3; i++) {
    try {
      total += await step(i)
      if (i === 2) { continue }
      console.log("i", i)
    } finally {
      console.log("fin", i, await step(10))
    }
  }
  console.log("total", total)
}
main()
`, "i 1\nfin 1 20\nfin 2 20\ni 3\nfin 3 20\ntotal 12\n")
}

func TestAsyncMapWithPromiseAll(t *testing.T) {
	wantOut(t, `
function sleep(ms: number): Promise<void> {
  return new Promise<void>((resolve, reject) => { setTimeout(() => resolve(), ms) })
}
const xs = [3, 1, 2].map(async (n: number): Promise<number> => { await sleep(n * 10); console.log("woke", n); return n * n })
console.log(xs.length)
console.log(await Promise.all(xs))
`, "3\nwoke 1\nwoke 2\nwoke 3\n[ 9, 1, 4 ]\n")
}

func TestTimersFireInDueOrderAndClear(t *testing.T) {
	wantOut(t, `
setTimeout(() => console.log("c"), 30)
setTimeout(() => console.log("a"), 10)
const dead = setTimeout(() => console.log("never"), 20)
setTimeout(() => console.log("b"), 20)
clearTimeout(dead)
let n = 0
let iv: Timeout | null = null
iv = setInterval(() => { n++; console.log("tick", n); if (n === 3) { clearInterval(iv) } }, 12)
`, "a\ntick 1\nb\ntick 2\nc\ntick 3\n")
}

func TestPromiseCombinators(t *testing.T) {
	wantOut(t, `
function later(v: number, ms: number): Promise<number> {
  return new Promise<number>((resolve, reject) => { setTimeout(() => resolve(v), ms) })
}
function fail(ms: number): Promise<number> {
  return new Promise<number>((resolve, reject) => { setTimeout(() => reject(new Error("e" + String(ms))), ms) })
}
console.log(await Promise.all([later(1, 20), later(2, 10)]))
console.log(await Promise.race([later(1, 20), later(2, 10)]))
console.log(await Promise.any([fail(5), later(7, 15)]))
const s = await Promise.allSettled([later(1, 1), fail(2)])
console.log(s)
try { await Promise.any([fail(1), fail(2)]) } catch (e) { console.log(e.name, e.message) }
const mixed = await Promise.all([later(1, 1), Promise.resolve("s")])
console.log(mixed[0] + 1, String(mixed[1]) + "!")
`, // Node wraps the settled array over several lines; this VM prints one.
		"[ 1, 2 ]\n2\n7\n[ { status: 'fulfilled', value: 1 }, { status: 'rejected', reason: [Error: e2] } ]\n"+
			"AggregateError All promises were rejected\n2 s!\n")
}

// allSettled reads each promise only after all settled, keeping input order.
func TestPromiseAllSettledKeepsInputOrder(t *testing.T) {
	wantOut(t, `
const late = new Promise<number>((resolve, reject) => { setTimeout(() => resolve(3), 10) })
const s = await Promise.allSettled([Promise.resolve(1), Promise.reject<number>(new Error("two")), late])
console.log(s)
console.log(await Promise.allSettled<number>([]))
`, "[ { status: 'fulfilled', value: 1 }, { status: 'rejected', reason: [Error: two] }, { status: 'fulfilled', value: 3 } ]\n[]\n")
}

func TestThenCatchFinally(t *testing.T) {
	wantOut(t, `
const p = Promise.resolve(2).then((v: number): number => v * 3).then((v: number): string => "v=" + String(v))
console.log(await p)
const q = Promise.reject(new Error("bad")).catch((e: Error): number => 42)
console.log(await q)
const r = Promise.resolve(1).finally(() => console.log("cleanup"))
console.log(await r)
const chained = Promise.resolve(1).then((v: number): Promise<number> => Promise.resolve(v + 1))
console.log(await chained)
`, "v=6\n42\ncleanup\n1\n2\n")
}

func TestResolveWithPromiseAdoptsState(t *testing.T) {
	wantOut(t, `
async function inner(): Promise<number> { await Promise.resolve(0); return 5 }
async function outer(): Promise<number> { return inner() }
console.log(await outer())
`, "5\n")
}

func TestStepBudgetDoesNotChangeResults(t *testing.T) {
	src := `
async function worker(name: string, n: number): Promise<void> {
  let s = 0
  for (let i = 0; i < n; i++) { s += i }
  console.log(name, s)
}
worker("a", 300)
worker("b", 100)
console.log("main")
`
	base, _, err := runAsync(t, src, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []int{1, 3, 50, 100000} {
		if got, _, err := runAsync(t, src, b, false); err != nil || got != base {
			t.Errorf("budget %d: %q (%v), want %q", b, got, err, base)
		}
	}
}

// A macrotask runs to completion: YIELD never lets a timer or a microtask in,
// so a loop never sees a timer's write and narrowing stays sound.
func TestLoopRunsToCompletionBeforeTimersAndMicrotasks(t *testing.T) {
	wantOut(t, `
setTimeout(() => console.log("timer"), 0)
Promise.resolve().then(() => console.log("micro"))
let flag = false
setTimeout(() => { flag = true }, 0)
let seen = 0
for (let i = 0; i < 100000; i++) { if (flag) { seen++ } }
console.log("loop", seen)
`, "loop 0\nmicro\ntimer\n")
	wantOut(t, `
let g: string | null = "abc"
setTimeout(() => { g = null }, 0)
let total = 0
if (g !== null) { for (let i = 0; i < 200000; i++) { total += g.length } }
console.log(total)
`, "600000\n")
}

// Promise.reject is a Promise<never>; a catch callback that returns void works.
func TestCatchOnRejectedPromiseWithVoidCallback(t *testing.T) {
	wantOut(t, `
const p = Promise.reject(new Error("x"))
p.catch((e: Error) => { console.log("got", e.message) })
`, "got x\n")
}

func TestDeadlockBetweenTwoFibers(t *testing.T) {
	_, _, err := runAsync(t, `
const a = new Promise<number>((resolve, reject) => { })
const b = new Promise<number>((resolve, reject) => { })
async function one(): Promise<number> { return await b }
async function two(): Promise<number> { return await a }
one()
two()
console.log(await a)
`, 0, false)
	d, ok := err.(*vm.Deadlock)
	if !ok {
		t.Fatalf("want a deadlock, got %v", err)
	}
	for _, want := range []string{"fiber #1 (entry) awaiting a promise created at <module> (t.tsv:2)", "fiber #2", "fiber #3", "at one (t.tsv:4)", "at two (t.tsv:5)"} {
		if !strings.Contains(d.Report, want) {
			t.Errorf("report lacks %q:\n%s", want, d.Report)
		}
	}
}

func TestUnhandledRejectionInANonEntryFiber(t *testing.T) {
	out, _, err := runAsync(t, `
async function bad(): Promise<void> { throw new Error("in fiber") }
setTimeout(() => { bad() }, 1)
setTimeout(() => console.log("not reached"), 50)
`, 0, false)
	if err == nil || !strings.Contains(err.Error(), "Uncaught Error: in fiber") || !strings.Contains(err.Error(), "at bad (t.tsv:2)") {
		t.Fatalf("got %v", err)
	}
	if out != "" {
		t.Errorf("output %q", out)
	}
}

func TestHandledRejectionIsNotReported(t *testing.T) {
	wantOut(t, `
async function bad(): Promise<void> { throw new Error("x") }
const p = bad()
await Promise.resolve(0)
try { await p } catch (e) { console.log("late", e.message) }
`, "late x\n")
}

func TestTrapInsideAFiberRejectsItsPromise(t *testing.T) {
	wantOut(t, `
async function oops(): Promise<number> {
  const xs: number[] = []
  await Promise.resolve(0)
  return xs[3]
}
try { await oops() } catch (e) { console.log(e.name, e.message) }
console.log("still running")
`, "RangeError index 3 is out of range for an array of length 0\nstill running\n")
}

func TestStackTraceThroughAwait(t *testing.T) {
	_, _, err := runAsync(t, `
async function inner(): Promise<number> { await Promise.resolve(1); throw new Error("x") }
async function middle(): Promise<number> { return await inner() }
async function outer(): Promise<number> { return await middle() }
outer()
`, 0, false)
	want := "Uncaught Error: x\n    at inner (t.tsv:2)\n    at async middle (t.tsv:3)\n    at async outer (t.tsv:4)"
	if err == nil || err.Error() != want {
		t.Fatalf("got %v\nwant %s", err, want)
	}
}

func TestGCWithSuspendedFibers(t *testing.T) {
	got, _, err := runAsync(t, `
class Box { constructor(public v: number[]) {} }
async function hold(n: number, ms: number): Promise<number> {
  const b = new Box([n, n + 1])
  const junk: string[] = []
  await new Promise<void>((resolve, reject) => { setTimeout(() => resolve(), ms) })
  for (let i = 0; i < 50; i++) { junk.push("x" + String(i)) }
  return b.v[0] + b.v[1] + junk.length
}
const ps = [hold(1, 30), hold(2, 20), hold(3, 10)]
let churn = 0
for (let i = 0; i < 2000; i++) { const t = [i, i]; churn += t.length }
console.log(churn, await Promise.all(ps))
`, 0, true)
	if err != nil || got != "4000 [ 53, 55, 57 ]\n" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestNarrowingIsDroppedAcrossAwait(t *testing.T) {
	_, err := compiler.Build(`
let g: string | null = "x"
async function f(): Promise<number> {
  if (g !== null) {
    await Promise.resolve(0)
    return g.length
  }
  return 0
}
`, "t.tsv")
	if err == nil || !strings.Contains(err.Error(), "possibly null") {
		t.Fatalf("got %v", err)
	}
}

func TestAsyncCompileErrors(t *testing.T) {
	cases := []struct{ src, want string }{
		{"function f(): number { return await Promise.resolve(1) }", "t.tsv:1:31: 'await' is only allowed in an async function or at the top level of the module"},
		{"async function f(): number { return 1 }", "t.tsv:1:21: an async function must return a Promise: declare its return type as 'Promise<number>', not 'number'"},
		{"const x = await 5", "t.tsv:1:17: 'await' expects a Promise, found number"},
		{"const p: Promise<Promise<number>> = Promise.resolve(1)", "t.tsv:1:18: a Promise cannot hold a Promise: 'Promise<Promise<number>>' is 'Promise<number>'"},
		{"const p = new Promise((resolve, reject) => { })", "t.tsv:1:15: cannot infer the type of the Promise; write 'new Promise<T>(...)'"},
	}
	for _, c := range cases {
		_, err := compiler.Build(c.src, "t.tsv")
		if err == nil || err.Error() != c.want {
			t.Errorf("%s:\n got %v\nwant %s", c.src, err, c.want)
		}
	}
}
