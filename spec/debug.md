# Debugging (stage 24)

`tsv debug [flags] file.tsv` runs a program under a debugger. It speaks the
Debug Adapter Protocol (DAP) on stdio, or on TCP with `--port N`; with `--repl`
it is a command line debugger. Both are front ends of one `vm.Debugger`
(`vm/debug.go`, `vm/debug_inspect.go`); the DAP server and the REPL live in
`debugger/`. `tsv build --debug` (the default) and `--release` choose the debug
sections of an image.

## Debug sections (bytecode version 9)

Header flag bit 0 (`FlagDebugInfo`) says an image has them. `Compile` always
produces them; `Program.Release()` and `tsv build --release` clear the flag and
drop them. Details in `spec/bytecode.md`.

| Section | Debug image | Release image |
|---|---|---|
| line table | `offset, line, file, col` | `offset, line, file` |
| locals table (per function) | `name, type, slot, start, end` | none |
| upvalue names and types | yes | no |
| `localNames`, field and type names | yes | yes |

What stack traces and `Error.stack` need (offset, line, file, function names)
is in both, so a release image fails with the same message as a debug one. The
type of a variable is its static type as written (`number`, `P`, `string |
null`). A variable is live from where its declaration has stored its value (a
parameter from offset 0) to the end of the statement that closes its block.

## Breakpoints and stepping

The debugger never touches the `Program` it was given. `NewDebugger` clones the
code slices and runs the machine on that copy, so a `BREAK` (0xF0) it patches
over the first byte of an instruction is invisible to every other run of the
same program (the loader refuses an image that contains one).

- A breakpoint on line L resolves to the first line at or after L that has code,
  and patches the first instruction of every line-table entry of that line
  (a line can be in several functions, or twice in one).
- `next`, `stepIn` and `stepOut` patch the first instruction of **every** line
  of the user's files (library code, `@std/` and preludes, is not a step
  site) and, for the frame being stepped, its return address. A step ends at
  the first site that is on a different line (step into), on a different line at
  the same or a shallower depth (step over), or at a shallower depth (step
  out). The patching is rewritten at each stop, so continuing leaves only the
  user's breakpoints in the code.
- Stepping follows the fiber being stepped. An async frame that moved to a
  fiber of its own at an `await` is followed through its promise.
- `pause` stops at the next line site while stepping, at the next `YIELD`
  (a program with async code has one at every loop head) or when an awaiting
  fiber resumes, so a loop that awaits can be paused too. A purely synchronous
  loop in a program with no async code, with no step armed, cannot be paused
  (`ponytail` in `Debugger.atYield`).
- A breakpoint may carry a condition (an expression, evaluated like `evaluate`;
  one that fails to compile, run or finish in time **stops**, and the error
  is shown as an `output` event on stderr, so the mistake is seen) and a hit
  count (`hitCondition: "3"` stops from the third hit on; anything else is
  reported on the breakpoint, which is marked unverified, and it is ignored).
- Pause on exceptions: `setExceptionBreakpoints` with filter `all` stops at
  every throw and trap before unwinding, `uncaught` only when no frame of the
  fiber has a handler and none is an async frame (which would reject its
  promise). The stop is in the throwing frame. With `all`, a throw that
  library code (`@std`, preludes) itself catches does not stop. Not done: `uncaught` does not stop on a
  throw that ends as an unhandled rejection (an async frame counts as
  catching; `ponytail` in `willCatch`). `initialize` advertises the filters
  `all` (off) and `uncaught` (on by default, as in VS Code's own debuggers).

### The dispatch loop

There is no second loop. `Machine.exec` has one extra `case OpBreak` that calls
the debugger and then runs the instruction it replaced (`goto dispatch`), so the
normal path tests nothing per instruction and a run without a debugger never
reaches that case. `BenchmarkFastLoop` (vm/bench_loop_test.go) on the same
machine, interleaved runs of the loop with and without the case, 4 runs each,
ns/op:

| program | without BREAK case | with BREAK case |
|---|---|---|
| fib(27) | 25.8M to 30.5M | 26.7M to 30.6M |
| 3M-iteration loop | 349M to 381M | 359M to 384M |

The ranges overlap completely: the difference is below the run-to-run noise.
A separate debug loop was not needed; recorded under "Taken without
consultation" in `spec/decisions.md`.

## Threads, stack, variables

The machine runs on its own goroutine and parks inside `Debugger.park` at every
stop, so the controlling goroutine reads its heap without a lock; the channels
order the handover. While the program runs only `threads` (reporting thread 1, because a running
machine's fiber list belongs to its goroutine) and control requests are
answered; the others return `ErrRunning`. After the exit they answer "the
program has exited".

- Each fiber is a thread; its id is the fiber's, the entry fiber is 1, and its
  name is its first frame's function. A frame's id packs the fiber and its
  index in the call stack.
- A frame shows function, file, line and column of the instruction being run.
  Library frames are marked `subtle`.
- Scopes: **Locals** (rows of the locals table live at the pc, so `this` and the
  parameters are there; slots of a release image are shown by name only),
  **Closure** (upvalues by name) and **Globals**.
- Variables are lazy: each structured value gets a `variablesReference`, valid
  until the program resumes. An object lists its fields, an array its elements
  (at most 1000), a `Map` its entries by key, a `Set` its elements, a closure
  its captured variables, a promise its state and value.

## Evaluation

`evaluate` (and a breakpoint condition, and `print` in the REPL) compiles the
expression with the real checker, **in the module of the frame**:
`compiler.EvalProgram` takes the text of the frame's source file, which
becomes the entry of the evaluation program, and appends one arrow function

    const __dbg_eval = (a: number, __this: P) => <expression>

whose parameters are the frame's variables that the expression names, with
their recorded static types (`this` is spelled `__this`). So a name or type
means what it means in that file, private classes included. The checker's
error is reported against the expression: `<expr>:1:5: undefined variable
"s"` (a parse error at the end is remapped to `<expr>:1:N` too). The result runs in a **sandbox**
`Machine` built from that program, on a virtual clock, with discarded output
and **no permissions: an evaluation never performs I/O**. The variables and
the module's globals are **copied** into it (numbers, strings, bigints,
arrays, objects, bytes). A class is matched to the sandbox's by identity (kind,
name, declaration file and line, field layout), never by name alone, and a
value whose class the sandbox does not have is refused with "a type not
available in this frame". A closure, promise or generator cannot be copied:
the error says `cannot be evaluated: "f" is a closure` (or promise), and an
async expression `cannot be evaluated: the expression is async`. The sandbox
never executes a typed read on a value of another layout.

Every sandbox run is **bounded**: BREAKs patched over each function entry and
loop head count against a step budget (default 5,000,000) and a wall clock
(default 1 s, checked every 256 hits), and a memory cap of 64 MiB. On expiry
the answer is `evaluation did not finish within 1s` (or `... within N
steps`). Both limits are configurable in `launch` (`evalTimeoutMs`,
`evalSteps`) and in `Config.EvalLimits`.

Evaluation is **read-only**: a token that writes (`=`, `+=`, `++`, ...) is
refused with `evaluation is read-only` before compiling. Even without that,
the copy means an expression could not change the debuggee. Calling a function
that prints or has other effects runs in the sandbox only. Evaluation in a
library frame is refused.

## DAP surface

Requests: `initialize`, `launch` (`program`, `args`, `allow`, `stopOnEntry`,
`virtualClock`, `evalTimeoutMs`, `evalSteps`), `setBreakpoints`, `setExceptionBreakpoints`,
`configurationDone` (starts the program), `threads`, `stackTrace`, `scopes`,
`variables`, `evaluate`, `continue`, `next`, `stepIn`, `stepOut`, `pause`,
`terminate`, `disconnect`. Events: `initialized`, `stopped` (reasons `entry`,
`breakpoint`, `step`, `exception`, `pause`), `continued`, `output`
(`stdout`/`stderr`), `exited` (`exitCode`) and `terminated`. `--attach` is not
implemented. Framing is `Content-Length` plus JSON, written by hand: a body over 16 MiB or
a malformed header ends the session with an error without allocating; malformed
JSON in a well-framed message gets an error response and an `output` event, and
the session goes on.

## TCP mode security (Security P0-A)

`--port N` binds `127.0.0.1` only (a non-loopback address is refused). The server prints a random
128-bit token on stderr beside the address; the first message of a connection must be
`{"command":"authenticate","arguments":{"token":"..."}}` (constant-time compare), otherwise the
connection is closed (30 s to authenticate). The first header line must be `Content-Length:`:
an HTTP request or anything else is dropped. In `--port` mode the program and the `--allow-*` flags of the command line
always win: `launch` cannot change the program or raise permissions. On stdio (the VS Code
adapter, which has no token) the command line wins when it gave a program or flags; otherwise
`launch` supplies them, as before.

## REPL

`tsv debug --repl file.tsv` reads one command per line: `break file:line`,
`run`/`continue`, `next`, `step`, `out`, `bt`, `frame N`, `locals`, `print
<expr>`, `threads`, `thread N`, `quit`. The program's output and the
debugger's share stdout, in order, because the program is parked while a
command runs.
