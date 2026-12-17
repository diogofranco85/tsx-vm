package vm_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Stage 21: defer, generators, iterators, cancellation, channels, select and
// task groups. Every test runs on the virtual clock (runAsync), and wantOut
// also repeats it with a tiny step budget and a collection on every
// allocation, so a generator, a channel or an abort that is not a root fails.

func TestDeferRunsLastInFirstOutOnReturnAndThrow(t *testing.T) {
	wantOut(t, `
function f(): number {
  console.log("open")
  defer console.log("close 1")
  defer { console.log("close 2") }
  return 7
}
console.log(f())
function g(): void {
  defer console.log("cleanup")
  throw new Error("boom")
}
try { g() } catch (e) { console.log("caught", e.message) }
async function h(): Promise<void> {
  defer console.log("h done")
  await Promise.resolve(1)
  console.log("h after await")
}
h()
`, "open\nclose 2\nclose 1\n7\ncleanup\ncaught boom\nh after await\nh done\n")
}

func TestGeneratorProtocol(t *testing.T) {
	wantOut(t, `
function* echo(): Generator<string, string, string> {
  const a = yield "first"
  console.log("got", a)
  try { yield "second" } finally { console.log("fin") }
  return "bye"
}
const e = echo()
console.log(e.next(null))
console.log(e.next("hello"))
console.log(e.return("early"))
console.log(e.next(null))
const f = echo()
f.next(null)
f.next("x")
console.log(f.next(null))
function* thrower(): Generator<number, null, null> {
  try { yield 1 } catch (err) { console.log("caught", err.message); yield 99 }
}
const t = thrower()
t.next(null)
console.log(t.throw(new Error("boom")))
console.log(t.next(null))
`, "{ done: false, value: 'first' }\ngot hello\n{ done: false, value: 'second' }\nfin\n{ done: true, value: 'early' }\n{ done: true, value: 'early' }\n"+
		"got x\nfin\n{ done: true, value: 'bye' }\ncaught boom\n{ done: false, value: 99 }\n{ done: true, value: null }\n")
}

func TestGeneratorsDelegateAndAreLazy(t *testing.T) {
	wantOut(t, `
function* nat(): IterableIterator<number> {
  let i = 0
  try { while (true) { yield i; i++ } } finally { console.log("nat closed") }
}
function* take<T>(it: Iterable<T>, n: number): IterableIterator<T> {
  let k = 0
  for (const x of it) { if (k >= n) { return } yield x; k++ }
}
function* inner(): IterableIterator<number> { yield 10; yield 20 }
function* outer(): IterableIterator<number> { yield 1; yield* inner(); yield 2 }
for (const x of take<number>(nat(), 3)) { console.log(x) }
for (const x of outer()) { console.log("o", x) }
for (const x of nat()) { if (x === 1) { break } }
`, "0\n1\n2\nnat closed\no 1\no 10\no 20\no 2\nnat closed\n")
}

func TestUserIterablesAndStrings(t *testing.T) {
	wantOut(t, `
class Range {
  constructor(private n: number) {}
  iterator(): Iterator<number, null, null> { return this.gen() }
  private *gen(): Generator<number, null, null> { for (let i = 0; i < this.n; i++) { yield i } }
}
for (const x of new Range(3)) { console.log("r", x) }
for (const ch of "ab") { console.log(ch) }
let n = 0
for (const ch of "a😀b") { n = n + 1 }
console.log(n, "a😀b".length)
`, "r 0\nr 1\nr 2\na\nb\n3 4\n")
}

func TestAsyncGeneratorsWithForAwait(t *testing.T) {
	wantOut(t, `
function sleep2(ms: number): Promise<void> { return new Promise<void>((res) => { setTimeout(() => res(), ms) }) }
async function* ticks(n: number): AsyncIterableIterator<number> {
  try {
    for (let i = 0; i < n; i++) { await sleep2(10); yield i }
  } finally { console.log("ticks closed") }
}
async function main(): Promise<void> {
  for await (const t of ticks(5)) {
    console.log("tick", t)
    if (t === 1) { break }
  }
  const it = ticks(1)
  console.log(await it.next(null))
  console.log(await it.next(null))
}
main()
`, "tick 0\ntick 1\nticks closed\n{ done: false, value: 0 }\nticks closed\n{ done: true, value: null }\n")
}

func TestMapSetAndBodyAreIterable(t *testing.T) {
	wantOut(t, `
const m = new Map<string, number>()
m.set("a", 1)
m.set("b", 2)
for (const e of m) { console.log(e[0], e[1]) }
console.log(m.iterator().next(null))
const s = new Set<number>([1, 2])
for (const x of s) { console.log(x) }
console.log(m.keys(), s.values())
`, "a 1\nb 2\n{ done: false, value: [ 'a', 1 ] }\n1\n2\n[ 'a', 'b' ] [ 1, 2 ]\n")
}

func TestAbortSleepTimeoutAndAny(t *testing.T) {
	wantOut(t, `
async function main(): Promise<void> {
  const c = new AbortController()
  setTimeout(() => { c.abort() }, 50)
  try { await sleep(1000, c.signal) } catch (e) { console.log("aborted:", e.name, c.signal.aborted) }
  try { await sleep(100, AbortSignal.timeout(30)) } catch (e) { console.log(e.name) }
  const first = AbortSignal.any([new AbortController().signal, AbortSignal.timeout(10)])
  try { await sleep(100, first) } catch (e) { console.log("any:", e.name) }
  const done = AbortSignal.abort(new Error("why"))
  try { done.throwIfAborted() } catch (e) { console.log(e.message) }
  console.log(done.aborted, done.reason !== null)
}
main()
`, "aborted: AbortError true\nTimeoutError\nany: TimeoutError\nwhy\ntrue true\n")
}

func TestChannelBufferCloseAndDrain(t *testing.T) {
	wantOut(t, `
async function main(): Promise<void> {
  const ch = new Channel<number>(2, "jobs")
  await ch.send(1)
  await ch.send(2)
  console.log(ch.trySend(3), ch.size(), ch.tryReceive())
  ch.close()
  console.log(await ch.receive(), await ch.receive())
  console.log(await ch.receive(), ch.isClosed())
  try { await ch.send(9) } catch (e) { console.log(e.message) }
  const u = new Channel<string>()
  const got: string[] = []
  const reader = (async () => { for await (const v of u) { got.push(v) } })()
  await u.send("a")
  await u.send("b")
  u.close()
  await reader
  console.log(got.join(","))
}
main()
`, "false 2 1\n2 null\nnull true\nsend on closed channel jobs\na,b\n")
}

func TestSelectFairnessTimeoutAndAbort(t *testing.T) {
	wantOut(t, `
async function main(): Promise<void> {
  const a = new Channel<number>(8, "a")
  const b = new Channel<number>(8, "b")
  for (let i = 0; i < 4; i++) { a.trySend(i); b.trySend(i) }
  let fromA = 0
  let fromB = 0
  for (let i = 0; i < 6; i++) {
    const r = await select<number>([a.recv(), b.recv()])
    if (r.kind === "recv" && r.index === 0) { fromA++ } else { fromB++ }
  }
  console.log(fromA > 0, fromB > 0)
  const none = new Channel<number>()
  const r = await select<number>([none.recv(), after<number>(10)])
  console.log(r.kind)
  const c = new AbortController()
  setTimeout(() => { c.abort() }, 5)
  try { await select<number>([none.recv()], c.signal) } catch (e) { console.log(e.name) }
  const s = new Channel<number>()
  setTimeout(() => { s.receive() }, 5)
  console.log((await select<number>([s.sendCase(7)])).kind)
}
main()
`, "true true\ntimeout\nAbortError\nsent\n")
}

func TestTaskGroupCancelsSiblingsAndRethrows(t *testing.T) {
	wantOut(t, `
async function work(name: string, ms: number, fail: boolean, s: AbortSignal): Promise<void> {
  defer console.log(name, "finished")
  await sleep(ms, s)
  if (fail) { throw new Error(name + " failed") }
  console.log(name, "done")
}
async function main(): Promise<void> {
  try {
    await taskGroup(async (g) => {
      g.spawn((s) => work("a", 100, false, s))
      g.spawn((s) => work("b", 20, true, s))
      g.spawn((s) => work("c", 500, false, s))
    })
  } catch (e) { console.log("group:", e.message) }
  await taskGroup(async (g) => { g.spawn((s) => work("ok", 5, false, s)) })
  console.log("after")
}
main()
`, "b finished\na finished\nc finished\ngroup: b failed\nok done\nok finished\nafter\n")
}

func TestChannelDeadlockNamesTheChannel(t *testing.T) {
	_, _, err := runAsync(t, `
const jobs = new Channel<number>(0, "jobs")
async function main(): Promise<void> { await jobs.receive() }
await main()
`, 0, false)
	if err == nil || !strings.Contains(err.Error(), "deadlock") || !strings.Contains(err.Error(), "channel jobs (receive)") {
		t.Fatalf("want a deadlock naming channel jobs, got %v", err)
	}
}

func TestDeadlockNamesTheTaskGroup(t *testing.T) {
	_, _, err := runAsync(t, `
const never = new Channel<number>(0, "never")
async function main(): Promise<void> {
  await taskGroup(async (g) => { g.async((s) => never.receive()) })
}
await main()
`, 0, false)
	if err == nil || !strings.Contains(err.Error(), "deadlock") || !strings.Contains(err.Error(), "taskGroup (waiting for 1 children)") {
		t.Fatalf("want a deadlock naming the taskGroup, got %v", err)
	}
}

func TestGeneratorErrorsAndMisuse(t *testing.T) {
	out, _, err := runAsync(t, `
function* g(): Generator<number, null, null> {
  yield 1
  throw new Error("inside")
}
const x = g()
x.next(null)
try { x.next(null) } catch (e) { console.log("caught", e.message) }
try { x.next(null) } catch (e) { console.log(e.name, e.message) }
function* re(): Generator<number, null, null> { yield 1 }
const r = re()
r.next(null)
r.next(null)
console.log(r.next(null))
`, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := "caught inside\nTypeError generator is closed: it ended with an exception\n{ done: true, value: null }\n"; out != want {
		t.Fatalf("got %q want %q", out, want)
	}
}

// Many suspended generators and a full channel must stay alive across
// collections, and be freed once nothing reaches them.
func TestGeneratorsAndChannelsSurviveGCStress(t *testing.T) {
	wantOut(t, `
function* count(n: number): IterableIterator<number> { for (let i = 0; i < n; i++) { yield i } }
const gens: IterableIterator<number>[] = []
for (let i = 0; i < 20; i++) { const g = count(5); g.next(null); gens.push(g) }
let sum = 0
for (const g of gens) { for (const x of g) { sum = sum + x } }
console.log(sum)
async function main(): Promise<void> {
  const ch = new Channel<number[]>(50, "big")
  for (let i = 0; i < 50; i++) { ch.trySend([i, i + 1]) }
  ch.close()
  let total = 0
  for await (const v of ch) { total = total + v[0] + v[1] }
  console.log(total)
}
main()
`, "200\n2500\n")
}

// The tests below touch the loopback network, like vm/net_test.go, and have
// a deadline each. Timers on the virtual clock do not move while a host
// operation is pending, so the aborts are driven by AbortSignal.timeout.

func TestFetchAbortedByASignal(t *testing.T) {
	slow := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-slow:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(slow)
	out, errOut, err := runNet(t, fmt.Sprintf(`
async function main(): Promise<void> {
  try { await fetch(%q, { signal: AbortSignal.timeout(20) }) } catch (e) { console.log(e.name) }
  const done = AbortSignal.abort()
  try { await fetch(%q, { signal: done }) } catch (e) { console.log(e.name, e instanceof AbortError) }
}
main()
`, srv.URL, srv.URL), allowNet("127.0.0.1"), vm.Options{})
	if err != nil || out != "TimeoutError\nAbortError true\n" {
		t.Fatalf("out %q err %v stderr %q", out, err, errOut)
	}
}

func TestServeSeesAClientDisconnectOnReqSignal(t *testing.T) {
	out, errOut, err := runNet(t, `
import { connect } from "tsv:net"
async function main(): Promise<void> {
  const log: string[] = []
  const seen = new Channel<string>(1, "seen")
  const server = serve({ port: 0 }, async (req) => {
    req.signal.onAbort(() => { seen.trySend("client gone") })
    await sleep(2000)
    return new Response("late")
  })
  const sock = await connect({ host: "127.0.0.1", port: server.port })
  await sock.write("GET /x HTTP/1.1\r\nHost: x\r\n\r\n")
  await sleep(50)
  sock.close()
  console.log(await seen.receive())
  await server.close()
}
main()
`, allowNet("127.0.0.1"), vm.Options{})
	if err != nil || out != "client gone\n" {
		t.Fatalf("out %q err %v stderr %q", out, err, errOut)
	}
}

func TestBodyAndSocketAreAsyncIterable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "hello body")
	}))
	defer srv.Close()
	out, errOut, err := runNet(t, fmt.Sprintf(`
import { connect, listen } from "tsv:net"
async function main(): Promise<void> {
  const res = await fetch(%q)
  let n = 0
  for await (const chunk of res.body) { n = n + chunk.length }
  console.log("body bytes", n)
  const l = listen({ port: 0 })
  const serverSide = (async () => {
    const s = await l.accept()
    if (s !== null) { await s.write("ping"); s.close() }
  })()
  const c = await connect({ host: "127.0.0.1", port: l.port })
  let got = ""
  for await (const chunk of c) { got = got + new TextDecoder().decode(chunk) }
  console.log("socket", got)
  await serverSide
  l.close()
}
main()
`, srv.URL), allowNet("127.0.0.1"), vm.Options{})
	if err != nil || out != "body bytes 10\nsocket ping\n" {
		t.Fatalf("out %q err %v stderr %q", out, err, errOut)
	}
}

func TestSocketReadAbortedByASignal(t *testing.T) {
	out, errOut, err := runNet(t, `
import { connect, listen } from "tsv:net"
async function main(): Promise<void> {
  const l = listen({ port: 0 })
  const accepted = l.accept()
  const c = await connect({ host: "127.0.0.1", port: l.port })
  try { await c.read(AbortSignal.timeout(20)) } catch (e) { console.log(e.name) }
  c.close()
  const s = await accepted
  if (s !== null) { s.close() }
  l.close()
}
main()
`, allowNet("127.0.0.1"), vm.Options{})
	if err != nil || out != "TimeoutError\n" {
		t.Fatalf("out %q err %v stderr %q", out, err, errOut)
	}
}

// D-21g: a finished generator keeps reporting the value it completed with, a
// pending return(v) survives a yield inside finally, and a failed generator
// has no R to hand out, so next() on it is a TypeError.
func TestFinishedGeneratorKeepsItsReturnValue(t *testing.T) {
	wantOut(t, `
function* a(): Generator<number, number, null> { return 41 }
const ia = a()
ia.next(null)
const b = ia.next(null)
if (b.done) { console.log(b.value + 1) }
function* c(): Generator<number, string, null> {
  try { yield 1 } finally { yield 2 }
  return "normal"
}
const ic = c()
ic.next(null)
ic.return("early")
const r = ic.next(null)
if (r.done) { console.log(r.value.toUpperCase()) }
const r2 = ic.next(null)
if (r2.done) { console.log(r2.value.toUpperCase()) }
function* d(): Generator<number, string, null> {
  yield 1
  return "x"
}
const id = d()
id.next(null)
try { id.throw(new Error("x")) } catch (e) { console.log("caught") }
try { id.next(null) } catch (e) { console.log(e.name) }
`, "42\nEARLY\nEARLY\ncaught\nTypeError\n")
}

func TestClosingAChannelRejectsASelectWaitingToSend(t *testing.T) {
	wantOut(t, `
async function main(): Promise<void> {
  const ch = new Channel<number>(0, "jobs")
  const p = select<number>([ch.sendCase(1)])
  const q = ch.send(2)
  await sleep(1)
  try { ch.close(); console.log("closed ok") } catch (e) { console.log("close threw:", e.message) }
  try { await q } catch (e) { console.log("q:", e.message) }
  try { await p } catch (e) { console.log("select:", e.message) }
}
main()
`, "closed ok\nq: send on closed channel jobs\nselect: send on closed channel jobs\n")
}

// offAbort is O(log n) with amortized compaction, and detach() frees the
// callbacks a derived signal left on a long-lived one.
func TestManySleepsOnALongLivedSignal(t *testing.T) {
	wantOut(t, `
const app = new AbortController()
async function main(): Promise<void> {
  for (let i = 0; i < 10000; i++) { await sleep(0, app.signal) }
  for (let i = 0; i < 2000; i++) {
    const s = AbortSignal.any([app.signal, new AbortController().signal])
    await sleep(0, s)
    s.detach()
  }
  console.log("ok", app.signal.aborted)
}
main()
`, "ok false\n")
}
