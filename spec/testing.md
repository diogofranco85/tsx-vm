# Testing (stage 22)

`tsv test [flags] [paths...]` runs the `*.test.tsv` files under the paths
(default `.`) and the doctests of every other `.tsv` file there. Hidden
directories, `vendor/` and the package cache are skipped. Nothing about the
bytecode changes: the API is the standard module `"test"`, written in TSX-VM
(`stdlib/modules/test.tsv`), over a few natives (`Test.*`, `vm/testnatives.go`).

## API

```
import { test, it, describe, expect, beforeEach, afterEach, beforeAll, afterAll } from "tsv:test"
```

- `test(name, fn, { timeout })`, `it`, `test.skip`, `test.only`, `test.todo(name)`.
  `fn` takes no parameters and is sync or async.
- `describe(name, fn)`, `describe.skip`, `describe.only`; nesting is allowed.
  The body runs at once and registers what is inside it.
- Hooks are scoped to their `describe` (the file is the outer one). Order:
  `beforeAll`, then per test the outer to inner `beforeEach`, the test, the
  inner to outer `afterEach`, and last `afterAll`. A failing `beforeEach` fails
  the test; `afterEach` still runs.
- `expect(x)`: `toBe` (Object.is), `toEqual` (deep, structural: arrays,
  objects, class instances by fields, `Map` and `Set` as collections),
  `toStrictEqual` (also the same class), `toBeNull`, `toBeTruthy` and
  `toBeFalsy` (boolean only), `toBeGreaterThan(OrEqual)`, `toBeLessThan(OrEqual)`
  (numbers and bigints), `toBeCloseTo(n, digits = 2)`, `toContain` (a substring
  or an array element), `toHaveLength`, `toMatch` (substring: there is no
  RegExp), `toThrow(message?)`, `toThrowError<E>(message?)`, `.not` before any
  of them, `rejects.toThrow(message?)`, `resolves.toBe` and `resolves.toEqual`.

### Typing

Every matcher is checked at compile time. `toBe(e: V)` takes the type of what
`expect` was given, so `expect(1).toBe("a")` is an error. A matcher that only
fits some values has a bound on a defaulted type parameter
(`toThrow<D extends $fn = V>`), so `expect(1).toThrow()`,
`expect("s").toBeGreaterThan(1)` and `expect([1]).toContain("a")` are errors.
Only the standard library can write `$fn`, `$len`, `$prom`, `$awaited<T>`,
`$elem<T>`, `cast<T>(x)` and `typeIndex<T>()`; they are compiler intrinsics
(`compiler/generics.go`, `check_trait.go`).

`test.skip(...)` is a call of the function `test$skip` that the module exports
next to `test`; the checker rewrites `name.mode(...)` when `name` is an
imported function with such a sibling (`modeCall`).

### Mocks: deferred

`fn()` with `calls`, `mockReturnValue` and `mockImplementation` is not
provided: a typed mock must be both callable with any arity and inspectable,
and a function value cannot be both. Write a class with a recording field.

## Runner

Each file is compiled as the file plus `await runAll()`, with the same
resolver as `tsv run` (aliases and remote packages). It reports to the host
through `Test.event`; the host prints. Flags: `-t <name>` (substring of the full
name, `describe > test`), `--only` (run only `.only`; a file with none runs
nothing, so the run fails for lack of tests), `--no-doctests`,
`--pass-with-no-tests`, `--real-clock`, `--reporter=json`, and the permission
flags of `run`.

### Isolation

Every test body runs in a fiber of its own, started by `Test.spawn`. A fiber
starts with the context of its creator, and the runner is the creator, so a
test never inherits a DI scope another test opened. The virtual clock is the
default: a timer jumps to its due time, so `setTimeout(..., 3000)` is instant
and deterministic. `--real-clock` keeps the wall clock.

The clock only advances when no fiber is runnable and no completion is queued.
When host I/O is also outstanding (a socket read, a query), the runner waits
for it in real time for at most the distance to the next timer, capped at
1000 ms, and then jumps to the timer: a peer that never answers cannot hang a
test that races the read against `setTimeout` or `AbortSignal.timeout`. A
reply that arrives within that window wins, as with the wall clock. With no
I/O outstanding nothing changes (a pure jump, fully deterministic).

When a file imports `"di"` the runner takes a snapshot of the global
container's registrations before each test and puts them back after it, so
`container.override(...)` never outlives its test (`test/di`:
`isolateContainer()`). `testContainer()` is a fresh child container.

### Timeouts and failures

A test has 5000 ms of virtual time (`{ timeout }` changes it). A timed-out test
fails with `test timed out after N ms`. Because a test that never yields to the
scheduler (`while (true) {}`) would not see virtual time pass, the host also
keeps a wall-clock backstop (10 s, `TSV_TEST_BACKSTOP` overrides it): the VM is
interrupted at its next scheduler turn, that test fails, and the run restarts
without the tests already reported. A hung fiber, a deadlock, an uncaught error
in a callback and an unhandled rejection fail only the test they happened in
(the VM's `OnFault` hook hands them to the runner).

### Report

```
file.test.tsv
  ✓ name (3ms)
  ✗ other (0ms)
  ○ skipped (skipped)
  ✎ later (todo)

Failures

FAIL file.test.tsv > other
AssertionError: expected ... to equal ...

- Expected  + Received
...
 at file.test.tsv:12:5

Files 1 | Tests 1 passed, 1 failed, 2 skipped | Time 12ms
```

The diff is colored only when stdout is a terminal (and `NO_COLOR` is unset).
The location is the first frame of the failure outside the library; the column
is where `expect` starts on that line (the line table has no columns).
`--reporter=json` writes `{ files: [{ file, tests: [{ name, state, ms,
failure }], error }], summary }`.

### Exit code

0 when everything passes. 1 when a test fails, a file fails to compile, or no
test ran, unless `--pass-with-no-tests` is given.

### Permissions

Denied by default, as in `run`; the same `--allow-*` flags apply.
`testPermissionProfile` (`cli/test.go`) is the hook for stage 26: when a
`test` profile exists it supplies the base permissions, and the flags are added
on top.

## Doctests

A block fenced as `tsv` inside a `/** */` comment is compiled as a file next
to the documented one (so `import { f } from "./file.tsv"` works) and run as a
test named `<file>:<line> doctest`, the line of the opening fence.

**One rule:** a line that starts with `//=>` asserts the printed form (what
`console.log` shows) of the expression on the line above it. Every other line
is ordinary code and its output is not compared. All assertions are checked at
the end, so the report names every wrong line. `--no-doctests` skips them.

## HTTP

```
import { testClient } from "tsv:test/http"
const client = testClient((req) => new Response("hi"))
const res = await client.get("/x")     // also post, put, patch, delete, request
```

The handler is called in-process: no socket, no `--allow-net`, a real
`Response` back. A path resolves against `http://localhost`.

## Differences from Vitest

No mocks, spies, snapshots, fake timers (the virtual clock replaces them),
`test.each`, `expect.assertions`, RegExp in `toMatch`, watch mode or
concurrent tests. Matchers are typed, so some JS-legal calls are compile errors.
`toThrow` takes a message substring, and a class goes in `toThrowError<E>()`.
Tests run one at a time, in order.

## Known limits (review)

- Global state (module variables, singletons) is shared by the tests of a
  file and is not reset, as in Vitest. `Date.now()` follows the virtual clock
  and is not reset between tests; measure differences.
- The names the library uses internally (`test$skip` and its `$` siblings,
  `Expect`, `testScope`, `docEq`, `docCheck`, `container.snapshot()`) are
  exported and callable by name: the language has no module-private exports.
  Do not use them. `runAll` outside `tsv test` throws a clear error.
