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
| `frames` | its own call stack, on the heap |
| `stack` | its own operand stack |
| `state` | `Runnable`, `Running`, `Blocked`, `Done` |
| `promise` | the `Promise<T>` that settles when it finishes |
| `awaiting` | the promise it is blocked on, if any |

The entry fiber runs the module's top-level statements. `SPAWN` creates more:
calling an `async` function creates a fiber in `Runnable` state and returns its
promise immediately.

Fibers never run concurrently. A fiber yields control only at an explicit
suspension point, so there are no data races and no locks:

- `AWAIT` on a pending promise;
- `YIELD`, which the compiler inserts in loops with no other suspension point
  so a tight loop cannot starve timers;
- returning or throwing out of the fiber's top frame.

Everything between two suspension points is atomic. This is the property that
makes the model easy to reason about, and it is worth the cost of giving up
multi-core.

## 3. Scheduler

```
loop:
    while runQueue is not empty:
        fiber = runQueue.pop()
        run fiber until it suspends, finishes, or exhausts its step budget

    if timers are pending or I/O is pending:
        wait for the earliest timer, or for I/O
        move the ready callbacks into runQueue
        continue loop

    if every fiber is Done:
        exit normally

    deadlock          # see §7
```

The run queue is FIFO, so scheduling is deterministic given the same program and
the same timer order. Tests depend on this.

A **step budget** (default 10000 instructions) bounds how long one fiber holds
control before being rescheduled. It affects fairness, never semantics: a fiber
preempted by the budget resumes at the same instruction with the same stack.

## 4. Promises

`Promise<T>` is a VM heap object, not library code, because `AWAIT` has to
inspect it:

| Field | Purpose |
|-------|---------|
| `state` | `Pending`, `Fulfilled`, `Rejected` |
| `value` | the result, or the `Error` |
| `waiters` | fibers blocked on this promise |

- `AWAIT` on a settled promise continues immediately, with no scheduler round
  trip. Awaiting an already-resolved promise costs almost nothing.
- `AWAIT` on a pending promise appends the fiber to `waiters`, marks it
  `Blocked`, and returns to the scheduler.
- Resolving a promise moves every waiter to `Runnable`. It does **not** run
  them inline, which keeps the "atomic between suspension points" rule true.
- Awaiting a rejected promise throws the `Error` at the `await` site, so
  `try { await f() } catch (e) { ... }` works like any other `try`.
- A promise resolved with another promise adopts its state, matching JS.

Combinators are written in the language itself (`stdlib/promise.tsv`), over
`PROMISE_NEW` / `PROMISE_RESOLVE` / `PROMISE_REJECT`: `Promise.all`,
`allSettled`, `race`, `any`, `resolve`, `reject`. Writing them in TSX-VM rather
than Go is a deliberate stress test of the language.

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
hang: the run queue is empty, no timers are pending, no I/O is outstanding, and
at least one fiber is `Blocked`.

```
deadlock: every fiber is blocked and nothing can make progress
  fiber #1 (entry) awaiting a promise created at app.tsv:12:15
    at main (app.tsv:12)
  fiber #3 awaiting a promise created at worker.tsv:8:3
    at worker (worker.tsv:8)
```

The report names each blocked fiber, where it is blocked, and where the promise
it waits on was created. A hang with no output is the worst possible failure
mode for this class of bug.

## 8. Error propagation

An error never crosses a fiber boundary implicitly:

1. A `throw` unwinds that fiber's frames, consulting handler tables.
2. With no handler in the fiber, its promise rejects.
3. The rejection surfaces wherever someone awaits that promise.
4. A rejected promise that is never awaited is reported as an **unhandled
   rejection** when the fiber is collected, with the trace of the original
   throw. It does not terminate other fibers.
5. An unhandled rejection in the **entry** fiber terminates the program with a
   non-zero exit code.

Rule 4 matters: the stack that threw is long gone by the time anyone notices,
so the trace is captured at throw time, not at report time.

## 9. Out of scope

| Not included | Why | What to use |
|--------------|-----|-------------|
| multi-core parallelism | needs a thread-safe heap and GC | fibers for concurrency, not parallelism |
| workers | needs heap isolation and message passing | one fiber per task |
| shared mutable state across threads | nothing is shared, by construction | — |
| preemption at arbitrary points | would break the atomicity rule | `YIELD` |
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
| rejections reach their awaiter | `try`/`catch` around `await` |
| unhandled rejection is reported once | stderr assertion |
| deadlock is detected | two fibers awaiting each other, with a timeout as a backstop |
| the step budget does not change results | the same program under different budgets |
| a tight loop does not starve a timer | a `while (true)` with a pending `setTimeout` |

Every test uses the virtual clock, so the suite has no sleeps and no flakiness.
