# Hot reload (stage 25)

`tsv dev [run flags] entry.tsv` runs the program in-process and watches it.
The bytecode is unchanged (version 10).

## Flow

1. **Watch** (`dev/watch.go`): every file of the module graph, the
   `tsv.config.json` and `tsv.package.json` that govern the entry, and the env
   files in use. Polling by mtime and size, confirmed by content hash, debounced
   100 ms.
2. **Rebuild** (`compiler.BuildImage`): a full rebuild with the full checker
   (not incremental; well under a second for the examples). The build is seeded
   with the running image so indices stay valid (see "Seeding").
3. **Plan** (`vm.Plan`): compares both images; a `*RestartError` names the
   reason, otherwise a `Delta`.
4. **Apply** (`Machine.Reload`): posted to the machine goroutine and run
   between fiber turns (the completions queue, drained by the scheduler).

Outcomes, one status line each: `reloaded user.tsv: 2 functions`,
`type error, keeping the running version` (plus `file:line:col`),
`restarting: <reason>`, `no change to the running code`.

## Seeding

Function indices come from a key: `file:name` for top-level functions and
methods (`file:Class.method`), `parentKey/name` for nested ones, `#n` for
repeats. Types keep their index through class name and file (views through
their name); constants, natives and files are appended only. A function that
disappeared keeps its slot, so values holding it stay valid.

## Compatibility rules (live)

Applied live when **all** hold:
- same globals, in the same order, with the same types (a new global, a removed
  one or a type change restarts: top-level code is not re-run);
- constants, natives and files of the running program are a prefix of the new
  tables (new ones are appended);
- every class and view keeps its kind, super class, interfaces, field names,
  slots, representation and field types, and its method names, slots, member
  types and vtable size (a field or method added, removed or retyped restarts:
  `class User changed its fields (added "email")`);
- no enum or literal-union alias changes its members or values (old values may
  sit in the heap): `restarting: enum Color changed its members`;
- the method behind each vtable slot (`FuncIndex`) is the same for every class,
  so adding or removing an override restarts (`class B changed its layout or
  which method each slot runs`) and a reload never reports "no change" while
  dispatch differs;
- no class disappears;
- a top-level function or method keeps its signature, async and generator
  flags;
- class metadata (provider options, constructor parameters, decorators) is
  equal;
- the module function's code is equal (it already ran); the restart names the
  user's file where the code differs, not a prelude;
- no provider constructor, `onInit` or `onDestroy` changed.

What a delta contains: the new bodies (code, handlers, line tables, locals) of
the functions that differ. `Reload` validates the new program, appends the
constants, rebinds natives, rebuilds the shapes' vtables and itables (the shape
objects point at are kept) and retargets closures.

## Nested functions of a recompiled parent

Frames suspended by `await` or a generator resume on the old bytecode, whose
`MAKE_CLOSURE` indexes the function table. The seeded build therefore moves a
nested function whose body or captures changed, together with a changed parent,
to a **fresh appended slot** (`gen.freshen`, `vm.NeedsFreshSlot`); the old slot
keeps the old `*Function` (its key is retired with a `~` prefix). Old bytecode
reaches old bodies and new bytecode the new ones, at no cost in the loop.

## Semantics of a reload

- Frames already running finish on the old code (they hold their `*Function`).
  New calls, vtables and itables use the new code.
- A closure of a top-level function or method made before the reload follows
  it (same shape and captures). A nested function or literal follows only when
  its parent is unchanged; otherwise it keeps the old body until re-created.
- Module state is kept: globals, objects, singletons, timers, open servers.
- A line table or local names change alone (a comment, a moved line) swaps
  silently.

## Dependency injection

Singleton instances are kept. A change to a method of an injectable class
applies live to the instances. A change to a provider's constructor, `onInit`
or `onDestroy`, or to its injection options or dependencies, restarts.
Recreating only the affected providers was rejected as unsound: dependents hold
references to the old instances.

## Config and env

A change to `tsv.config.json`, `tsv.package.json` or an env file restarts, with
`restarting: tsv.config.json changed`. Env files are read again on each start.

## Signals

`tsv dev` owns SIGINT and SIGTERM. The one received is forwarded as itself
(Ctrl-C is SIGINT) to the program's `process.on` handlers first (3 s grace), then the program is interrupted. A restart does the
same to the old process.

## No cost outside dev

`tsv run` has no indirection: CALL, INVOKE_* and MAKE_CLOSURE are unchanged and
read the function tables directly. Reload mutates the table entries, which only
the machine goroutine does, between turns. `BenchmarkFastLoop` (median of 10
runs, ms): fib HEAD 27.6 / now 28.5, loop HEAD 366 / now 363, inside the
spread of either (24 to 31 and 359 to 384).

## Limits

- Not incremental. Not run: `tsv dev` of a `.tsvc`.
- The debugger is not combined with dev mode.
- Closures of unrelated nested functions keep old bodies (above).
- A changed decorator argument is top-level code: it restarts as such, not as `changed its decorators`.
