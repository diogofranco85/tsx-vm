# TSX-VM concurrency model

TSX-VM has `async`/`await` and `Promise<T>` with the same syntax and semantics
as TypeScript, implemented by **fibers (green threads) on a single-threaded
cooperative scheduler**. No host threads, no compiler-generated state machines.

## 1. Why fibers instead of state machines

TypeScript compiles `async` functions into state machines because JavaScript
engines cannot suspend a stack. TSX-VM can: the interpreter loop is
non-recursive and every frame already lives on the VM heap, so suspending a
fiber is recording its resume point and switching to another.

What this buys:

- `AWAIT` is one opcode. The compiler emits it and moves on.
- `async` does not restructure a function body, so a stack trace through an
  `await` shows the real call stack.
- You can `await` in the middle of a loop, inside a `try`, or across a
  `finally`, with no special cases in codegen.
- An `async` function is an ordinary function whose return type is
  `Promise<T>`; the only thing that propagates is the type.

## 2. Fibers

A fiber is an independent execution context:

| Field | Purpose |
|-------|---------|
| `frames` | its own call stack, on the heap; each frame is a window of `stack` |
| `stack` | its own operand stack |
| `state` | `Runnable`, `Running`, `Blocked`, `Done` |
| `promise` | the `Promise<T>` its root frame settles |
| `awaiting` | the promise it is blocked on, if any |

The entry fiber runs the module's top-level statements. Calling an `async`
function does **not** create a fiber at once (owner decision, as in JS): the
body runs immediately, on the caller's fiber, up to the first `await`.
`console.log("a"); f(); console.log("c")`, with `f` printing "b" before its
first `await`, prints `a b c`. Only when that `await` suspends does the
function's frame leave the caller, with its operand stack, and become a fiber
of its own; the caller goes on holding the call's promise. `SPAWN` creates a
fiber explicitly, and a timer callback runs in one.

Fibers never run concurrently. A fiber yields control only at an explicit
suspension point, so there are no data races and no locks:

- `AWAIT`, always, even on a settled promise (one microtask turn, as in JS);
- `YIELD`, which the compiler puts at the head of every loop in a program with
  async code. Once the step budget is spent the clock ticks; nothing else
  runs, so it is not a suspension point;
- returning or throwing out of the fiber's top frame.

Everything between two suspension points is atomic.

## 3. Scheduler

```
loop:
    run every microtask (FIFO), then report an unhandled rejection
    if host completions arrived:       apply them; continue
    if a timer is due:                 run it in a new fiber; continue
    if timers or I/O are pending:      wait for the earliest of them; continue
    if the entry fiber is blocked:     deadlock          # see section 7
    exit normally
```

**Microtasks run before timers** (owner decision, as in JS): every
continuation woken by a promise runs before the next timer callback, even
`setTimeout(fn, 0)`. `setTimeout(() => console.log("t"), 0); await
Promise.resolve(); console.log("p")` prints `p` then `t`. A delay under 1 ms
is 1 ms, as in Node, so equal delays fire in creation order.

The microtask queue is FIFO and timers are a min-heap by due time and creation
order, so scheduling is deterministic given the same program and clock.

A **step budget** (default 10000 instructions, `Options.StepBudget`) bounds how
long a loop runs before `YIELD` ticks a virtual clock. It never lets timers or
microtasks in: a macrotask runs to completion, as in JavaScript, so a loop
that waits for a timer never ends (as in Node).

## 4. Promises

`Promise<T>` is a VM heap object, not library code, because `AWAIT` has to
inspect it:

| Field | Purpose |
|-------|---------|
| `state` | `Pending`, `Fulfilled`, `Rejected` |
| `value` | the result, or the `Error` |
| `reactions` | fibers blocked on it, and promises that adopted it, in order |

- `AWAIT` on any promise puts the fiber in `Blocked` and queues it behind the
  microtasks already waiting if the promise is settled, or appends it to
  `reactions` if not.
- Settling a promise queues every reaction. It does **not** run them inline,
  which keeps "atomic between suspension points" true.
- Awaiting a rejected promise throws the `Error` at the `await` site, so
  `try { await f() } catch (e) { ... }` works like any other `try`, and a
  `finally` runs across an `await`.
- Resolving a promise with another promise adopts its state, in two
  microtask hops, as in JS.
- Returning `T` from an async function fulfills its `Promise<T>`; throwing
  rejects it. An error in a fiber, a trap included, stays in that fiber.

`.then`, `.catch`, `.finally`, `new Promise<T>((resolve, reject) => ...)`, the
combinators `Promise.all`, `allSettled`, `race`, `any`, `resolve`, `reject`,
and the timer functions are written in the language itself
(`stdlib/promise.tsv`), over the opcodes `AWAIT`, `PROMISE_NEW`,
`PROMISE_RESOLVE`, `PROMISE_REJECT` and a few natives. Writing them in TSX-VM
rather than Go is a deliberate stress test of the language. Types of the
combinators follow TypeScript for tuples and arrays (`spec/types.md` section
12).

`console.log` of a promise prints like Node: `Promise { <pending> }`,
`Promise { 1 }`, `Promise { <rejected> Error: x }`.

## 5. Async natives

Blocking the single thread in a native would stall every fiber, so async natives
never block. A native declared `isAsync` returns a pending promise and
registers a completion with the event loop:

```
fiber calls CALL_NATIVE fs.readFile
  -> native starts the read on a host goroutine, returns a pending promise
  -> fiber AWAITs it and becomes Blocked
  -> scheduler runs other fibers
  -> the host goroutine finishes and posts the result to the completion queue
  -> the scheduler drains the queue between turns, resolves the promise,
     and the waiting fiber becomes Runnable
```

The completion queue is the only place where host concurrency touches the VM,
and it is a channel drained between fiber turns. **The VM's heap is never
accessed from another goroutine**, which is what lets the garbage collector stay
single-threaded (`spec/bytecode.md`, stage 11).

## 6. Timers and the virtual clock

`setTimeout(fn, ms)` registers a callback in a min-heap ordered by due time,
returning a handle for `clearTimeout`. When the run queue empties, the scheduler
advances to the earliest due timer.

Two clocks implement one interface:

- the **real clock** sleeps until the due time;
- the **virtual clock** jumps straight to it.

With the virtual clock, a test that waits five seconds runs instantly and
deterministically, so timer behaviour is tested without timing flakiness. This
is the only reason the clock is an interface.

## 7. Deadlock detection

The scheduler can see the whole world, so a deadlock is detectable rather than a
hang: nothing is runnable, no timers are pending, no I/O is outstanding, and
the entry fiber is `Blocked`. (Helper fibers left blocked after the entry
fiber finished, such as the losers of a `Promise.race`, are not an error.)

```
deadlock: every fiber is blocked and nothing can make progress
  fiber #1 (entry) awaiting a promise created at <module> (main.tsv:7)
    at <module> (main.tsv:8)
  fiber #2 awaiting a promise created at w (main.tsv:2)
    at g (main.tsv:5)
```

The report names each blocked fiber, where it is blocked, and where the promise
it waits on was created. A hang with no output is the worst possible failure
mode for this class of bug.

### 7.1 Sockets, servers and the keep-alive rule (stage 16b)

The deadlock report for a local socket read that can never complete appears only while the entry fiber is still waiting (`await main()`). With a bare `main()` the program ends silently once nothing else can run, like any other leftover blocked helper.

An open **listener or server** keeps the process alive: a client may still
connect, so the loop waits for a completion and it is not a deadlock, even
with the entry fiber finished or blocked. The program ends when the last one
is closed (and nothing else is pending), as in Node.

A **read from a socket** is pending I/O. If every pending operation is a read
whose peer is a socket or listener **of this same program** (the VM tracks the
local addresses it owns), no listener is open, no timer is pending and no
signal handler could wake the loop, then nobody can ever send: the loop waits
100 ms for bytes already in the kernel and then reports a deadlock, adding
`N socket read(s) wait for a peer in this same program, which has nothing left
to send`. A read from a peer **outside** the program is never a deadlock; it
waits for the network. Closing a socket makes its `read()` resolve to `null`
(end of stream) and an `accept()` resolve to `null`.

## 8. Error propagation

An error never crosses a fiber boundary implicitly:

1. A `throw` unwinds that fiber's frames, consulting handler tables.
2. With no handler in the fiber, its promise rejects.
3. The rejection surfaces wherever someone awaits that promise.
4. A rejected promise nobody awaited or chained by the time the microtask
   queue is empty is an **unhandled rejection**, with the trace of the
   original throw.
5. An unhandled rejection in **any** fiber (owner decision, as in Node) prints
   the error and exits with code 1.

Rule 4 matters: the stack that threw is long gone by the time anyone notices,
so the trace is captured at throw time, not at report time.

## 9. Out of scope

| Not included | Why | What to use |
|--------------|-----|-------------|
| multi-core parallelism | needs a thread-safe heap and GC | fibers for concurrency, not parallelism |
| workers | needs heap isolation and message passing | one fiber per task |
| shared mutable state across threads | nothing is shared, by construction | — |
| preemption at arbitrary points | would break the atomicity rule | none: a macrotask runs to completion; `YIELD` only ticks the virtual clock |
| a stack trace on a rejection never thrown | `Promise.reject(new Error(...))` has no trace, unlike Node | `throw` inside an async function |
| adopting a promise returned by a `then` callback | takes one microtask tick fewer than in JS | an async function with `return` |
| `async` iterators / generators | a separate suspension mechanism | arrays and `Promise.all` |

Parallelism is not blocked by this design: a future version can run several
schedulers, each with its own heap, communicating by message passing. The
single-threaded heap assumption is stated here so that a later change knows what
it is breaking.

## 10. Test strategy

| Property | How it is tested |
|----------|------------------|
| FIFO scheduling order | a program that records the order fibers run |
| timers fire in due order | virtual clock, no real waiting |
| `await` on a settled promise does not yield | an instruction counter |
| a blocked fiber does not block others | interleaving assertions |
| `a b c` order, microtasks before timers | `vm/async_test.go`, outputs as Node prints them |
| rejections reach their awaiter | `try`/`catch` around `await` |
| unhandled rejection is reported once | stderr assertion |
| deadlock is detected | two fibers awaiting each other, with a timeout as a backstop |
| the step budget does not change results | the same program under different budgets |
| a loop never runs timers or microtasks | a long loop with a pending `setTimeout` |

Every test uses the virtual clock, so the suite has no sleeps and no flakiness.

## 11. Fiber context (stage 19)

Each fiber carries one value, its **context**, read and written by the natives
`Fiber.getContext` and `Fiber.setContext`. A fiber created while another runs
(an async call that splits, `SPAWN`) starts with the creator's value, and a
timer remembers the context of the fiber that armed it and runs its callback
with it. The VM never looks inside the value; the collector treats it as a
root. The standard module `"di"` keeps its request scope there, so a scope is
inherited by child fibers and never shared between two concurrent ones.
