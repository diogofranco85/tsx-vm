# REPL (stage 26b)

`tsv repl [--allow-...] [--permission-profile=<name>]` is an interactive session
for the language on **one persistent VM**. The bytecode is unchanged (version 10).

## Input

Lines are read from stdin (`repl/repl.go`). A prompt (`> `, and `... ` while an
input continues) is written only when stdin is a terminal. There is **no line
editing or history**: no readline dependency was added (the terminal's own
cooked-mode editing applies; wrap with `rlwrap tsv repl` for arrows and history).

An input continues on the next line while a `(`, `[` or `{` is open, or a
template literal or block comment is unterminated (`compiler.Incomplete`, from
the lexer's tokens). At the end of input, an unfinished input is compiled so the
error says why.

Commands start with `.` at the beginning of an input:

| Command | Effect |
|---|---|
| `.help` | list the commands |
| `.type <expr>` | the static type of an expression, not run |
| `.exit` | leave (so does end of input); `process.exit(n)` leaves with exit code `n` |

## Semantics

Each input is type-checked against **all previous inputs** and then run:

1. The session keeps the text of every accepted input (`compiler.Session`). A new
   input is appended and the whole text is loaded, resolved and checked by the
   normal pipeline, so the diagnostics are the compiler's (`<repl>:LINE:COL:`,
   with the line counted from the input) and redeclarations are the normal
   `"x" is already declared` errors. Imports resolve from the current directory
   and its project; an `import` stays visible in later inputs.
2. Only the new input runs. The checker is given a filter (`checkAll` with
   `keep`) that leaves the module function holding just the statements after the
   accepted text, so earlier side effects are **not re-run**.
3. The program is compiled seeded with the running image (`imageOf`, the seed of
   `tsv dev`), plus the global names: a global keeps its index and new ones are
   appended. The running machine is moved to it with `vm.PlanAppend` and
   `Machine.Reload` (`vm/repl.go`, `vm/hotreload.go`): constants, natives, types
   and function bodies are appended or swapped, values and closures held by
   earlier inputs stay valid. A function declared again is a redeclaration error,
   so no old body is replaced under a live frame.
4. `Machine.Run` starts the entry function (the new input's code) and then the
   event loop, so timers and promises started by an input run until nothing is
   pending, before the next prompt. A fault in one input is printed and the
   session goes on; the heap, globals and earlier definitions are kept.

5. **Every input starts from the declared types.** The accepted text is checked as
   one program, but the inputs are not one flow: a statement of an input may not
   have run (an earlier one threw), and the event loop ran between inputs, which
   can assign any global, like an `await`. At each input boundary the checker
   drops every narrowing of globals and the reachability state (`checker.newInput`,
   from the line each accepted input ends on), so `let w: string | null = null`
   is `string | null` again in the next input and a top-level `throw` does not
   make the next input "unreachable code". A `let` of a failed input stays in its
   temporal dead zone.

Top-level `await` works as in a module: the entry function awaits, and the event
loop settles it.

## Printing

If the last statement of an input is an expression whose type is not `void`, its
value is printed with the formatting of `console.log` (Node's `util.inspect`
style: strings quoted, arrays and objects expanded). The checker needs a place to
keep it, so that statement is rewritten to `const $N = <expr>` (a hidden global,
`N` counting printed values); it is read back from the machine. A function
literal is not printed. Output of the program itself (`console.log`) goes to
stdout in order; diagnostics and runtime errors go to stderr, with the runtime
stack trace.

## Permissions

The same flags as `tsv run` (`--allow-read`, `--allow-write`, `--allow-env`,
`--allow-net`, `--allow-import`, `--allow-all`, `--permission-profile`), resolved
from the manifest of the current directory by `cli/perms.go`, and the manifest's
`envFiles`. Denied by default. The session's `process.argv` is `["repl"]`.

## Choices

- Why the seeded `BuildImage` path and not `compiler/eval.go`: the debugger's
  eval compiles one expression into a sandbox machine and never mutates the
  program, so a `let` would not persist. Reload already solves "same VM, new
  code, old indices" and is tested.
- The whole accepted text is checked again on every input (quadratic in the
  session length, linear in practice for a human typing). `ponytail`: keep the
  checker's environments between inputs if a session ever reaches thousands of
  lines.
- A runtime error inside a function leaves its effects (a partly updated global)
  in place, as in any REPL.
- `.type` checks the expression against the accepted text and prints
  `Type.String()`.

## Exit code

`.exit` and the end of input exit with 0. `process.exit(n)` ends the process with
`n` (`repl.ExitError`, returned by `repl.Run`).

## Limits

- No history, completion or multi-line editing (a line is final once Enter is pressed).
- `let x` cannot be declared twice, and a function or class cannot be replaced:
  restart the session to change a definition.
- A syntax or type error discards the whole input, including the lines before the
  error in a multi-line input.
