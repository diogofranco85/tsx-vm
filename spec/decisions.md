# Decisions

Answers the project owner gave to the open questions of each stage. They are
binding: an implementation that needs a different answer stops and asks
instead of reopening one. Decisions an agent had to make without the owner are
recorded under "Taken without consultation" at the end, so they can be
reviewed.

## Earlier stages (1-10)

| Topic | Decision |
|---|---|
| String length and indices | UTF-16 code units, like JavaScript |
| Index and `.length` type | `number`; a non-integral or out-of-range index throws `RangeError` |
| Template substitutions | any primitive, converted with `TO_STR`; the only implicit conversion |
| Unions in stage 4 | `T \| null` only; general unions arrived in stage 9 |
| `main` | an ordinary function; the program is the module's top-level code |
| `"a" < "b"` before stage 8 | rejected by the checker |
| `typeof` | allowed only inside a narrowing comparison (`typeof x === "string"`) |
| A method used as a value | bound to its object; there is no dynamic `this` |
| `throw` | only `Error` and its subclasses; `catch (e)` binds `Error` |
| VM traps | catchable exceptions (`RangeError`, `TypeError`, ...), same message and trace |

## Stage 11: memory

The VM gets its **own heap and a mark-and-sweep collector**, as `bytecode.md`
describes. Objects, arrays, closures, cells, strings that live on the heap,
bigints and promises are allocated by the VM, and roots are every fiber's
stacks and frames, the globals and the scheduler's queues. Go's GC no longer
decides when a TSX-VM value dies.

## Stage 11b: generics (new stage, before stage 12)

Generics by **monomorphization**, as `types.md` §6 defines: generic functions,
classes, interfaces and aliases, `extends` constraints, inference from
arguments. After it, the callback array methods move from compiler-generated
bytecode to the standard library written in TSX-VM.

## Stage 13: modules and the standard library

| Topic | Decision |
|---|---|
| Import cycles | **forbidden**; the error prints the whole cycle (`a.tsv -> b.tsv -> a.tsv`) |
| `JSON.parse` | `JSON.parse<T>(text)` generates a validator from `T` and throws with the path of the bad field (`$.items[2].id: expected number`); `JSON.parse(text)` without a type argument returns the `JsonValue` union |

## Stage 15: `override` and inheritance

| Topic | Decision |
|---|---|
| Variance | covariant returns and contravariant parameters **only for method overrides**; plain function types stay exact |
| Initialization order | calling an overridable method through `this` in a constructor or a field initializer of a non-`final` class is a compile error; `final` and `private` methods are allowed |
| `override` on abstract and interface members | **required** when implementing an `abstract` method of the base class; **not allowed** on a method that only satisfies an `interface` |

## Stage 16: native standard library and `.env`

| Topic | Decision |
|---|---|
| `.env` loading | only through `config()` in code or `--env-file` (CLI or manifest); never automatic |
| `.env` precedence | process environment > files (the last `--env-file`, or the last entry of `path`, wins) > defaults, unless `override: true` |
| Argon2 | `golang.org/x/crypto` is allowed, for argon2 and blake2b only; it is the single external dependency |

## Stages 17 and 26: manifest, configuration, remote packages

| Topic | Decision |
|---|---|
| Manifest | **`tsv.package.json`**: name, version, dependencies (remote packages included), `.env` files and permissions (with named profiles). Wherever the original plan says `package.json`, read `tsv.package.json` |
| Compiler configuration | `tsv.config.json` (JSONC): compiler options and path aliases |
| Lockfile | `tsv.sum` at the project root, committed, with checksums like `go.sum` |
| Versions | exact semver tags (`@v1.2.3`) or a commit hash; no ranges, no branches |
| Conflict resolution | Minimal Version Selection, as Go does |
| Hosts | any git repository over HTTPS; github.com, gitlab.com and codeberg.org need no configuration |
| Permission precedence | command line overrides `tsv.package.json` |

## Stage 18: decorators

Decorators are typed TSX-VM functions that run **once, when the module is
initialized**. They receive a descriptor of their target and may **only attach
metadata** (register in the container, store options). They never replace a
class or a method, so the checker keeps proving the types. Static metadata,
such as constructor parameter types, comes from the compiler.

## Stage 19: dependency injection

| Topic | Decision |
|---|---|
| Resolvable classes | only classes marked `@injectable`, `@singleton` or `@scoped` (as tsyringer) |
| Interface tokens | a parameter typed with an interface that has **exactly one** registered implementation is resolved without `@inject`; with several, it is a compile error asking for `@inject(Class)` or `@inject("name")`; `@injectAll(Interface)` takes all of them |

## Stages 20 and 21: language features

Everything listed is in the first cut: `Result<T, E>` with `?`, `match` as an
exhaustive expression, ADTs (enums with data), `|>`, expression-oriented
`if`/blocks, named and default arguments, full immutability and null safety,
extension methods, traits, controlled operator overloading, and the whole of
stage 21 (`defer`, generators, structured concurrency, cancellation, channels
and `select`).

When a syntax question has no answer here, pick the form closest to
TypeScript or to the matching TC39 proposal, and record it under "Taken
without consultation".

## Overloading

**One signature per name**, as `types.md` §7 says. Variety comes from unions,
optional and default parameters, and named arguments.

## Stage 27: example API

The tests use a fake server that speaks the Postgres protocol, so they run
without a database. An extra test runs against a real Postgres only when the
environment variable `TSV_TEST_DATABASE_URL` is set. Connection details are
never written into the repository.

## How the stages are run

- Stages run in order: 11, 11b, 12, 13, 14, then 15 to 27.
- One commit per stage on `develop`, only with the whole suite green. The
  owner asked for a push after each commit; it is attempted once per stage and
  skipped when the remote refuses (no credentials in this environment). Pushing
  is then left to the owner.
- A stage that cannot be made green after a few attempts is reverted to the
  last green commit; the reason is recorded here under "Stages not completed",
  and work continues with the next stage that does not depend on it.
- Implementation and fixes are done by Sonnet agents; a separate Opus agent
  reviews each stage critically before it is committed.

## Taken without consultation

*(Each entry: stage, question, decision, reason.)*

- Stage 11. Flag names and limit unit. `tsv run --gc-stats` and
  `--max-memory <bytes>`; the limit counts accounted heap bytes, not process
  memory. Reason: deterministic, so `RangeError("out of memory")` is testable.
- Stage 11. Strings stay Go strings. Reason: immutable, no identity, nothing
  for the collector to trace; the decision text says "strings that live on
  the heap", and none need a handle yet.

## Stages not completed

*(Each entry: stage, what failed, what depends on it.)*

- Stage 11b (Generics): the verification command failed. The owner's
  `examples/error.tsv` still has the syntax error `error.tsv:22:33: expected an
  expression, found ')'` (`console.log(e instanceof)`), which breaks the example
  tests in `./compiler` and `./cli` and stops `./tsv.sh examples`. The work is
  in `git stash`, named "stage 11b failed". It sits on top of the stage 11
  stash.

### Stage 15

| Question | Decision | Reason |
|---|---|---|
| A field initializer calling `this.m()` | already refused by definite assignment ("'this' cannot be used before field ... is assigned"); the new override-in-initializer rule only fires in the constructor body | initializers are checked inside the constructor, so the older, stricter rule wins |
| `override` on a method that overrides a `private` base method | error: "cannot override the private method" | a private method is not part of the subclass's view (TS also refuses the clash) |
| `final` on an `abstract` method | parse error | contradictory |
| Existing `Error` subclasses in stdlib | unchanged (they override nothing) | n/a |
| 15 | Duplicate modifier; `abstract` with `final` on a class | duplicate modifier is "'X' modifier already seen"; `abstract final class` is an error | same as TS; a class both abstract and final could never be used. The constructor rule also covers arrows written in the constructor |

### Stage 23

| Question | Decision | Reason |
|---|---|---|
| Line width and wrapping | none: line breaks are kept as written; the formatter only fixes whitespace | "no options" rules out a width, and a token-based formatter cannot lose code or comments; a pretty-printer that re-flows lines can be added later without changing the other rules |
| Semicolons | removed at the end of statements (the style of the owner's examples `collections.tsv` and `classes.tsv`), kept where dropping them would change the parse | TS's own default is to keep them, but the project examples are mostly without |
| Quotes | double quotes always | one canonical form; the stdlib and most examples use them |
| Indentation | 2 spaces | the examples and `stdlib/error.tsv` use 2 |
| Trailing commas | kept as written | the parser rejects them in argument and array lists, so adding or removing them is not a pure whitespace change |
| Which files `tsv fmt` visits | `*.tsv` except `*.d.tsv` (native declarations are not ordinary source) | `.d.tsv` files use syntax the program parser does not accept |
