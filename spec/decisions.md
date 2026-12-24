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

## Stage 12: fibers, promises, async/await

These override `concurrency.md` where it says otherwise; that file is updated
to match in stage 12.

| Topic | Decision |
|---|---|
| Calling an `async` function | **as in JS**: the body runs immediately, on the caller's fiber, up to the first `await` that really suspends; only then does it continue on a fiber of its own |
| Ordering | **microtasks before timers**, as in JS: every fiber woken by a promise runs before the next timer callback, even `setTimeout(0)` |
| `.then`/`.catch`/`.finally` | provided, written in TSX-VM in the standard library, together with `new Promise((resolve, reject) => ...)` |
| Unhandled rejection | in **any** fiber, prints the error with its original trace and exits 1, as Node does |

## Stage 13: modules and the standard library

| Topic | Decision |
|---|---|
| Import cycles | **forbidden**; the error prints the whole cycle (`a.tsv -> b.tsv -> a.tsv`) |
| `JSON.parse` | `JSON.parse<T>(text)` generates a validator from `T` and throws with the path of the bad field (`$.items[2].id: expected number`); `JSON.parse(text)` without a type argument returns the `JsonValue` union |
| `internal` | a package is a **directory**: an `internal` export can be imported only by files in the same directory. From stage 17 the package root is the directory of `tsv.package.json` |
| `export default` | **accepted normally**, as in TS, with no warning |
| Permissions | **denied by default already**: `fs` needs `--allow-read` / `--allow-write`, `process.env` needs `--allow-env`, each optionally scoped (`--allow-read=./data`). Stage 26 extends this (profiles, `tsv.package.json`, commands) without changing these flags |
| Synchronous `fs` | included, as in Node (`readFileSync`, `writeFileSync`, `existsSync`...), documented as blocking every fiber |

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

## Stage 16 (continued): the rest of the native library

Stage 16 is split in two parts, each reviewed and committed on its own:
**16a** covers bytes, crypto, URL, the logger, `.env` and signals, with no
network; **16b** covers `net` and `http`.

| Topic | Decision |
|---|---|
| Network permission | `--allow-net`, **denied by default** like fs and env, optionally scoped (`--allow-net=api.example.com:443,localhost:8080`); the denial message names the exact flag; same single gate |
| HTTP client | **`fetch`**, as in Node 18+: `fetch(url, { method, headers, body })` returns a `Response` with `status`, `headers`, `text()`, `json<T>()` (validated like `JSON.parse<T>`) and a streaming `body` |
| HTTP server | **a `Request -> Response` handler**, Web/Deno style: `serve({ port }, async (req: Request) => new Response("ok", { status: 200 }))`, with the same `Request`/`Response` types as `fetch` |
| Bytes | **`Uint8Array`** as the byte type (used by `TextEncoder`, `crypto` and `fetch`), and **`Buffer`** as a subclass with the Node API (`toString("base64")`, `Buffer.from`). `readFileSync(path)` without an encoding returns a `Buffer`, as in Node; with `"utf8"`, a `string` |
| Logger | **pino style**: `createLogger({ level })`, `log.info({ userId: 1 }, "login")` writes one JSON line (`{"level":"info","time":...,"msg":"login","userId":1}`), levels trace/debug/info/warn/error/fatal, `log.child({ reqId })` |
| Password hashing | **`await crypto.hashPassword(pw)`** returns a PHC-format Argon2id hash with OWASP default parameters; **`await crypto.verifyPassword(pw, hash)`** compares in constant time. Both are async and run off the VM thread |
| Signals | **`process.on("SIGTERM", fn)`**, as in Node: the handler runs in a fiber; while a handler is registered the signal does not kill the process; without one, the system default applies |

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

## Stage 17 (continued): resolving remote packages

| Topic | Decision |
|---|---|
| Global cache | `$XDG_CACHE_HOME/tsv/pkg`, or `~/.cache/tsv/pkg`; overridable with `TSV_CACHE`. Cached files are read-only, as in Go |
| What an import names | a package is a **directory with an `index.tsv`**: `"github.com/u/repo/pkg"` loads `pkg/index.tsv`; `"github.com/u/repo/pkg/util.tsv"` loads that file |
| Where the version goes | **only in the manifest**, as in Go: code imports `"github.com/u/repo/pkg"` without a version, and `tsv.package.json` pins it. `tsv get github.com/u/repo@v1.2.3` writes the manifest and `tsv.sum` |
| Tests | **local git repositories** in temporary directories, with tags; a test-only setting maps `github.com/...` to them. No test uses the network |

## Stage 18: decorators

Decorators are typed TSX-VM functions that run **once, when the module is
initialized**. They receive a descriptor of their target and may **only attach
metadata** (register in the container, store options). They never replace a
class or a method, so the checker keeps proving the types. Static metadata,
such as constructor parameter types, comes from the compiler.

### Stage 18 (continued)

| Topic | Decision |
|---|---|
| Declaring a decorator | **an ordinary function whose parameter is a typed context per target**, close to TC39 decorators (TS 5): `function log(ctx: MethodDecorator): void`; one with arguments is a factory, `function table(name: string): (ctx: ClassDecorator) => void`. No new keyword |
| Reading metadata | **a typed API by key**: a decorator writes `ctx.metadata.set(Key, value)`, where the key is a typed object (`const Route = new MetadataKey<string>("route")`); a reader calls `metadataOf(UserController).get(Route)`, which returns `string \| null`. No bare strings, no `any` |
| Constructor parameter types | **a compiler type descriptor** (`TypeRef`) per parameter: its name, the class or interface, whether it is nullable, and its generic arguments. Interfaces are included, since nothing is erased. The stage-19 container resolves from it |
| Execution order | **as TC39**: in a class, member and parameter decorators first, in source order, then the class decorators; several on one target run bottom-up (the closest first). All of it at module initialization, before the module's top-level code |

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

### Stages 19 to 26 (continued)

Decided before running stages 19 to 26 in one go.

| Stage | Topic | Decision |
|---|---|---|
| 19 | Where the container lives | a **standard module `"di"`** (`import { injectable, container } from "tsv:di"`), embedded like the others; no other standard module depends on it |
| 20 | `match` | the **TC39 pattern-matching proposal** form: `match (x) { when { kind: "circle", r }: ...; default: ... }`, exhaustive over unions, `default` optional when every member is covered |
| 20 | Pipe | **Hack style** with `%` (TC39 stage 2): `xs \|> map(%, double) \|> sum(%)` |
| 20 | Immutability | **nothing breaks**: `let` and fields stay mutable as in TS; add `readonly T[]`, `Readonly<T>`, `as const` and mutation checks through them |
| 20 | `Result<T, E>` | a **discriminated union** in the stdlib, `{ ok: true, value: T } \| { ok: false, error: E }`, with `Ok(v)`/`Err(e)`; postfix `expr?` in a function returning `Result<_, E>` unwraps or returns the error at once, like Rust, and the checker matches the error types |
| 21 | Generators | **sync and async**: `function*`, `yield`, `for...of` over iterators, `async function*` and `for await`. `Body.read()`, `Socket.read()` and `map.keys()` may then become iterators |
| 22 | Test API | **Vitest/Jest style**: `import { test, describe, expect } from "tsv:test"`, `expect(x).toBe(y)`, `toEqual`, `toThrow`, `beforeEach`...; `*.test.tsv` files found by `tsv test`; doctests in tsv code blocks inside `/** */` comments |
| 24 | Debugging | a **DAP server** in `tsv` (`tsv debug file.tsv`, stdio or TCP) and a **minimal VS Code extension** in `editors/vscode/` with the launch configuration and `.tsv` highlighting (moving what is in `.vscode/`); installed from a local `.vsix`, not published |
| 25 | Changes that cannot apply live | **restart the process** with a message saying why; a body-only change applies live and keeps state; a type error keeps the current version running and shows the error |
| 26 | LSP | **`tsv lsp`** over stdio, in the same binary, using the same compiler and the stage-17 resolver; the stage-24 extension starts it |
| 26 | Default permission profile | **none**: the base `permissions` section always applies; named profiles (`dev`, `prod`, `test`) add to it only when chosen with `--permission-profile`. `tsv test` uses `test` and `tsv dev` uses `dev` when they exist. The command line overrides everything |
| 19-26 | A stage that does not go green | kept in a named `git stash`, recorded under "Stages not completed", and work continues with the next stage that does not depend on it |

## Stage 22: test runner (taken without consultation)

| Topic | Decision |
|---|---|
| Matcher typing | `toBe(e: V)` takes the type given to `expect`; matchers that fit only some values bound a defaulted type parameter with library-only pseudo-bounds (`$fn`, `$len`) |
| `toThrow` with a class | `toThrowError<E>()`; the language has no class-as-value, so `toThrow(Class)` cannot exist |
| `.skip`, `.only`, `.todo` | calls of sibling functions `test$skip` and so on, rewritten by the checker |
| Mocks | deferred: a function value cannot be both callable and inspectable |
| `toMatch` | substring (no RegExp) |
| Doctest rule | `//=>` asserts the printed form of the line above; one rule, nothing else compared |
| Hang protection | 5000 ms of virtual time per test plus a 10 s wall-clock backstop that interrupts the VM and restarts the file without the finished tests |
| `test` permission profile | the `test` profile of `tsv.package.json` applies to `tsv test` when it exists (stage 26a) |
| JSON reporter | `--reporter=json`, one document with files, tests and a summary |

## Overloading

**One signature per name**, as `types.md` §7 says. Variety comes from unions,
optional and default parameters, and named arguments.

## Stage 27: example API

The tests use a fake server that speaks the Postgres protocol, so they run
without a database. An extra test runs against a real Postgres only when the
environment variable `TSV_TEST_DATABASE_URL` is set. Connection details are
never written into the repository.

## Stage 28: the `tsv:` prefix and `tsv fix`

Added by the owner after stage 16. It runs after stage 27.

| Topic | Decision |
|---|---|
| Scope | **only the conversion tool**: `tsv fix` rewrites `node:` imports to `tsv:` in the project's files. Resolution does not change for the existing forms: `node:fs` and `fs` keep working, with no error and no warning |
| `tsv:` resolution | `tsv:fs`, `tsv:crypto` and the rest must resolve to the same standard modules, since that is what `tsv fix` writes |
| The bare name | `"fs"` keeps working and is the same module as `"tsv:fs"` |

### Stage 28 (owner's later instruction, 2026-12-04)

- **`tsv:` is the canonical form for TSX-VM's own standard modules, and every future library uses `tsv:`, never `node:`.**
- `node:` is accepted only for modules Node has (fs, fs/promises, path, process, buffer, crypto, url, net, http). `node:tdbc` (and di, decorators, logger, dotenv, flow, iter, test...) is a compile error suggesting `tsv:`. Nothing in the repo relied on it besides one doc sentence, so it was rejected.
- `tsv fix` rewrites only `node:` by default; `--bare` also rewrites bare standard names (optional, off by default). Details in spec/fix.md.

## Stage 29: Snowflake IDs in `crypto`

Added by the owner after stage 16. It runs after stage 28.

| Topic | Decision |
|---|---|
| Format | **classic Twitter layout**, 64 bits: 41 bits of milliseconds since a configurable epoch (default 2020-01-01T00:00:00Z), 10 bits of machine id (0-1023), 12 bits of sequence (4096 ids per millisecond per machine) |
| Type | **`gen.next()` returns a `bigint`**, exact; **`gen.nextString()`** returns the decimal string, the form APIs and JSON use |
| Clock moving backwards | **wait until it catches up**: for a small step back the generator waits, without blocking other fibers, until it is past the last timestamp; for a large one it throws a clear error. It never repeats an id |
| Waiting vs a synchronous `next()` (asked 2026-12-03) | **logical clock**: `next()` stays synchronous; on a small step back (up to `Snowflake.maxBackwardMs`, 5000 ms) or when the 4096 sequence of a millisecond runs out, it continues from the last timestamp (+1) instead of waiting; ids never repeat nor decrease; a larger step back throws |
| Where it lives (owner, 2026-12-03) | in the `crypto` module: `import { Snowflake } from "tsv:crypto"` |

### Stage 29 (taken without consultation)

- `new Snowflake(machineId = 0, epoch = 1577836800000, clock = Date.now)`: the third parameter injects the clock, for tests. An invalid machine id or epoch throws `RangeError` in the constructor; an epoch in the future throws on `next()`, as does a timestamp beyond 41 bits.
- Written in TSX-VM over `bigint` multiplication (the language has no `<<` or `&`), with no new native and no bytecode change.

## Stage 31: native primitives for drivers written in TSX-VM

Added by the owner on 2026-12-03, after TDBC (stage 30). Its purpose is to let
stage 32 write a database driver (Postgres first) **in TSX-VM, over `net`, with
no cgo**. Everything here is native (Go, in vm/) because doing it in the
language would be slow or impossible; the protocol logic stays in TSX-VM.

| Topic | Scope |
|---|---|
| Binary `Buffer` access | the Node methods `readUInt8/16/32`, `readInt8/16/32`, `readBigInt64`/`readBigUInt64`, `readFloat`/`readDouble`, each in `BE` and `LE`, and the matching `write*`, with Node's offset and range errors. `readUInt32BE` returns `number`, the 64-bit ones `bigint` |
| `crypto.pbkdf2` | `pbkdf2(password, salt, iterations, keylen, digest): Promise<Buffer>` and `pbkdf2Sync`, as Node, running on a goroutine like Argon2 (SCRAM-SHA-256 needs it) |
| TLS in `net` | `connect({ host, port, tls: true, servername?, ca?, rejectUnauthorized? })` and `socket.startTls(options)`, which upgrades an open socket in place (Postgres and SMTP negotiate TLS after a plain request). Certificates are verified by default against the system roots. Still gated by `--allow-net` |
| Framed reads | a native buffered reader on `Socket` (`readExactly(n)` and a length-prefixed message reader), so a driver does not reassemble chunks byte by byte in the language |

### Stage 31 completed (2026-12-18)

Taken without consultation where the entry above left it open; no bytecode change.

| Topic | Decision |
|---|---|
| `pbkdf2` | `pbkdf2Sync(password, salt, iterations, keylen, digest): Buffer` and Node's callback form `pbkdf2(..., callback)`; the Promise form is `promisify(pbkdf2)` (`pbkdf2$promisified`), as in Node, not the `Promise<Buffer>` the table above sketched. password/salt are `string \| Uint8Array`. Digests: sha1, sha224, sha256, sha384, sha512, md5 (blake refused). Errors with Node's `code`: `ERR_OUT_OF_RANGE` (`BufferRangeError`), `ERR_CRYPTO_INVALID_DIGEST` (`BufferTypeError`). Bounds (Node: 2^31-1): iterations 1..2^25, keylen 0..1 MiB, iterations x ceil(keylen/digest size) <= 1e8. The async form runs on a goroutine under the Argon2 semaphore, on private copies. No `crypto.subtle`, so no `deriveBits`. |
| TLS client | `connect({ host, port, tls: true \| { ca, servername, rejectUnauthorized, alpn } })` is a plain connect (`CheckNet`) followed by `socket.startTls()`; the handshake runs on a goroutine (30 s limit) and swaps the socket's conn on the VM's turn. TLS 1.2+, system roots unless `ca`; `ca: { path }` goes through `CheckPath`. Name checked: `servername`, else the host; an IP is checked against IP SANs, no SNI. `rejectUnauthorized: false` is allowed, documented as insecure. Failures are `NetError` with Node's codes (`UNABLE_TO_VERIFY_LEAF_SIGNATURE`, `DEPTH_ZERO_SELF_SIGNED_CERT`, `CERT_HAS_EXPIRED`, `ERR_TLS_CERT_ALTNAME_INVALID`, `ETIMEDOUT`, `ERR_SSL_HANDSHAKE_FAILURE`). `encrypted`, `alpnProtocol`, `tlsVersion`, `getPeerCertificate()` (CN, issuer CN, valid_to, fingerprint256). Limit: nothing may read or write during `startTls`. |
| TLS server | `listen({ tls: { cert, key } })` wraps the listener with `tls.NewListener` (TLS 1.2+, handshake on the first read); no ALPN, no client certificates. |
| `MessageReader` | In `tsv:net`, written in TSX-VM over a `ByteSource` (`read(): Promise<Uint8Array \| null>`; a Socket fits). Frame = `lengthOffset + length` (`lengthIncludesSelf`) or `header + length`; big-endian by default, `littleEndian` option; `maxMessage` default 64 MiB, checked as soon as the header is known (`EMSGSIZE`); a length under the header is `EBADMSG`; a stream cut inside a frame is `ECONNRESET`. Chunk list, one copy only for a frame spanning chunks. The `readExactly(n)` of the table was not built. |
| Finding for stage 32 | The language has no bitwise operators, and SCRAM needs a byte XOR for the client proof (`examples/scram.test.tsv` does it with arithmetic). A native `Buffer` xor or bitwise operators would make the driver simpler. |

## Stage 32: Postgres driver for TDBC in TSX-VM

Implements the TDBC `Driver` interface in TSX-VM over `net` using stage 31:
the extended query protocol (Parse/Bind/Describe/Execute/Sync), SCRAM-SHA-256
and md5 authentication, the main type OIDs (int2/4/8, float4/8, numeric as
string, text/varchar, bool, bytea, timestamp/date as string, json as string,
uuid), SQLSTATE error codes in `TdbcError.code`, and TLS (`sslmode`). Tests
run against a real server only when `TSV_TEST_DATABASE_URL` is set; the URL is
never written to the repository.

Owner, 2026-12-18: the driver lives in its own package, `tsv-pg`
(`github.com/diogofranco85/tsv-pg`), consumed with `tsv add`, not in the
standard library. Missing primitives it needs go into the stdlib here.

## Stage 33: `?:`, `??` and `||`/`&&` as in TS

Added by the owner on 2026-12-03. Today `?:`, `??`, `??=`, `||=`/`&&=` and
boolean `||`/`&&` already work; what is missing is checked below (2026-12-03):
`s || "default"` on a `string` or `number` is an error ("requires boolean"),
`v || "x"` on `string | null` is refused, and `cond ? "a" : 2` is an error
("the branches of '?:' must have one type").

| Topic | Decision |
|---|---|
| Truthiness (asked 2026-12-03) | **controlled**: `\|\|`, `&&`, `!`, `if`, `while`, `do`, `for` conditions, `?:` conditions and `\|\|=`/`&&=` accept `boolean`, `string`, `number`, `bigint` and `T \| null` of those (and of any object type, where only `null` is falsy). The falsy values are exactly `null`, `false`, `""`, `0`, `-0`, `NaN` and `0n`. A plain object, array, function or class instance that cannot be `null` stays a compile error (it is always truthy, which hides bugs). This is a fixed, documented rule, not a conversion: no value changes type |
| Result type | `a \|\| b` and `a && b` give the type of the operands, never a conversion to boolean: `string \|\| string` is `string`; `(string \| null) \|\| string` is `string` (null removed from the left, as narrowing); `a && b` is `b`'s type joined with the falsy part of `a` |
| Mixed branch types (asked 2026-12-03) | **become a union**, as in TS: `cond ? "a" : 2` is `string \| number`, and so are `a \|\| b` and `a ?? b` with different types. A contextual type still wins when present |
| Narrowing | `if (s)` narrows `string \| null` to `string` in the then-branch; `if (!s)` narrows the else-branch. `x && x.length` narrows `x` on the right |

## Stage 34: the events library (`tsv:events`)

Added by the owner on 2026-12-04, refining the EventEmitter proposal made
after stage 16. Import name: `tsv:events` (bare `events` too, and `node:events`,
since Node has the module).

| Topic | Decision |
|---|---|
| Typing (asked 2026-12-04) | **a typed event map**: `class EventEmitter<Events>` where `Events` maps each event name to its listener type, e.g. `interface ServerEvents { request: (req: Request) => void; close: () => void }`. `on("request", fn)` checks `fn` against `ServerEvents["request"]`, and `emit("request", x)` checks the arguments; an unknown name or wrong arguments are compile errors |
| Language support it needs | **`keyof T`** (the union of `T`'s property names as string literals) and **indexed access types `T[K]`**, with `K extends keyof T` as a generic bound. They are added to the language in this stage, sound and general (usable outside events), with monomorphization as usual. Spreading a listener's parameters to `emit(name, ...args)` needs rest parameters, which do not exist: `emit` takes the listener's arguments as a tuple or the stage adds rest parameters for this case; decide at design time and record it |
| API | Node's names: `on`/`addListener`, `once`, `off`/`removeListener`, `emit` (returns whether there were listeners), `prependListener`, `removeAllListeners(name?)`, `listenerCount`, `eventNames`, `setMaxListeners` (a leak warning on stderr past it, default 10). Listeners run synchronously in registration order, as in Node; a listener that throws propagates out of `emit`. `once(emitter, name)` returning a Promise of the arguments, for `await` |
| `"error"` event | as Node: emitting `"error"` with no listener throws the error |
| Implementation | written in TSX-VM (AGENTS.md: what can be written in the language must be), no new native and no bytecode change expected beyond what `keyof`/indexed types need in the checker |
| VM events in `process.on` (asked 2026-12-04) | **`exit` and `beforeExit`** only. `process.on("exit", (code: number) => ...)` runs when the program ends, synchronous code only (an await or timer inside is not waited for, as in Node). `"beforeExit"` runs when the event loop empties, with the exit code; it may schedule more work, and runs again when the loop empties again. Not in this stage: `uncaughtException`, `unhandledRejection`, `warning` |
| `process` | `process.on` keeps the signals it has (`SIGINT`, `SIGTERM`, `SIGHUP`) and gains the two events; `process` does not become a full EventEmitter subclass unless that falls out naturally |
| Decorators in the core (asked 2026-12-04) | **NestJS style, with DI**: the events module ships its decorators, usable with no extra library. `@OnEvent("user.created")` on a method of an `@injectable` (or `@singleton`/`@scoped`) class: when the container creates the instance, each marked method is subscribed to the container's emitter, and unsubscribed when the instance is disposed (scoped/transient lifetimes). `@OnEvent(name, { once: true, prepend: true })` mirror `once` and `prependListener`. Without DI, `emitter.subscribe(obj)` subscribes every `@OnEvent` method of an object and returns a function that unsubscribes them |
| Typing of `@OnEvent` | the event map is named on the class or the decorator (e.g. `@OnEvent<AppEvents>("user.created")`, or a typed key object as `MetadataKey` does), so the checker verifies at compile time that the event exists and that the method's parameters match `AppEvents["user.created"]`; a mismatch is an error at the decorator with file:line:col |
| What it needs | decorators today only attach metadata (stage 18) and can read a member's name but cannot call it. This stage adds **a typed bridge**: for each method carrying a decorator that asks for it, the compiler generates a small function `(self, ...args) => self.method(...args)` with the method's exact signature, stored in the metadata and callable by the library through a typed handle. Decorators still never replace or alter the class or the method (stage 18 rule kept); the bridge is read-only access. Record the exact design in the stage, and make sure DI singletons, scoped lifetimes and hot reload (a changed handler body is live) keep working |
| Container emitter | the DI container gets one emitter per container (child containers see the parent's events, or not: decide and record), resolvable as `EventEmitter<AppEvents>` or through a token, so services publish with `emitter.emit(...)` and handlers receive |

## Stage 34a (taken without consultation)

| Topic | Decision |
|---|---|
| Emit signature | option (a): **rest parameters** plus `Parameters<F>`, so `emit("data", "x")` is the Node API |
| `keyof T` | interface, object type or class (public fields and methods; no accessors, privates, statics). A union, nullable, tuple or primitive operand is a clear error (TS gives the common keys of a union; not done, there are no intersections). On a type parameter it is resolved per instance after substitution, so the checker has no deferred type. `keyof` of a class named in a signature before its layout exists is read from the declaration; `C["x"]` there is an error that says so |
| `T[K]` | `K` a string literal, a union of them or `keyof T`; a non-key is `"x" is not a property of E` at the key (inside a union, at that member); a non-literal key is refused. Optional members keep `| null`; a method gives its function type |
| `K extends keyof T` | inferred from a string-literal argument, keeping the literal (a union when two arguments disagree). A `string` argument is a dedicated error; a literal that is not a key is the ordinary constraint error. A parameter typed `E[K]` that is a function is the context of an unannotated arrow |
| Instances of `K` | one monomorphized instance per distinct `K`. No sharing for type-only uses: that needs a parameterized instance cache and is not worth it before 34b measures it |
| Runtime `K` | a plain `string` |
| Rest parameters | the last parameter, array or tuple typed (after substitution), not optional, no default, no named arguments with it, and not together with optional parameters; only on declared functions and methods (incl. generic). Not on function types, arrows, function expressions, constructors: those keep an error. A rest parameter is a normal array/tuple parameter in the signature and function type |
| Rest codegen | the call site (checker) packs the trailing arguments into an `ArrayLit`; no new opcode, bytecode version unchanged. A tuple rest is checked as a tuple literal, with arity and argument-numbered errors |
| Spread in calls | only `f(...xs)` and `f(a, ...xs, b)` into an **array** rest (the existing array-spread lowering); into a tuple rest, fixed parameters or non-rest functions it is an error. Spread in object literals stays unsupported |
| `Parameters<F>` | the only utility type; `F` a non-null function type; a user type named `Parameters` shadows it |
| Not done | rest through function-value or interface-method calls (a rest function's type has the array as a plain last parameter, so call it with an array); inference of `T` from a rest `...xs: T[]` works from non-spread elements only |
| Byte-identical | every example and stdlib module builds identically to HEAD, except `stdlib/modules/path.tsv`, which HEAD refused as user code (it declares rest parameters) |

## Stage 34b (taken without consultation)

| Topic | Decision |
|---|---|
| Storage of listeners | one `Map<string, Listener[]>` in `stdlib/modules/events.tsv`, where `Listener` is an abstract class and each entry a `Typed<F>` holding the function. A lookup by event name `K` reads it back as `Typed<Events[K]>` with the library-only `cast<T>` (no runtime work), the same argument as the DI container: the name is the only way in, so the entry was stored with that type. No `any`, no runtime check of user values |
| Calling a stored listener | a new library-only form `applyArgs(fn, args)` (`compiler/check_trait.go`): `fn` and `args` are variables, `args` a tuple assignable to `fn`'s parameters; it is desugared to `fn(args[0], ..., args[n-1])` from the types, so the arity is proved by the checker. No new opcode |
| `once()` listener | the converse form `collectArgs<F>(fn)`: an arrow of type `F` that packs its arguments into a tuple and calls `fn(tuple)`. Library-only, desugared, no opcode. The rejection on `"error"` is a second kind of entry (`Waiter`) in the same table |
| One native | `Events.firstError(args)` returns the first element of the emit tuple when it is an `Error`, else null (the `"error"` rule). It is an `isError` test of a library value, not of user types; it is `$any`-typed so only the library can call it |
| `off` | removes the last-added registration whose function is `===` the one given (Node 18 semantics); `once` entries match too, as in Node |
| `emit` | works on a snapshot (`list.slice()`); a `once` entry is removed before it is called; returns whether there was a listener. Throws from a listener propagate, later listeners do not run (as Node) |
| Max listeners | default 10; one warning per event name on stderr (`MaxListenersExceededWarning: ...`); `0` disables. The text is Node's without the stack |
| Not done | `captureRejections`, `rawListeners`, `newListener`/`removeListener` events, `EventEmitter.on` async iterator, symbols as names. `node:events` exports only `EventEmitter` and `once` |
| `process.on` typing | `process.on<K extends keyof ProcessEvents>(name: K, h: ProcessEvents[K])`; an unknown signal is now a compile error (the old runtime `TypeError "unknown signal"` stays for hand-written bytecode). The handler of `exit`/`beforeExit` may declare 0 or 1 parameters (the VM checks `ParamCount <= 1`) |
| `beforeExit` | runs when the loop empties, with code 0, in registration order, each in a fiber with microtasks drained after it. If it left a timer, host operation, listener or microtask pending, the loop runs again and the event fires when it empties again. Not on `process.exit`, not after an error |
| `exit` | runs once on normal end (code 0), `process.exit(n)` (n) and an uncaught error (1; the error is then still reported, as in Node, which also runs `exit` after an uncaught error). Not on interrupt (Ctrl+C). Only synchronous work: the handler fiber runs to its first await, and timers/microtasks it leaves never run. `process.exit(m)` inside a handler ends the program with `m` at once (`m.exiting` blocks re-entry), skipping the remaining handlers. An error thrown by an `exit` handler is the program error |
| `process.exitCode` | does not exist in this VM; not added |
| Recursion | none: `exit` and `beforeExit` handlers are started with `startFiber`/`run` from the end of `Machine.Run`, outside the interpreter loop |
| REPL | `ReplRun` uses `runMain`, so `exit` handlers do not run on each REPL line |
| For 34c | `EventEmitter` has `rawWait(name, l)`/`rawDrop(name, l)` to register and remove a `Listener` object; a decorator-bound listener can be a `Typed<F>` kept by the subscriber and removed with `rawDrop`. `Typed<F>` and the table are module-private; `subscribe(obj)` should live in the same module |

## Stage 34c (taken without consultation)

| Topic | Decision |
|---|---|
| Event map | **required** as the type argument, `@OnEvent<AppEvents>("name")`, an interface; the decision text allowed "class or decorator", the decorator was chosen (no class-level declaration to keep in sync). An omitted argument is a compile error |
| Where it applies | public instance methods only; class, field, parameter, `static`, accessor and non-public methods are errors at the decorator |
| Signature | the method's parameters must accept the event's (parameter contravariance); declaring fewer is allowed, as for a listener |
| Bridge | the checker rewrites the decorator into `onEventBind` with a generated typed closure; no opcode, no bytecode change. `typeIndex<T>()` now also takes a named interface |
| `subscribe(obj)` | returns an unsubscribe function (as decisions for 34 say); the class is the static type of `obj`; superclass handlers first; only hooks of the emitter's own event map; an override is called virtually |
| DI | `container.events<E>()` (lazy, one per map); a child container shares its parent's emitter (nearest ancestor that has one, else the root's); `useEvents<E>(emitter)` replaces it. The instance is subscribed to the emitter of the container that owns it (a singleton: where registered) and unsubscribed on that container's `dispose` or the scope's end. `diRegisterClass` takes a `wire` argument |
| Hot reload | handler bodies are ordinary method bodies, called through the bridge: a changed body is live; hooks are registered when the class declaration runs |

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
- Stage 11b, generic arrows: only `const name = <T>(x: T): R => ...` at top
  level, with a return type, as a generic function named `name`. Closest to
  TS; a generic arrow as a value would need a generic function value.
- Stage 11b, `static` members of a generic class: refused. `Box.make` does
  not say which `Box`; TS allows it but the static side has no type
  parameters there either.
  Revised in stage 47 (owner, 2026-12-17): static **methods** are allowed in a
  generic class, as in TS; the class's type parameters are not in scope there
  (compile error), and a static method declares its own (`Seq.from<T>`).
  Static fields and static accessors stay refused.
- Stage 11b, generic methods: instantiated per use, not virtual; cannot be
  abstract, static-overriding or in interfaces. A virtual table slot per
  instantiation is not knowable at class layout.
- Stage 11b, generic bodies are checked per instance, not once abstractly
  (`ponytail` in compiler/generics.go).
- Stage 11b, library callbacks: inside `stdlib/array.tsv` a call through a
  function value may pass more arguments than the value takes; the extras
  are dropped. This is how `xs.map(x => ...)` keeps JS semantics.

- Stage 12. `then` takes a single callback; a rejection is handled with
  `catch`. Reason: the second callback needs `Promise<A | B>` results, which
  need unions of promises.
- Stage 12. `new Promise<T>` requires its type argument. Reason: inference
  from the surrounding context is not implemented for constructors.
- Stage 12. Every `await` goes through the microtask queue, even on a settled
  promise, as in JS (`await` of a settled promise takes one turn). Reason: it
  is what keeps `a b c` ordering.
- Stage 12. An async frame becomes its own fiber when it first suspends, so a
  fiber is created only for work that really waits. `YIELD` goes at the head
  of every loop of a program with async code, and only ticks the virtual
  clock; it never runs timers or microtasks, so a macrotask runs to
  completion as in JS and narrowing stays sound.
- Stage 12. A delay under 1 ms (or NaN) is 1 ms, as in Node, so
  `setTimeout(f, 0)` and `setTimeout(g, 1)` keep their order.
- Stage 12. A blocked fiber left over after the entry fiber finished is not a
  deadlock (the losers of a race); only the entry fiber blocked is.
- Stage 12. `console.log` of a promise shows an error's header, one line, not
  its stack, and `Promise<void>` prints `Promise { null }`.
- Stage 12. The library's `settle` and the combinators watch each input with
  a fiber of their own, so a deadlock report names those helper fibers too.

- Stage 13. `internal` syntax: `export internal function f() {}`, a contextual
  word between `export` and the declaration (also `class`, `const`, `let`,
  `interface`, `type`, `enum`). Closest to TS, which has no such thing; the
  alternative `@internal` JSDoc is a comment and cannot be enforced.
- Stage 13. Paths and diagnostics: a file is named in messages and stack
  frames by its path relative to the entry file's directory (the entry by its
  base name), so output does not depend on where the project lives. A path to
  a module in another tree uses `../`.
- Stage 13. A module's globals are named `file.tsv:name` in the bytecode, so
  two modules can both declare `const x`; the entry module keeps plain names.
- Stage 13. `export default` of an expression declares a constant called
  `default`; `export default function () {}` and `class {}` get that name too.
  `export *` skips `default`, as in ES; an explicit export wins over `export *`.
- Stage 13. `import type` and `type` specifiers are accepted and import the
  same bindings (a type has no runtime value anyway). `export * as ns` is not
  supported.
- Stage 13. Standard globals link on mention: any file with the identifier
  `Map`, `Set`, `JSON`, `Date` or `process` links that module; a declaration
  of that name in the file shadows the library's. Reason: Map and Set must be
  globals as in JS, and a program that never says them must not pay for them.
- Stage 13. `process.env` is `process.env.get("NAME"): string | null`, not
  `process.env.NAME`. Reason: TSX-VM has no index signatures, so a property
  read of an unknown name cannot be checked and `string | null` per property
  is impossible; `get` keeps the permission check per name and the null.
- Stage 13. `JsonValue` = `null | boolean | number | string | JsonArray |
  JsonObject`, two library classes, instead of `JsonValue[] | { [key: string]:
  JsonValue }`. Reason: index signatures are not implemented; this is the
  minimum that types a recursive JSON value. Narrow with `instanceof`.
- Stage 13. `Map`/`Set` `keys()`, `values()`, `entries()` return arrays
  (snapshots), not iterators, and `forEach` visits a snapshot; there are no
  generators yet. `for...of` over a Map walks `entries()`, over a Set `values()`.
- Stage 13. `Map` and `Set` are `final` classes; `new Map(entries)` takes an
  array of `[K, V]` tuples (no iterable protocol). `Set.forEach` passes the
  value as both arguments, as JS does.
- Stage 13. `JSON.parse<T>` ignores extra fields, requires non-optional ones
  (`$.f: missing field`, a message of ours; V8 has none), refuses classes and
  recursive types at compile time. `stringify` writes a class instance's
  fields in slot order, omits function-valued fields, `NaN` and infinities
  become `null`, `bigint` throws `TypeError`; no replacer, no `toJSON` call.
- Stage 13. `Date`: the local-time methods use the host time zone (`TZ`); the
  UTC ones never do. `toISOString` of an invalid date throws `RangeError`;
  only ISO 8601 strings parse. Years 0-99 are not remapped to 19xx.
- Stage 13. Denied permission is a catchable `PermissionDenied extends Error`;
  an I/O failure is `FsError extends Error` with `code`. The scope named in the
  message is the path as the program wrote it. A scope matches a path or a
  directory that contains it after resolving both against the working
  directory and cleaning `..` and following symlinks, so a link cannot escape the grant.
  Two `export *` providing the same name from different declarations is a
  compile error, as in TS2308.
- Stage 13. `fs` reads and writes UTF-8 strings only (no Buffer); the
  `encoding` argument is accepted and ignored. `fs/promises` has `access`
  (resolving to a boolean instead of rejecting), `readFile`, `writeFile`,
  `appendFile`, `mkdir`, `readdir`, `rm`, `stat`.
- Stage 13. Optional parameters (`x?: T`) and `...rest` parameters exist on
  functions only inside the embedded standard library (`readFileSync(p,
  encoding?)`, `path.join(...parts)`); user code keeps the earlier rule.
- Stage 13. Bytecode version 5 adds the file table and a file index per line
  entry. No opcode changed; the old `line n` frames remain for the preludes.
- Stage 13. Standard module sources are embedded in `stdlib/modules/` and
  declare their natives with `native "Key" function name(...): T;`, a form
  only embedded sources may use; `stdlib/*.d.tsv` keep the older natives.

- Stage 14. Examples: `examples/interpreter/` (four modules), `examples/inventory.tsv`
  and `examples/jobs.tsv`, each with an exact-output test in `cli/e2e_test.go`.
  Reason: the task asked for them; the jobs queue uses the VM's timers, which
  `tsv run` drives on the real clock, so its test runs it on a virtual clock and the delays are plain.
- Stage 14. Bug fixed: an exported type alias was resolved with the importer's
  names, so `export type U = A | B` failed with `unknown type "A"` when `A`
  was not itself imported. An alias now resolves in its own module
  (`compiler/check.go`, regression test in `compiler/module_test.go`).
- Stage 14. Spec review: stale `[stage N]` markers in `grammar.ebnf` became
  "not supported yet" (they marked features still refused), the disassembler
  sample and trace samples in `bytecode.md` and `concurrency.md` now show the
  `file:line` frames and the v5 header, and `opcode.go` says v5.

## Stage 16a: taken without consultation

- Stage 16a. No bytecode version bump. Reason: no opcode, field or format
  changed; the work is natives plus library modules (`spec/bytecode.md`).
- Stage 16a. `golang.org/x/sys` is in `go.mod` as an indirect dependency.
  Reason: `x/crypto/blake2b` and `argon2` import `x/sys/cpu`; Go will not build
  without it. Only argon2 and blake2b of `x/crypto` are used.
- Stage 16a. `readFileSync(path)` / `readFileSync(path, enc)` and
  `digest()` / `digest(enc)` are two functions each, the second named
  `name$text`, chosen by the checker from the argument count. Reason: one
  signature per name, and `Buffer | string` would force a narrowing at every
  call, which defeats the Node-like API. The options-object form
  `{ encoding: "utf8" }` is not accepted.
- Stage 16a. Only `Uint8Array` exists, not `ArrayBuffer` or the other typed
  arrays. `subarray` shares memory; `slice` copies. A view is accounted at
  its own length.
- Stage 16a. `for...of` over a `Uint8Array` walks `values()` (a snapshot
  array) and over a `URLSearchParams` walks `entries()`.
- Stage 16a. `dotenv.parse` returns `Map<string, string>`. Reason: no index
  signatures, so a plain record cannot have arbitrary keys; a Map is the
  closest sound form. With several `path` entries the last file wins, the same
  as `--env-file`, as the owner decided (dotenv itself lets the first win).
- Stage 16a. Typed environment reads are `process.env.required(name)`,
  `int(name, fallback?)` and `bool(name, fallback?)`, with errors that name the
  variable. `process.env.set`/`delete` change what the program sees, not the
  real environment of the OS process.
- Stage 16a. `--env-file` files are read without `--allow-read` (the command
  line is the user's explicit request); reading the variables in the program
  still needs `--allow-env`. A failing `--env-file` aborts before the run.
- Stage 16a. A `${X}` in an env file sees the process environment before the
  file's own `X` (the environment wins, as the precedence rule says), unless
  `override` is true. A variable naming itself reads the environment; any other
  cycle is an error naming the chain.
- Stage 16a. `config()` returns `{ parsed, error }` and never throws for a
  missing file or a denied permission, as dotenv. `process.env` itself throws
  `PermissionDenied`.
- Stage 16a. Logger: module `logger`, function `createLogger({ level, clock,
  write })`. The numeric pino levels and `time` in ms are used, as the task
  said; the owner's earlier example showed `"level":"info"`, which the task
  text overrides. No `pid`/`hostname`. `Logger.kind` is a native only because a
  generic body is checked per instance and cannot branch on `typeof T`.
- Stage 16a. Signals: `SIGINT`, `SIGTERM` and `SIGHUP` only. A handler does not
  keep the program alive by itself (as in Node). The OS subscription is made
  when the first handler is added and released with the last.
- Stage 16a. `hashPassword` has a fixed 16-byte salt and a 32-byte key.
  `verifyPassword` caps the costs it reads from a hash (1 GiB, 64 passes, 16
  lanes) so a hostile hash cannot exhaust the machine.
- Stage 16a. `URL` fields are read-only (no accessors yet) and `searchParams`
  is linked to its URL through a closure. IDNA, IPv4 forms and IPv6
  compression are not implemented (listed in `vm/url.go`). `JSON.stringify`
  does not call `toJSON`, so a URL inside an object is written as its fields.
- Stage 16a. Standard-library methods may now declare trailing optional
  parameters on instance and static methods, not only on functions (a call
  omitting them passes `null`).
- Stage 16a. New error class `InvalidCharacterError extends Error`, thrown by
  `btoa` and `atob` (the Web's DOMException of that name).
- Stage 16a. Argon2 is tested at the primitive level against the reference
  vectors that ship with `golang.org/x/crypto/argon2` (derived from the
  reference implementation) with a plain password and salt; the RFC 9106
  vector itself needs the optional secret and associated data inputs, which
  the password API does not expose.

## Gaps found by stage 14 examples

| Idiom | Workaround used | Stage that should cover it |
|---|---|---|
| a field (`this.parent`) is never narrowed: `this.parent === null ? ... : this.parent.m()` is rejected | copy the field into a `const` first | none; by design (types.md §8 "Members") |
| unannotated field initializers such as `private m = new Map<K, V>()` | annotate the field: `private m: Map<K, V> = new Map<K, V>()` | field inference from generic `new`, not scheduled |
| `while (this.queue.length > 0) { const x = this.queue.shift() ... }` | `shift()` is `T \| null`, so test it for null and return | by design (honest return types) |
| `a ? "x" : n` with a string and a number | `String(n)` | by design (no implicit unions in `?:`); `const s: string \| number = b ? "x" : n` also works, and `?:` between two classes does infer a union (types.md §8): the asymmetry is intended |
| labels, `&` types | not used | listed as "not supported yet" in `grammar.ebnf`; no stage is assigned (destructuring, spread and rest parameters exist: see their sections below) |
| a function named `eval` | renamed `evaluate` | by design (`eval` is banned) |

## Stages not completed

*(Each entry: stage, what failed, what depends on it.)*

- Stage 20. Not done in this cut: `Option` helpers beyond `T | null` (the
  Result module has only `Ok`, `Err` and `unwrapOr`), generic traits, default
  methods on generic classes, generic extension methods, deep `Readonly<T>`
  and deep `as const`, named arguments through a function value, and rest
  patterns (`[a, ...rest]`) in `match`.

## Stage 16b: taken without consultation

- Stage 16b. No bytecode version bump (see `spec/bytecode.md`, "Stage 16b").
- Stage 16b. `--allow-net` scopes are `host`, `host:port`, `[v6]` or
  `[v6]:port`; the bare flag grants every destination. A malformed value
  (`host:99999`) fails before the program runs. DNS names are checked as
  written; a name is allowed by a grant naming that name, or, when only IP
  grants exist, by every address it resolves to being granted. A name grant
  never allows an IP and an IP grant never allows a name by itself.
  Listening checks the bind address as written; a port 0 bind is allowed by a
  grant for that host with any port. The denial of a bind to port 0 suggests
  `--allow-net=<host>`. Redirects and each connection pass the same gate, and
  the transport ignores the proxy environment variables.
- Stage 16b. `net` is a minimal promise API (`connect`, `listen`,
  `Socket.read/write/close`, `Listener.accept/close`), not Node's event
  emitters: TSX-VM has no event objects, and `await socket.read()` in a fiber
  reads the same while keeping one owner of every byte. `read()` and
  `accept()` resolve to `null` at the end. `listen` binds at once and throws a
  denied or busy address.
- Stage 16b. `Body` is its own class: `read()` (one chunk, `null` at the end),
  `bytes()`, `text()`, `json<T>()` (read once, a second call throws
  `TypeError: Body is unusable: Body has already been read`), and
  `bodyUsed`. `Request` and `Response` expose `text()/json<T>()/bytes()` and
  `body`. There is no `bodyUsed` getter on them (getters do not exist yet):
  read `res.body.bodyUsed`. A response without a body has an empty `Body`,
  where the Web has `null`.
- Stage 16b. Streaming responses are built with `Response.stream(next, init?)`
  where `next(): Promise<Uint8Array | null>` yields chunks (chunked encoding);
  if it throws, the connection is cut.
- Stage 16b. `fetch` failures reject with `FetchError`, a `TypeError` subclass
  whose message is `fetch failed` and whose `cause` is a string
  (`connect ECONNREFUSED 127.0.0.1:1`); `PermissionDenied` is thrown as is.
  `redirect: "error"` and more than 20 redirects also give `fetch failed`.
  `AbortSignal` and a timeout wait for stage 21 cancellation.
- Stage 16b. `serve(options, handler)` returns a `Server` with `port`,
  `hostname`, `close()` and `finished`. `close()` stops accepting, finishes
  the requests in flight, and `finished` resolves then. A throwing handler
  gives a 500 `Internal Server Error` (no detail in the body) and the error
  and trace go to stderr. `serve` is generic over `R extends Response |
  Promise<Response>`, so a synchronous handler works.
- Stage 16b. A static and an instance member of one class may now share a name
  (`Response.json(v)` and `res.json<T>()`), as in JS.
- Stage 16b. The loop flushes buffered stdout before it blocks, so a server
  that prints "listening" is seen while it runs.
- Stage 16b. Not done (TLS, HTTP/2 and HTTP/3 servers came in stage 36): `AbortSignal`, `FormData`,
  `Blob`, `ReadableStream`, cookies, caching, keep-alive between fetches,
  request size limits, UDP.

- Stage 16b review: a request whose URL cannot be built (a malformed Host such
  as `a:b`) is answered 400 at once. A request's `url` is built from the
  request line when it is in absolute form, else from `http://` + Host + target.
  `fetch` reads a response body whose declared length is at most 64 KiB right
  away and closes its connection, so a program that checks only `res.status`
  does not leak descriptors; larger or unsized bodies stay open until read or
  closed (a limit). DNS failures report `getaddrinfo ENOTFOUND <name>`.

## Stage 17: decisions taken without consultation

- Alias import rule: an alias import names a `.tsv` file or a directory with
  an `index.tsv` (a trailing `/` or a directory path); an exact alias maps to
  its target as written. Consistent with the stage-13 extension rule.
- Equal specificity means equal prefix length between two wildcard patterns;
  an exact pattern always beats a wildcard.
- `tsv.config.json` is JSONC; `tsv.package.json` is strict JSON, because the
  commands rewrite it and would lose comments. Unknown keys are errors in both.
- Hosts other than github.com, gitlab.com and codeberg.org: any dotted host
  with `host/owner/repo`, cloned from `https://<module>.git`; no
  longest-prefix discovery of the repository (the manifest names the module).
- Test hook: the `TSV_GIT_REWRITE=<prefix>=<replacement>` environment variable
  maps a module prefix to a local path. It is mentioned only as a testing note.
- MVS with commit hashes: they cannot be ordered, so differing versions with a
  hash are a conflict unless the project's own manifest settles it.
- `tsv.sum` lists every node of the graph (go.sum style), and `tsv tidy` and
  `tsv get` drop lines of nodes that left the graph.
- `tsv get` without a version takes the highest semver tag of the repository
  (`git ls-remote`); `tsv tidy` does the same for a newly found import.
- `tsv get` creates a `tsv.package.json` in the current directory when none
  exists above it. Vendor is read instead of the cache whenever `vendor/`
  exists next to the manifest.
- `envFiles` of the manifest are paths relative to it and apply to `tsv run`
  of a source file when no `--env-file` is given.
- Pre-release semver tags compare as plain strings (`ponytail:` in the code).

## Stage 11c: value representation (taken without consultation)

- `Value` is a 16-byte struct `{bits uint64; p unsafe.Pointer}` instead of an
  interface. `unsafe` is confined to `vm/value.go`; `p` only ever holds nil or
  a pointer to a live Go object, so Go's collector keeps seeing every
  reference.
- Scalars (`number`, `boolean`, `i32`, `i64`, the TDZ marker) point `p` at a
  static per-kind sentinel header and keep their payload in `bits`, so they
  never allocate. `null` is the zero `Value` (`p == nil`).
- Strings stay outside the heap registry, without identity, wrapped in an
  immutable `*strBox` (the empty string shares one box). A `{data pointer,
  length}` encoding that would not allocate is a `ponytail:` in the code.
- Bigints enter the registry through `*bigBox` like any heap value, replacing
  the separate bigint maps. A bigint constant's box is built once at load,
  never enters the registry, is never poisoned (constants share the
  `*big.Int`), and is counted neither in `live` nor in `freed`.
- Reading a value as the wrong kind panics (`vm: Num read on Str`), as the
  failed type assertion did; the typed bytecode makes it a VM bug, not a
  program error.
- A frame's locals live on the fiber's operand stack, directly below its
  operands (`lbase`, `base = lbase + localCount`); fresh non-parameter slots
  are cleared to `null`. `ret` records where `sp` goes back when the frame
  leaves: `lbase`, or `lbase - 1` after `CALL_CLOSURE`, whose closure value
  sits under the arguments. An `AWAIT` split moves the frame's whole window to
  the new fiber.
- A native's `args` is a slice of the operand stack, capped at its length,
  valid only during the call: a native must neither retain nor append to it
  (an async native copies what its host goroutine reads). The arguments stay
  collector roots while the native runs.
- Profile-guided optimization is adopted: `cli/default.pgo` is versioned and
  `go build` picks it up by itself (`-pgo=auto`); regenerate it with
  `make pgo`, which profiles every `bench/*.tsv` through `TSV_CPUPROFILE`.
  Measured on `fib`: median 0.34 s -> 0.18 s sequentially (about 47 %) and
  about 21–35 % in interleaved A/B runs; `objects` stayed
  within noise (0.33 s -> 0.36 s sequential, A/B medians 0.48 s / 0.43 s).
- Closing measurement (2026-11-27, median of three `make bench` runs, wall
  time): `fib` 0.93 s -> 0.20 s, `objects` 0.76 s -> 0.35 s against 3b39d8b.
  `strings` (0.12 s -> 0.08 s) and `async` (0.11 s -> 0.07 s) gained less;
  strings still allocate a box.

## Stage 11d: compact number arrays (taken without consultation)

- Only `number[]` gets the compact form (tuples of numbers included);
  `boolean[]`, `i32[]` and `i64[]` stay boxed.
- The form is fixed at creation from the `ARRAY_LIT` repr; `concat` of mixed
  forms is boxed.
- `NEW_ARRAY` rejects repr `2` (its elements start as `null`).
- `--gc-stats` counts 8 bytes per compact slot, so `live`/`peak`/`allocated`
  are lower for programs with `number[]` (`bench/numeric.tsv` peak
  32 000 032 B -> 16 000 032 B) and 72 B higher for `Promise.all` users (see
  the next item).
- Two latent bugs surfaced and were fixed. `arrayRepr` marked `never[]` as
  number because `every` is vacuously true on a type with no parts; it now
  requires at least one part. `Promise.all` pushed `promiseValue(p)` of
  still-pending promises (`null` typed as `T`) into its `T[]`; it now
  snapshots the input promises and builds the result once all have settled.
  Same resolution order, values and rejection path; the snapshot array costs
  72 B more `allocated`/`peak` on `bench/async.tsv`.
- A tuple of numbers built by `JSON.parse<[number, number]>` is boxed, while
  a literal `[1, 2]` typed `[number, number]` is compact: a speed-only
  mismatch, no consumer depends on the form.
- `JSON.parse<number[]>`, `Bytes.toArray`, `Fs.stat` and host `[]float64`
  results are compact.
- Strings were measured and left for a later stage: `split` and formatting
  dominate their cost, not the box.
- Closing measurement (2026-11-30, `bench/numeric.tsv`, ten interleaved runs
  of develop 633a648 against 11d, medians): wall 1.27 s -> 0.93 s, rss
  134 MB -> 54 MB. Median of three `make bench` runs: tsv 0.99 s / 53 MB,
  node 0.25 s / 137 MB, python 0.84 s / 87 MB, go 0.35 s / 49 MB; `objects`
  unchanged (A/B medians 0.33 s / 0.30 s). The 0.5 s goal of the plan came
  from a pure-Go spike without interpreter cost and was dropped: the Go
  collector no longer shows in the profile, and what remains is the
  interpreter loop (`exec`, `push`/`pop`, `append` growth), the next stage.
- `cli/default.pgo` was regenerated with `make pgo` (now including
  `numeric`) and rejected: in 19 interleaved runs of each binary the new
  profile left `fib` equal (median 0.25 s / 0.25 s) but made `numeric`
  slower (0.82 s -> 0.95 s), so the committed profile stays.

## Stage 18: decisions taken without consultation

- Globals or imports: **both**. The names of the `decorators` module
  (`ClassDecorator`, `MethodDecorator`, `FieldDecorator`, `ParameterDecorator`,
  `MetadataKey`, `metadataOf`, `ClassHandle`, `TypeRef`...) are implicit
  globals, as `Map` and `JSON` are, and `import { ... } from "tsv:decorators"`
  works too. A `@` anywhere in a file links the module in. Reason: the form
  closest to TypeScript, where decorators need no import, without forbidding
  the explicit one.
- Metadata storage: **inside the key** (a `MetadataKey<T>` holds one `T` per
  target scope), not in a table on the class. Reason: the value type is `T`
  with no `any`, and the VM needs no new heap value.
- `metadataOf(C)` takes a **class name**: the checker rewrites the argument
  into the class's `ClassHandle`, since a class is not a value. A generic
  class cannot be named there.
- Inheritance is for **every target**, not only the class: a subclass sees the
  superclass's member and parameter metadata unless it sets the same key.
  `getAll` returns each class's value, base class first.
- Parameter decorators exist (TC39 has none, TS legacy has); they are allowed
  on methods, static methods and the constructor only, and `ctx.method` names
  the method (`"constructor"` for the constructor).
- Decorators are refused **inside a generic class** (each instantiation would
  run them again) and on constructors (decorate their parameters). Reason:
  per-instance runs would register the same class several times.
- Order inside a class: static members first, then instance members, each in
  source order, a parameter right after its own member (the constructor
  counts as a member at its source position); TC39 orders statics before
  instance elements, and parameters are our extension.
- A factory is evaluated right before it is applied, not all factories first:
  `@t("c1") @t("c2")` runs `eval c2, apply c2, eval c1, apply c1`, where TC39
  evaluates top-down first (`eval c1, eval c2, apply c2, apply c1`). It only
  shows when a factory itself has side effects. Recorded after the stage-18
  review; evaluating every factory first is the fix if it ever matters.
- Decorators run where the class is declared (still before the module's code
  that follows it), not hoisted ahead of the whole module: a decorator may
  use the constants declared above the class, as in TypeScript. A class
  decorated before the declaration of a key it uses is a `used before
  declaration` trap, like any global.
- A decorator that throws becomes an `Error` whose message is `decorator
  @name on Class.member (file:line:col) threw <error>`, thrown from the
  `decorators` runner, so the trace shows the module line of the class and
  one `@std/decorators.tsv` frame. The original stack is not kept.
- `TypeRef.kind` has seven values: `class`, `interface`, `primitive`,
  `array` (arrays and tuples), `function`, `union` and `null`. A generic
  instance is named after its generic (`Box`, with `args`), while its
  `classRef.name` is the instance's (`Box<number>`). A `Promise<T>` is of kind
  `class` with `classRef` null, as it has no layout.
- `ClassHandle` has one instance per class (so `===` and `Map` keys work);
  the class id it carries is a type table index.
- Bytecode version 6 (class metadata table), no new opcode: the decorators
  are plain calls. A v5 image is refused.
- Natives `Meta.className`, `Meta.superOf`, `Meta.refNames` and
  `Meta.refShape` are read-only views of the table; the type descriptors
  are flattened in pre-order because a native cannot build a typed object.
- ponytail: a context, a handle or a key can be constructed by user code
  (`new ClassDecorator(...)`), which only lets it read or write metadata of
  its own key: TSX-VM has no module-private constructors yet.

### Stage 19: dependency injection

- Interface tokens. A bare class or interface name, written where a call of
  the container or `@inject`/`@injectAll` takes a token, is rewritten by the
  checker into a `Token<T>` made from the type table index (`ifaceToken`,
  `classToken`). No `InterfaceHandle` class exists: the index is the whole
  token. `TypeRef.classRef` stays null for an interface; the interface's index
  is only in the bytecode and the providers table. Reason: smallest thing that
  gives `resolve(Logger)` its `Logger` type.
- Providers table: it extends the stage-18 metadata (`ClassMeta.Provider`)
  instead of being a new section, and the version is 7. The registration of
  each class is plain code the compiler writes where the class is declared
  (`diRegisterClass`, `diProvide`), so the table drives validation, the
  disassembler and the container's lifecycle, scope, name, tags and
  dependency keys.
- Fiber context: a minimal VM hook, one value per fiber (`Fiber.getContext`,
  `Fiber.setContext`), inherited by fibers and timers created from it.
  Documented in spec/concurrency.md section 11.
- Contextual binding through the API is `container.when(Consumer).needs(Token)
  .give(provider)`. Decorator form: `@inject(Class)`.
- Scope API: `container.scope("name", async () => ...)` (and `scopeOf` for a
  result). `@scoped("name")` takes the scope name; there is no implicit
  request scope. `Scope` is exported for manual control.
- Async providers: `useAsync`, resolved by `resolveAsync`, never by `resolve`
  (a clear error asks for it). `onInit()` and `onDestroy()` are looked up by
  name on injectable classes at compile time (`void` or `Promise<void>`).
  `container.start()` builds eager singletons. `dispose()` runs `onDestroy`
  newest first and reports every failure together.
- `@injectable` options must be literals so the compiler can validate; a
  non-literal is a compile error. `lazy: false` is `eager: true`. `@autoInjectable`
  is not provided (a decorator cannot rewrite a constructor). A parameter typed
  `T | null` is optional.
- Class-to-interface bindings: an implementation is found through
  `implements` or the `implements` option. A type the program registers with
  `container.register(Type, ...)` is excluded from the static check (the
  runtime error has the same chain format).
- `inject` and `injectAll` take any `TokenKey` (the base class of `Token<T>`)
  or a string, not a `Token<T>`, because a decorator factory cannot infer a
  type argument from its token. The compile-time check compares the types.
- Natives added: `Fiber.getContext`, `Fiber.setContext`, `Meta.providerNums`,
  `Meta.providerStrs`, `Meta.typeName`.
- ponytail: a transient provider with an async factory or `onInit` cannot be
  a constructor dependency (only a cached one can); resolve it with
  `resolveAsync`. Slots are searched linearly and an entry is stored per
  token key.

- Stage 19 review fixes:
  - The names a closure assigns (`assignedNames`, `closureAssigned`) are kept
    per module, never by bare name across modules (the standard library shares
    one set, ponytail: split it if a library module loses narrowing to
    another's names). Narrowing inside a module is unchanged.
  - Provider registrations of a module's top-level injectable classes are
    hoisted to the start of its code; decorators still run in place.
  - A singleton belongs to the container that registered it (create, track,
    dispose, dependencies); `Entry.warm` keeps the build in flight.
  - `register(Interface, ...)` wins over `implements` bindings (they are
    marked `derived`); a class token given where a supertype is expected reads
    the class's entry (`classTokenAs`) in `resolve`, `resolveAsync` and
    `resolveAll`; a provider under a class token must give that class.
  - A singleton depending on a scoped class is a compile error. Scopes chain;
    a transient made inside a scope is destroyed with it.
  - An object-literal argument is checked after the others in generic
    inference so the expected type flows in; a type written in a callee's
    module is resolved in that module (`call((r) => ...)` needs no import).
  - `Meta.isInterface` was unused and was removed.

## Stage 20: decisions taken without consultation

- Syntax. Each is justified in `spec/types.md` section 15. Postfix `?` is
  recognised by adjacency (`x?` with no space, no operand after it), so
  `a ? b : c` and `a?.b` are unchanged. `match`/`when` are contextual, so
  `match` can still name a variable or function. `%` is the topic only where
  an operand is expected, so the remainder operator is unchanged.
- ADTs: `enum Shape { Circle(r: number) }`, compiled to the union of
  `{ readonly $tag: "Circle"; r: number }`. The tag field is named `$tag`
  (reserved) and printed by `console.log`, as the owner asked ("printed by
  console.log") for a union of objects. Variants are all-or-nothing in one
  enum. A variant with no fields is written `Dot()` and used as `Shape.Dot`
  or `Shape.Dot()`.
- Block expressions use the TC39 `do { }` form and `if (...) { v } else { w }`
  in expression position (else mandatory); statement `if` is unchanged.
- `match` on a class uses the pattern `ClassName { props }`, which tests
  `instanceof` (cheap, recorded). Bindings in an arm are constants; `_`
  binds nothing. A `when` pattern with a guard or with a nested literal does
  not count towards exhaustiveness. Arms may end with `;`, `,` or a newline.
  A subject that is a plain unassigned, uncaptured variable is narrowed too.
- `Result`'s `Ok`/`Err` return the single member, not the whole union, and
  the module is `result`, imported implicitly when `Result`, `Ok`, `Err` or
  `unwrapOr` appear (like `Map`). `?` also works in an `async` function that
  declares `Promise<Result<...>>`. It requires a declared return type.
- Named arguments are `f(x, y: 2)`; only for declared functions, methods and
  constructors. Default values are literals only (number, string, boolean,
  bigint, null), the parameter keeps its type `T` inside the function, `x?: T`
  is `T | null`, and a default is typed in the callee's module. Function
  types and object types accept neither. The parser no longer rejects
  `function f(x?: number)`.
- Traits are interfaces with default bodies; no generic traits. `impl Trait
  for Class` must be in the module of the class and may only hold methods.
  A default is copied into each implementing class (monomorphic, static).
- Extensions lower to `ext$Type$method` functions; `export extension` exports
  them and importing the module (even `import "./m.tsv"`) enables them. They
  never shadow a real method or property, and apply to a receiver whose type
  (or base class) matches exactly after widening literals. Extension methods
  cannot be generic yet and cannot be called through `?.`.
- Operators: `operator +` etc. as method names `operator+`; only on class
  instances on the left; `operator <` and the other comparisons must return
  `boolean`. `>` is not derived from `<`.
- Immutability: `readonly T[]` is a distinct array type (same runtime
  representation); `Readonly<T>` is one level deep; `slice` and `concat` of a
  readonly array return a mutable copy.
- No bytecode change, so no version bump.
- Stage 20 review fixes. Postfix `?` is a conditional whenever a matching `:`
  follows at the same nesting level (scan ahead, newlines ignored), else a
  try; `(r?).a` is needed for a member after a try. Enum variant tags are
  `"Enum.Variant"` so two enums never share a tag. `Readonly<I>` keeps the
  member kinds of `I`, and a structural type with methods is emitted as a view
  (interface); the VM no longer indexes a vtable out of range on a mismatched
  itable. Named arguments are evaluated in source order through temporaries.
  `xs.length = 0` is the read-only error, not a compiler panic. Documented
  limit, not fixed: an arrow bound to a `const` does not carry arity or
  defaults in its function type, and `extension T[]` does not apply to
  `readonly T[]` (a ponytail: the checker's `this` is a writable array).

## Stage 21 (taken without consultation)

- Stage 21. `defer` is a contextual statement scoped to the **block**, lowered
  by the parser to a `try`/`finally` over the statements that follow it. Go
  scopes it to the function; the block is what `finally` gives for free and
  makes a `defer` in a loop run per iteration. Justified in spec/types.md §17.
- Stage 21. Generators run **on the resumer's stack** (a `Gen` heap value; a
  frame splice by `GEN_RESUME`/`GEN_YIELD`), not on a fiber of their own. Reason:
  a fiber per generator would need the scheduler for every `next()`, and the
  spec forbids host recursion in the loop; a splice is a fiber-free switch and
  an `await` inside an async generator still works because the suspension moves
  the generator frames with the async one. Bytecode version 8: two opcodes, a
  flags byte on functions, a `finally` byte on handlers.
- Stage 21. `IteratorResult<T, R>` is the union `{ done: false, value: T } |
  { done: true, value: R }`; a generator that returns nothing has `R = null`
  (`IterableIterator<T>` is `Generator<T, null, null>`). `Iterator<T, R, N>` has
  `next` and `close` (our `return()` for early exit); `Generator` adds `return`
  and `throw`. `next(v)` takes `v?: N` and a `yield` evaluates to `N | null`.
- Stage 21. The iterable protocol is the method **`iterator()`** (and
  `asyncIterator()`), found structurally, instead of `[Symbol.iterator]`
  (there are no symbols). Strings iterate by UTF-16 code unit.
- Stage 21. `yield*` is a **statement** (lowered to a loop), not an expression,
  and does not forward `next(v)` or the inner return value.
- Stage 21. Iterator adoption: `Map` and `Set` are iterable and `for...of`
  uses `iterator()`; `keys()/values()/entries()` **stay arrays** because
  changing them breaks printing, sorting and indexing in existing programs
  (including the owner's `collections.tsv` and `stdlib.tsv` expectations) and an
  `Array` already is iterable. `Body` and `Socket` gained `asyncIterator()`.
  No owner file output changed.
- Stage 21. Cancellation: reasons are `Error`s; `AbortSignal` has `onAbort`/
  `offAbort` instead of `addEventListener`; `AbortSignal.timeout` keeps the
  program alive until it fires (Node unrefs it); `TimeoutError` extends
  `AbortError`. `fs/promises` is best effort (`abortable(p, signal)` stops the
  wait, not the host operation). `req.signal` fires on a client disconnect and
  also on a half-close.
- Stage 21. Task group: the **first error** is rethrown after every child ended
  (no AggregateError); a child receives the group's `AbortSignal`. The API is
  `taskGroup(async (g) => { g.spawn(...) })`. (Stage 43 revises the note that
  refused `await using` for lack of `Symbol.asyncDispose`: a named
  `asyncDispose()` method needs no Symbol, so `await using` exists; `taskGroup`
  keeps its callback form.)
- Stage 21. `select` is an API (`select([ch.recv(), ch.sendCase(v), after(ms)])`)
  returning a discriminated result, with rotating start for fairness.
  `receive()` resolves to `null` when closed and drained. A deadlock report
  names the channel through `Promise.label`.
- Stage 21. The new names (`Channel`, `select`, `AbortController`, `sleep`,
  `taskGroup`... and the generator types) are globals linked on mention, like
  `Map` (modules `flow` and `iter`); `import ... from "tsv:flow"` also works.
- Stage 21. The lexer treats a method named `any` after `static` as a name, so
  `AbortSignal.any` can be declared like the Web.
- Stage 21. Format: `function*`, `yield*` and `*name()` keep the star tight to
  the word that follows; a method called `return` or `throw` keeps its `(`
  tight.
- Stage 21 review, D-21g. A finished generator keeps its final value: `Gen.ret`
  is remembered and every later `next()` reports `{ done: true, value: ret }`
  (option ii), so the checker's `R` holds at run time with no `R | null`
  union to narrow. A generator that ended with a throw has no `R`; `next()`
  on it is a `TypeError` ("generator is closed"), not a fabricated null
  (JS gives undefined; we have none). A `return(v)` travelling through a
  `finally` that yields keeps `v` in `ret` apart from the yielded `out`, so it
  completes with `v`, unless the finally returns or throws (that wins).
- Stage 21 review, D-21h. `for...of` over a string yields **code points**
  (new native `String.codePoints`), like JS; `length` and indices stay UTF-16
  (owner decision). Supersedes the UTF-16 iteration note above.
- Stage 21 review. A typed-read mismatch in the VM (`want`) panics with a
  `kindMismatch`; `safeExec` turns it into `TypeError: internal: ...` with the
  stack trace. Defence in depth, the checker is the guarantee.
- Stage 21 review. `Channel.close()` never throws: a select waiting to send
  rejects its promise. `AbortSignal.offAbort` is O(log n) with amortized
  compaction; `any()` signals have `detach()` (no weak refs), documented. A
  generator runs in the DI scope of its resumer. `AbortSignal.timeout` stays
  referenced until it fires (documented).
- Stage 22 review. A standard-library type parameter with both a bound and a
  default (`D extends $fn = V`) accepts an explicit type argument only if it
  equals the default: the bound is tied to the receiver's type, so
  `expect(1).toThrow<() => void>()` is a compile error. `$elem<T>` of a type
  that is neither string nor array is a compile error, not `never`.
- Stage 22 review. The microtask drain checks the interrupt, so the wall-clock
  backstop stops a test that loops on microtasks. A failing `beforeAll` fails
  every test below it (nested ones too) with the hook's error and the run
  exits 1; a failing `beforeEach`/`afterEach` fails its test; a failing
  `afterAll` is a hook failure counted in the summary and the exit code.
- Stage 22 review. The `di` isolation import is appended to the program, so
  reported lines are the user's. Fibers, timers and promises carry the tag of
  the test that started them (`Test.tag`); a fault is blamed on that test, even
  after it was reported as passing (it then flips to failed); a fault with no
  test is a file-level error. All unhandled rejections of a test are reported.
- Stage 22 review. `tsv test` accepts `--max-memory`. `Date.now()` follows the
  virtual clock (from the real time at start); it keeps advancing across tests.
  Doctest compile errors carry the documented file and line; `//=>` without an
  expression above it is an error. `runAll` outside `tsv test` throws.
- Stage 22 review, documented, not fixed. Library internals stay reachable
  from user code (`test$skip`, `readFileSync$text`, `Expect`, `docEq`,
  `docCheck`, `testScope`, `container.snapshot()`): the language has no
  `internal` visibility for module exports. Global state (module variables,
  singletons) leaks between tests of a file, as in Vitest.

## Stage 24: debugging (taken without consultation)

| Topic | Decision |
|---|---|
| Debug loop | **No second dispatch loop.** The fast loop got one `case OpBreak` that hands control to the debugger and re-dispatches the replaced opcode; nothing is tested per instruction, and the benchmark (spec/debug.md) shows no difference beyond noise. Stepping is done by patching `BREAK` over line starts, so it needs no per-instruction hook either. |
| Evaluation is read-only | An expression containing `=`, a compound assignment, `++` or `--` is refused with `evaluation is read-only`. It runs in a sandbox on copies of the frame's values, so it could not change the program anyway; refusing is more honest than discarding writes. A closure, promise or generator in the frame cannot be copied into the sandbox. |
| Debug image by default | `build`, `run`, `test` and `debug` produce debug images; `tsv build --release` strips them. A `.tsvc` carries the debug flag in its header, and `tsv run x.tsvc` works on either. Reason: the size is small and a trace never differs. |
| Version 9 | Columns in line entries, the locals table and upvalue names/types exist only under the header flag (so a release image is smaller, not just emptier). v8 images are refused as before. |
| Block ranges | A variable's range ends at the end of the statement that closes its block, not at the exact closing brace (`ponytail` in `closeScopes`). |
| Pause | `pause` lands at a `YIELD` or a step site; a synchronous loop with nothing armed cannot be paused without charging the fast loop. |
| Library code | `@std/` and prelude lines are not step sites; stepping into `xs.map(...)` stops in the user's callback, not in the library. |
| `--attach` | Not implemented: the program runs in the `tsv debug` process; attaching to a running `tsv run` needs a debug port in the fast path. |
| Extension | `editors/vscode/` with a declarative `debuggers` entry whose `program` is a 20-line plain-JS `adapter.js` that spawns `tsv debug` (the `runtime` is node). The binary is found by `TSV_PATH` or `PATH`. `.vscode/settings.json` keeps only `typescript.validate.enable: false` and a comment pointing to the extension; the snippets moved with their scope changed to `tsv`. |
| Review: bounded evaluation | Every sandbox run counts BREAKs patched over function entries and loop heads: 5M hits and 1 s by default (`EvalLimits`, `launch.evalTimeoutMs`/`evalSteps`), 64 MiB. Breakpoint conditions use the same limit. A condition that errors or times out **stops** (like VS Code) and the error is shown as DAP `output` (REPL: printed). |
| Review: evaluate in the frame's module | The expression is compiled with the frame's own file as entry, so names and types are that module's. Classes are matched by kind, name, declaration file and line and layout. For that, type entries of a debug image carry `file` and `line` (still version 9). Unrepresentable values give "type not available in this frame". |
| Review: pause on exceptions UI | `initialize` advertises `all` (off) and `uncaught` (on, the default of VS Code's debuggers). `all` skips throws the library catches itself; `uncaught` still does not stop on an unhandled rejection (documented). |
| Review: DAP robustness | Bodies over 16 MiB or a bad header end the server cleanly; malformed JSON gets an error response and the session survives. An invalid `hitCondition` marks the breakpoint unverified with a message. |
| Review: pause and loops | Pause also lands when an awaiting fiber resumes. `threads` while running still reports thread 1 only (documented). After the exit, `threads`/`stackTrace` say the program has exited. |
| Review: loader checks CALL_NATIVE | The verifier rejects a `CALL_NATIVE` whose argc differs from the native table entry, so an edited image cannot panic `callNative`. |
| Review: generator return line | A generator's final `PUSH_NULL; RET_VAL` carries the closing brace line, so a breakpoint on the last `yield` fires once. |

## Stage 25: hot reload (taken without consultation)

| Topic | Decision |
|---|---|
| No cost outside dev | **CALL stays direct** and no opcode or format changed (still version 9). A reload swaps the `*Function` values the tables hold; nothing in `exec` knows about it. The only runtime additions are one `dev` flag read in the event loop's idle path and the shape code split into `resolveShapes`. `BenchmarkFastLoop` before and after is within noise (spec/hotreload.md). |
| Seeded rebuild | The dev build is seeded with the running image so that function, type, constant, native and file indices stay valid inside live frames and closures; matching is by key (file:name, nested by parent path) and by class name and file. |
| Closures | A closure made before a reload follows its function when it is a top-level function or method, or a nested one whose parent is unchanged, and the shape and captures match. Otherwise it keeps its old body. |
| Top-level code | A change to the module's own code restarts: it already ran, so applying it live would silently do nothing. |
| DI | A change to a provider's **constructor, onInit or onDestroy restarts** (live instances cannot be rebuilt soundly: dependents hold them). Other methods apply live and singletons are kept. Recreating only the affected providers was judged too complex to make sound. |
| Env files | A change restarts: a program may have copied a value already. |
| Watcher | Polling of mtime and size, confirmed by content hash (a touch is not a change), debounced 100 ms; only the files of the program are polled, so editor temp files are ignored. A same-size edit inside one mtime tick is missed (`ponytail`). |
| Signals | The session owns the OS signals; SIGTERM and Ctrl-C go to the program's `process.on` handlers first (3 s grace), then the program is interrupted. |
| Timers | In dev mode the event loop listens for posted work while timers are pending, so a reload is not held until the next timer. |
| Review: resuming frames | A nested function whose body or captures changed, under a changed parent, is placed in a fresh appended function slot; the old slot keeps the old body, so a frame suspended before the reload never runs `MAKE_CLOSURE` against a new body. Chosen over a per-frame table because the hot loop is untouched. |
| Review: enums | Any change to an enum's or literal alias's members or values restarts (`enum X changed its members`). Image gets a `Literals` list. Adding a new enum is live. |
| Review: dispatch | Comparing `FuncIndex` per vtable slot; a change restarts with a reason instead of rebuilding live. Simpler and safe. |
| Review: restart reason | The file named for changed top-level code is the one at the first differing instruction, skipping prelude files. A changed decorator argument is top-level code and is reported as such (not `changed its decorators`). |
| Review: signals | `Session.SetSignal` records the received signal and the program's handlers get that one (SIGINT stays SIGINT); grace period unchanged. |


## Stage 26a: permissions (taken without consultation)

Spec: `spec/permissions.md`. Decisions:

| Topic | Decision |
|---|---|
| Import default | no `import` key (or `true`) restricts nothing, so stage-17 projects keep working; a list restricts to modules at or below the listed hosts/prefixes; `[]` denies every remote import. A package must still be listed in `dependencies` |
| Import flag | `--allow-import[=host,...]` replaces the manifest's `import`; bare means all. Applies to `run`, `build`, `test`, `dev` and `permissions` |
| Per-kind override | any `--allow-<kind>` given on the command line replaces that kind's manifest grant wholly; kinds not given keep the manifest's. `--allow-all` grants everything |
| `all` in the manifest | `"all": true` in the base or a profile; a flag for one kind then narrows only that kind |
| Profiles | add (union of scopes) to the base; `--permission-profile=x` unknown is an error listing the declared profiles; the implicit `test`/`dev` profile is used only when it exists; an explicit flag wins over the implicit one |
| Manifest paths | `read`/`write` relative scopes resolve against the manifest's directory (flags stay relative to the cwd); `net` scopes are validated when the manifest loads |
| Denials | when a manifest governs the run, a `PermissionDenied` message ends with ` or add it to permissions.<kind> in <manifest>`; without a manifest the text is unchanged |
| Import denial | compile error at the import: `import of remote module "m" is not allowed; run with --allow-import=<host> or list "<host>" in permissions.import of tsv.package.json` |
| `tsv permissions check` | compiles the program and lists the gated natives that are **linked** (upper bound, not a call trace) via `vm.NativePermission`, one explicit table; exits 1 when a reached kind is not granted. Importing `fs` links every fs native, so it reports read and write |
| Prompts | none; no `--no-prompt` flag since nothing prompts |
| Debugger | `tsv debug` keeps its own `--allow-*` flags and does not read the manifest (deferred) |
| Bytecode runs | a `.tsvc` has no manifest: only flags apply |
| Review: dev | `tsv dev` re-resolves permissions, manifest and import policy on every fresh start (`dev.Config.Resolve`), so editing or removing a grant applies on the restart; a broken manifest rejects the start like a build error |
| Review: positions | manifest keys are located by walking the JSON tokens with their nesting path, so equal key names elsewhere never mislead; `null` is an error for every kind |
| Review: manifest path | messages show the manifest relative to the cwd when below it, else absolute |
| Review: `tsv test` paths | all paths must belong to the same manifest (or none), otherwise an error; simpler than a permission set per file |
| Review: dependencies | a dependency's `permissions` section is not parsed: it is ignored, so a malformed one cannot break the root's build |

## Stage 26b: LSP and REPL (taken without consultation)

Specs: `spec/lsp.md`, `spec/repl.md`. No bytecode change (still version 9).

| Topic | Decision |
|---|---|
| Position index | **no hook in the checker.** `compiler/analysis.go` reads the AST and the `Info` the checker already builds (`Refs`, `Types`, `Sigs`, `FuncOf`, class tables) after the fact. Chosen over a recording hook because the zero-cost-when-off requirement is then true by construction: `tsv build`/`run` do not run a line of it. The cost is that a few lookups (members of a type, hover on an expression) are re-derived from the AST instead of being recorded |
| One change to the checker | `checkModules` became `checkAll(mods, checkOpts)`: the same body, but it returns the `Info` built so far with an error and takes two options (`keep`, `globals`) used only by the REPL. `checkModules` calls it with the zero options. `BenchmarkFastLoop` and compile time are unchanged (see below) |
| One diagnostic | the checker stops at its first error, so the LSP shows one diagnostic per document. Making the checker recover was rejected: it would touch every phase and risk the soundness of the real build |
| Diagnostic range | the token at the reported position (`file:line:col` of the compiler's error), else one character; no end position exists in the AST |
| Error in an imported file | shown at the `import` that leads to it, with that file's `name:line:col:` kept in the message |
| Sync | full document sync; the last change's text replaces the buffer. Incremental sync was not worth the bookkeeping while every change re-checks the whole program |
| Debounce | none: a change is analyzed when it arrives, in order, on the reading goroutine. Messages are small and the examples check in milliseconds. `ponytail`: add a debounce and cancellation when a project makes a check take over ~100 ms |
| Overlay | open buffers shadow the disk for the whole program through the loader's `ReadFunc`; editing a file re-analyzes the other open documents that import it |
| Offline | `BuildOptions.Offline` makes a missing remote tree an error instead of a `git` download. Cache, `vendor/` and `tsv.sum` verification work as in a build |
| Completion | after `.` the line is analyzed with the member replaced by a probe name, so text that does not parse still completes; elsewhere the names come from the syntax tree (so they exist while the document has a type error), plus library globals and keywords. Block scoping is by block range. Not offered: auto-imports, snippets, parameter hints |
| Hover content | declaration signature in a ` ```tsv ` block for declarations and uses; the static type otherwise |
| Symbols | `documentSymbol` from the syntax tree only |
| LSP positions | UTF-16 code units on the wire, characters inside the compiler, converted in `lsp/server.go` |
| VS Code client | no `vscode-languageclient`: `lspclient.js` (a ~100-line JSON-RPC/stdio client) and `extension.js` (providers), no npm dependency. `adapter.js` (DAP) does not load `extension.js`, so the debugger works whether or not the server starts. `tsv.path` setting or `TSV_PATH`. `.vscode/` untouched |
| REPL approach | **the stage-25 seeded rebuild plus `Machine.Reload`, not `eval.go`.** The debugger's eval compiles one expression in a throwaway machine and cannot make a `let` persist; reload already gives "same VM, new code, same indices". A `Session` keeps the accepted text, checks all of it each time, and runs only the new statements (`checkOpts.keep`), seeding global indices (`checkOpts.globals`) so a global keeps its slot |
| REPL consequences | functions and classes cannot be redefined (normal redeclaration errors; restart the session); a failed input is dropped whole; each input costs a full check (quadratic in session length, fine for interactive use) |
| REPL printing | the last expression statement is rewritten to `const $N = <expr>` and the global is read back with the `console.log` formatter. Not printed: `void`, function literals. Strings print quoted, as Node |
| REPL statement boundary | each accepted input is followed by `;` in the stored text, so `"a"` then `[1]` is never read as `"a"[1]` |
| REPL async | an input runs the entry function and then the event loop to quiescence, so top-level `await`, timers and promises settle before the next prompt. The scheduler's leftover entry fiber is dropped between inputs |
| REPL line editing | none, no readline dependency. The prompt only shows on a terminal (`os.ModeCharDevice`, no `x/term`); `rlwrap` is the documented way to get history |
| REPL commands | `.help`, `.type <expr>`, `.exit` (`.quit` too). Unknown `.cmd` is an error and the session goes on |
| REPL permissions | `cli/perms.go` as in `run`, manifest of the current directory, no default profile |
| Vm additions | `vm.PlanAppend` (Plan for an append-only program: globals must be a prefix, the entry's code may differ), `Machine.ReplLoad/ReplRun/InspectGlobal`, and `Reload` grows the globals. All unreachable from `tsv run`; `CALL`, `exec` and the fast loop are unchanged |
| Review: input boundary | the checker drops every narrowing of globals and its reachability check at each input boundary (`checker.newInput`, driven by the line each accepted input ends on). A narrowing made after a statement that threw, or before the event loop ran (an implicit await), no longer reaches typed bytecode; a top-level `throw` no longer makes the next input "unreachable code". A normal build has no boundaries and is unchanged |
| Review: exit code | `process.exit(n)` in the REPL ends the process with `n` (`repl.ExitError`) |
| Review: `.type` errors | the line and column of an error are relative to the expression, and an error at the end of an unfinished expression is placed at its end |
| Review: hover | a method of a generic instance shows the instance's substituted types; `importTarget` and completion no longer assume the program loaded (a load error still offers keywords and globals) |
| Review: lspclient | a server that cannot start (ENOENT) rejects `initialize` and every pending or later request, and `stdin` errors (EPIPE) are swallowed |

## Array spread (taken without consultation)

No bytecode change. Code: `compiler/check_spread.go`, `Spread` in `compiler/ast_expr.go`.

| Topic | Decision |
|---|---|
| Scope | `[...xs]` in array literals only. `f(...xs)` and `{ ...o }` keep `spread syntax '...' is not supported yet` |
| Lowering | the checker rewrites a literal with a spread to `do { const %arr: T[] = []; %arr.push(a); for (const %s of xs) { %arr.push(%s) } ...; %arr }` (`Info.Desugar`, like pipe and `?`). **No new opcode.** The for...of path is reused as is (arrays, tuples, strings by code point, Set, Map, Bytes, generators, iterables), so there is no second iteration protocol. A literal with no spread takes the old path: `tsv build` is byte-identical to HEAD for every example |
| Not iterable | `cannot spread T: only arrays, tuples, strings and iterables can be spread`, at the operand. `T \| null` is the same error |
| Element type | the same join as plain literals (`joinElem`, shared with `arrayLit`). With a contextual array type each element and each spread's element type must be assignable to it |
| Tuples | the result is always an array. A tuple context is an error (`cannot spread into the tuple ...`), because a tuple's length would have to be known; tuples are only typed contextually here as well. Spreading *from* a tuple works (its elements' union) |
| Order | left to right; a spread runs to completion (generator side effects included) before the next element is evaluated |
| Copy | always a fresh array (shallow). Appends one element at a time (amortized O(1)), so 1e6 elements is linear. `ponytail`: a bulk `concat` fast path for a plain array source needs a native with the right `repr` handling; add it when a profile shows the loop |
| Compact `number[]` | the literal's array type picks `repr 2` as for any `number[]`; a mixed literal gets a boxed array. Both go through `push` |
| Tooling | formatter prints `...x` with no space (existing unary rule); golden `compiler/testdata/fmt/spread.tsv`. LSP hover works inside a spread; debugger eval and REPL work (tests added) |

Correction (spread inside expressions): the lowered loop sets `ForOf.NoClose`, so no try/finally is emitted. The codegen cannot place a `try` while operands are on the stack (`console.log(1, [...new Set(...)])`). Closing is not needed: a spread always drains the iterator, and the only body is a `push`, so nothing exits the loop early; if the iterator itself throws, it is already finished. Tests: `TestSpreadInsideExpressions`.

## Getters and setters (taken without consultation)

No bytecode change. Code: `ClassMember.Accessor`/`Prop` in `compiler/ast.go`, `compiler/parser_class.go`, `accessorMember`/`staticAccessor`/`checkAccessorPairs` in `compiler/check_class.go`, `AccAccessor` in `compiler/codegen_class.go`. Tests: `compiler/accessor_test.go`, `examples/accessors.tsv`.

| Topic | Decision |
|---|---|
| Lowering | an accessor is a hidden method `get$x` / `set$x` in the vtable (static: a plain function with that name). `o.x` is a call of the getter, `o.x = v` of the setter, through the normal paths (`CALL` when no subclass overrides, else `INVOKE_VIRTUAL`). **No new opcode**; classes without accessors produce byte-identical `.tsvc` for all 48 programs of `examples/` and `stdlib/` against HEAD |
| Reserved names | a method or field called `get$...` or `set$...` is a parse error, so the hidden names cannot clash |
| Compound forms | `o.x op= v`, `o.x++`, `??=` read through the getter and write through the setter, `o` evaluated once (the existing `once`/`reloads` path) |
| Type rule | getter and setter of one property must have **equivalent** types (the sound rule; TS 5.1 allows unrelated types) and the same visibility. The getter's return type is required, like a method's. A setter has one plain parameter (no `?`, default or rest) and returns nothing or `void` |
| Read-only / write-only | getter only: `cannot assign to 'x': it has a getter but no setter`. Setter only: `cannot read 'x': it has a setter but no getter` (a plain `o.x = v` is allowed, `o.x += v` is not) |
| Names | an accessor cannot share a name with a field or method of its class, nor override a field or method of a base class, nor can a field or method override an accessor. Static accessors live in the static namespace like static methods |
| Inheritance | accessors are virtual and need `override` (stage 15 rules per half: variance, visibility, `final`, `private`). **Overriding only the getter keeps the inherited setter** (as in TS); the type-equality rule is rechecked on the merged pair. `abstract get x(): T;` is allowed in abstract classes and an unimplemented one is `class "B" must implement the abstract getter "x" of "A"`. `super.x` works for reads and writes; `static` accessors cannot be `override` or `final` |
| Constructors | using an overridable accessor through `this` in a constructor is an error, like a method call (initialization order) |
| Narrowing | an accessor value is never narrowed (`if (o.x !== null) o.x.length` is an error). A read or write of an accessor counts as user code in `effectsOf`, so it drops the narrowing of mutable globals, like a call |
| Interfaces | `interface I { get x(): number; set x(v: number) }` and `readonly x: number` parse; a getter alone is `readonly`, getter plus setter is a plain property. A class **field** satisfies them. A class **accessor does not** satisfy an interface or object type property (`... is a getter or setter ...`): interface properties are read by slot with `GET_PROP`, and keeping that bytecode unchanged and fast leaves no sound path for a getter. The cost is a clear compile error; use a field or a method |
| Structural types | an accessor is not part of the class's public structural members, so `type P = { x: number }` does not match a class with a getter `x` |
| Decorators | on an accessor: `decorators on getters and setters are not supported; decorate a field or a method` (the metadata and DI tables are built from fields and methods and stay unchanged) |
| Not allowed | `async`, generator, generic, `readonly` accessors (parse errors with position). Optional chaining on an accessor read is not special-cased |
| JSON and printing | `JSON.stringify`, `console.log` and the debugger's variable view show **fields only**, unlike JS; getters are never called implicitly. The debugger's `print obj.x` evaluates the getter because the user wrote it |
| Tooling | LSP: hover `(property) x: T`, completion lists `x` once as a property, documentSymbol kind property. Formatter: `get`/`set` stay modifiers (`compiler/testdata/fmt/accessors.tsv`). REPL, debugger and `tsv dev` need no special code: hot reload sees `get$x`/`set$x` as methods, so a body change is live and adding or removing one is a layout change (restart) |

## TDBC

Owner decisions (binding), then what was taken without consultation. Spec: `spec/tdbc.md`.

1. **Driver build.** cgo against the system libsqlite3, with no new Go module (no mattn, no modernc). The binding is own code in `vm/sqlite`. The machine has `libsqlite3.so.0` but no `sqlite3.h` or `libsqlite3.so`, so the cgo preamble declares the prototypes (a `ponytail:` note in the code). Linking was first `-l:libsqlite3.so.0`; Go 1.24+ rejects that flag, so since the Go 1.27 upgrade the library is loaded with `dlopen` (see "Go 1.27 and quic-go upgrade"). Build tag `nosqlite`, or `CGO_ENABLED=0`, builds without SQLite and `TDBC.connect("sqlite:...")` throws a clear `TdbcError`. The AGENTS.md dependency rule stands: there is no new Go module.
2. **API style.** PDO-like, typed, async (Promise-based). One goroutine per connection serializes its operations and answers through the completion queue; the VM heap is only touched on the scheduler's thread.
3. **Rows.** `query<T>` validates every row against `T`, reusing the `JSON.parse<T>` validator. A generic `Row` (`str`, `num`, `bool`, `bigint`, `bytes`, `isNull`, `columns`, nullable readers) serves dynamic queries. No `any`.
4. **Driver interface.** `Driver`, `DriverConnection`, `DriverStatement`; the high-level `Connection`, `Statement` and `Row` are written once in TSX-VM over it; drivers register with `TDBC.registerDriver`; `connect` dispatches on the DSN scheme. A fake driver in the tests proves it.
6. **Date.** A `Date` is stored as ISO 8601 text (`toISOString()`, e.g. `2026-12-03T14:00:00.000Z`). `Param` accepts `Date` (converted in the core before the driver, which sees only `DriverParam`; an invalid Date is `TDBC_TYPE` naming the parameter). A `Date` or `Date | null` row field reads TEXT with `Date.parse` rules and INTEGER/REAL as epoch milliseconds; `Row.date` and `Row.dateOrNull` do the same. A `Date` subclass is a compile error.
5. **Permissions.** A sqlite file goes through `Host.CheckPath` (read, plus write unless `mode=ro`); `:memory:` needs nothing; ATTACH and `load_extension` are refused by the authorizer.

### TDBC (taken without consultation)

| Topic | Decision |
|---|---|
| Module names | `tdbc` (the import), `tdbc/core` and `tdbc/sqlite`, with or without `node:` (the `tsv:` prefix does not exist yet, stage 28). The names `TDBC`, `Connection`... are not implicit globals, so a program must import them |
| Transactions | `transaction(fn)` returns `void`; `transactionOf<R>(fn)` returns the value. The checker cannot infer `R` from an async arrow. Nesting is `SAVEPOINT tdbc_sp<depth>`. A failing `rollBack` after a failed callback is not swallowed |
| INTEGER reading | a number up to 2^53, a `bigint` beyond: no silent rounding. Reading a big integer into a `number` field is a `TDBC_TYPE` error, into `bigint` is always fine |
| Booleans | a `boolean` target accepts only the integers 0 and 1 |
| Named parameters | `Map<string, Param>`; a bare name (`age`) matches `:age`, `@age` and `$age`; an unknown name is `SQLITE_RANGE`. The map and the array are told apart by a native (`Tdbc.isMap`), because `instanceof` takes no generic class |
| Array literal in a union | `expect` now gives an array literal the element type of the one array member of a union context (`Param[] \| Map<..>`), so `run(sql, ["ana", 30])` type-checks. Compiler change in `arrayOfUnion` (`compiler/check.go`) |
| Row schemas | `rowSchema<T>()` is a library-only intrinsic, like `typeIndex<T>()`; the schema adds the kinds `g` (bigint) and `y` (Uint8Array) and rejects arrays, tuples and nested objects |
| Errors | `TdbcError` is a class of `stdlib/modules/tdbc_core.tsv`, thrown by name from natives like `FsError`; the VM sets `sql` to `""` and the layer fills it in. `LOAD_EXTENSION` reports `SQLITE_ERROR` (the function is refused), ATTACH and VACUUM INTO `SQLITE_AUTH` |
| `Db.open` permission | `vm.NativePermission` reports `write`, the upper bound; `mode=ro` only needs read at run time |
| Streaming | no cursors: a result set is fetched whole; `iterate` yields from memory |
| `--max-memory` | checked when a result set arrives, not while SQLite builds it. Documented |
| Deadlock | a pending db operation is real I/O (`pendingIO`), never a deadlock; a promise nobody can settle is still reported once the queries are done |
| Closed handles | a statement used after its connection closed (or after its own `close()`) throws `TDBC_CLOSED`: "the statement is closed" |

### TDBC review fixes (taken without consultation)

| Topic | Decision |
|---|---|
| Authorizer | denies `fts3_tokenizer` and `load_extension`, and every pragma outside an allowlist; `SQLITE_DBCONFIG_DEFENSIVE` on. A denylist of pragmas was rejected: SQLite adds them over time |
| Transactions | per-connection queue (`txTail`); the callback gets a scoped handle, so a nested `transaction()` through it is a savepoint and does not wait for itself. A failed `BEGIN` rolls nothing back |
| Row types | exactly `Uint8Array` (a subclass is a compile error). Duplicate result columns are an error when asked for. A REAL never satisfies `boolean` or `bigint` (`RawResult.reals` carries the whole-valued REAL cells, since a number cannot tell `1.0` from `1`) |
| `lastInsertId` | `number \| bigint`, a bigint past 2^53; `Row.num` throws on such an integer |
| `arrayOfUnion` | applies only to a union of exactly one array and one `Map`; every other union (tuples included) types as before |
| Shutdown | queued jobs are dropped before the running statement is interrupted |

### SQL injection hardening and tagged templates (taken without consultation)

| Topic | Decision |
|---|---|
| `exec` | runs exactly one statement, takes optional params, returns rows changed (it is `run(...).changes`). More than one statement is `TdbcError` `TDBC_MULTIPLE_STATEMENTS`, raised by the driver's `prepare` (SQLite reuses the trailing-tail check, so blanks, `;` and comments are fine) |
| `execScript` | new, multi-statement, no params; `DriverConnection.exec` was renamed `execScript` (a breaking contract change for third-party drivers, the fake driver and docs were updated). Its doc says never to build it from input. BEGIN/COMMIT/SAVEPOINT stay on it internally |
| Tagged templates | `` expr`..${a}..${b}` `` lowers in the parser to `expr(["..", "..", ".."], [a, b])`: tagged templates pass the substitutions as one array, since rest parameters are not supported. The tag is any member or call expression; no new node after parsing, no new opcode, untagged templates are byte-identical. `strings.raw` is out of scope; the strings array is fresh on each call; ``tag?.`x` `` is not supported; a tag must take both parameters |
| `sql` | `sql(strings: string[], values: Param[]): SqlQuery` in `tdbc/core`; `SqlQuery` is a class `{ text, params }`. `prepare`, `run`, `query`, `queryOne`, `rows` and `exec` take `string \| SqlQuery` (a union, the simplest sound option); params given beside a `SqlQuery` replace its own. `${}` is always a value, never inside quotes: documented, not detected |
| Formatter | a template right after an identifier (other than `of`, `as`, `implements`), `)`, `]` or a template tail has no space before it |

#### Checksum do .tsvc (taken without consultation)

| Topic | Decision |
|---|---|
| Layout | 32-byte SHA-256 trailer over all preceding bytes; no zeroed field to special-case; bytecode version 10 |
| Verification | first thing in `Unmarshal`, so every path that loads a .tsvc (`run`, `disasm`, `debug`, `dev`) is covered. Programs compiled in memory never go through it (`Program.Checksum` is empty) |
| Error | `x.tsvc: checksum mismatch (the file was modified or is corrupt)`; short files fail the same way |
| Old versions | the version is checked first (as for every other version), so a v9 or older file is rejected with `unsupported bytecode version N, ...: rebuild the program with this tsv (versions before 10 have no checksum)`; no compatibility mode |
| "New checksum per build" | satisfied by content: different content, different checksum; same source, same bytes. No timestamps or nonces, so builds stay deterministic |
| Limit | not authentication; the hash can be recomputed by whoever edits the file. HMAC/ed25519 would be a separate stage |

#### TDBC query logging (taken without consultation)

| Topic | Decision |
|---|---|
| Where | in `tdbc_core.tsv` (`Connection.timed`, `Statement.execAs`), so every driver is logged. Options `debug`, `logger`, `logParams`, `clock` on `ConnectOptions`; `setLogger(logger \| null, logParams?)` after connecting. The native `Tdbc.now` is the default clock (virtual under `tsv test`) |
| debug and logger | both set: the logger wins, debug is ignored |
| Throwing logger | caught; the operation is unaffected; reported once per connection on stderr |
| Entry | `kind` is a `string` (no literal-union field). Named params are the strings `"name=value"`; `logParams: false` gives `"?"`. `prepare` is logged separately from the statement run, so `db.query` logs `prepare` then `query` |
| Cost | with no logger nothing is built; only a null check per operation |
| Locals named `sql` | parameters and locals called `sql` were renamed (`text`, `query`) in the core, the SQLite driver, the fake driver and the docs, so none can shadow the exported `sql` tag |

#### autoImport (taken without consultation)

| Topic | Decision |
|---|---|
| Where | `tsv.package.json`, `tsv.autoImport: { include, exclude }`, lists of globs relative to the manifest directory; absolute paths and `..` leaving it are errors with `file:line:col` |
| Default | no `include`, nothing is auto-imported |
| Order | matched files sorted bytewise by `/`-separated path, loaded before the entry's own imports, as if the entry began with `import "<file>"` for each; the entry is never duplicated. Post-order, once-only execution, cycle errors and `export internal` are unchanged |
| Exclude | always wins over `include`; a directory pattern excludes everything below it; it affects only the auto-import, an explicit `import` of an excluded file still works |
| Globs | `*`, `?` in one segment, `**` across directories, own matcher over `path.Match`; only `.tsv`; `vendor/`, `node_modules/` and dot directories skipped; `*.test.tsv` not implicitly excluded; no match is not an error |
| Scope | root project only (a dependency's is ignored, like its permissions); `tsv debug` ignores the manifest; `tsv dev` restarts when the matched set changes (the tree is walked at most every 250ms) |
| DI hint | `no implementation registered for interface X (the class must be part of the program: import its file or add it to tsv.autoImport.include in tsv.package.json)`; the manifest part only with a manifest |
| Bytecode | unchanged; a project without `autoImport` builds byte-identically |

#### HTTP transport (taken without consultation)

Stage 36, part A. The owner asked: "implemente no http compatibilidade com http1, http2, http3, tls com certificados, capacidade de fornecer arquivos estaticos" and **explicitly authorized `github.com/quic-go/quic-go`** (with what it pulls in).

| Topic | Decision |
|---|---|
| Dependency | `github.com/quic-go/quic-go` v0.45.2: the newest release whose `go.mod` says `go 1.21`, so `go.mod` keeps `go 1.21` and no toolchain bump. Indirect: `quic-go/qpack`, `golang.org/x/net` (also used directly for `h2c`), `golang.org/x/text`, `golang.org/x/exp`, `golang.org/x/mod`, `golang.org/x/tools`, `go.uber.org/mock`, `onsi/ginkgo/v2`, `go-task/slim-sprig`, `google/pprof` (module-graph only; the build compiles `quic-go`, `qpack`, `x/net`, `x/text`, `x/crypto`, `x/sys`) |
| Build tag | `-tags noquic` drops quic-go (`vm/http3_stub.go`): `"h3"` then fails at `serve()` with `HTTP/3 is not available in this build`. Default builds include it; `CGO_ENABLED=0` works (quic-go is pure Go) |
| Handler model | unchanged: one `httpServer.ServeHTTP` behind every transport. `request.httpVersion: "1.1" \| "2" \| "3"` (readonly) is the only difference |
| `serve` options | `tls: { cert, key, minVersion? }`, `protocols?: ("http/1.1" \| "h2" \| "h3")[]`, `h2c?: boolean`; `Server.scheme` |
| Defaults | with `tls`: http/1.1 + h2; without: http/1.1 only |
| PEM typing | `string \| Uint8Array \| { path: string }`. A bare string must contain `-----BEGIN` or it is a `TypeError` (a path is never guessed). Same type for `fetch`'s `tls.ca` |
| Validation | at `serve()`: cert/key parse and match, certificate not expired or not yet valid, `minVersion` is `"1.2"` or `"1.3"`, `h3` or `h2` without tls (and without `h2c` for h2) is an error, `h2c` with `tls` is an error, `protocols` with only `"h3"` is an error (clients discover h3 through Alt-Svc from TCP) |
| h2c | cleartext HTTP/2 with prior knowledge only (no `Upgrade: h2c`), behind `h2c: true`, next to http/1.1 on the same port |
| HTTP/3 | quic-go on UDP, same port number as the TCP listener; TLS 1.3 always; `Alt-Svc: h3=":port"; ma=2592000` is added to TCP responses that did not set their own; none on h3 responses. With port 0 the UDP side is retried (up to 8 times) if the chosen TCP port is taken on UDP. `Server.close()` waits for h3 requests in flight, then closes the socket |
| Permissions | cert/key/CA files: `Host.CheckPath(read)` (so `--allow-read`), checked on the VM's turn; PEM contents need nothing. Listening: `CheckNet(listen)` as before. The UDP bind is checked again through `Host.CheckNet` with the real port and denied as `net access to "host:port" (listen, UDP for HTTP/3) denied`; one `--allow-net` entry covers TCP and UDP. No second path to the machine |
| fetch | `ForceAttemptHTTP2: true` (h2 over TLS through ALPN). New `tls: { ca }`: replaces the system roots for that call. No skip-verify option exists. No h3, no h2c, no client certificates in `fetch` |
| serveStatic | `serveStatic(root, { index?, dotfiles?, cacheControl? })` returns `(req) => Promise<Response \| null>`; only GET/HEAD (others return `null`, the caller decides 405); `null` when nothing matches. `root` is resolved and checked (`CheckPath`) at the call; a missing root or one that is not a directory throws |
| Traversal | the URL path is percent-decoded once; `..`, NUL, `\`, and `:` in a segment are refused; dotfiles refused by default; the final real path (`EvalSymlinks`) must stay inside the real root. A refusal is `null` (404 in the caller), never an error |
| Static headers | extension table (html css js mjs json txt svg png jpg jpeg gif webp ico woff2 wasm pdf xml), `application/octet-stream` fallback, `charset=utf-8` on text types; weak ETag `W/"size-mtimeMs"`, `Last-Modified`; `If-None-Match` wins over `If-Modified-Since`; one `Range` (206/416), several or malformed ranges serve the whole file; `If-Range` honoured; `Accept-Ranges: bytes`; a directory without trailing slash is `301` to the slash |
| Streaming | the file is an `*os.File` in the host stream table, read in 64 KiB chunks by the response loop; a range narrows it with `io.LimitReader` |
| Bytecode | unchanged; the interpreter loop is untouched |
| Limits | no `Upgrade: h2c`, no WebSocket, no h3 in `fetch`, no 0-RTT policy, no multi-range responses, no compression, no URL prefix in `serveStatic` |

## Built-in DI providers (taken without consultation, asked 2026-12-04)

| Topic | Decision |
|---|---|
| What is built in | `EventEmitter<E>` only: the container already owns one emitter per map (`container.events<E>()`), so injecting it needs no registration. Other core classes (`Logger`, `Connection`...) need configuration and stay explicit (`container.register`) |
| Encoding | a dependency by name `$events` in the providers table; the factory calls `r.events<E>()`. No bytecode change; `$` cannot start a user's `@inject` name in practice |

## HTTP router (taken without consultation)

Stage 37. The owner fixed the API (module-level `http`, `create()`, methods incl. QUERY, groups, `use`, `onError`, lifecycle, cookies, `prefix`, typed params, regex subset, `static`, `listen`). What follows is what the brief left open.

| Topic | Decision |
|---|---|
| Modules | `tsv:http/core` is the old `tsv:http` (transport, untouched, plus `Headers.getSetCookie()`); `tsv:http` re-exports all of it and adds the router. The globals `fetch`, `serve`, `Request`, `Response`, `Headers`, `Server` now load `http_core`, so a program that only uses them does not pull the router and `tsv:regex` |
| QUERY transport | nothing to change: Go's `net/http` accepts any token method on server and client, and the VM passes `method` through as is. Verified end to end: `fetch` with `method: "QUERY"` and a body, over HTTP/1.1, and Go clients over TLS h1 and h2 (`vm/http_transport_test.go`) |
| Methods | `get post put patch delete query head options all`; `all` is GET, POST, PUT, PATCH, DELETE and QUERY (not HEAD/OPTIONS). `route(method...)` not added |
| Typed params | three pseudo types only the library may write, like `$awaited`: `$route` (a bound that makes a type parameter keep the string literal of its argument, like `keyof` does; a non-literal argument is the error `a route must be a string literal so that its parameters can be typed`), `$cat<A, B>` (concatenation of two literals: group prefix then route) and `$params<R>` (the object type `{ name: string; opt: string \| null }`), plus `routeParams<R>(map)` that builds that object from a `Map<string, string>` by desugaring to an object literal. `compiler/check_route.go`; the route grammar is parsed by the checker and by the runtime separately and a test pins them to the same errors. No bytecode change. A non-literal route is refused: the language has no sound `Record<string, string>`-like type |
| Bound resolution fix | a bound of a type parameter (`H extends Response \| Promise<Response>`) is now resolved in the module that declares it, not the caller's: a bound naming a library type used to fail in user code (`unknown type "Response"`) |
| Handler return | only `Response` or `Promise<Response>` (`H extends Response \| Promise<Response>`): `null`, a string, a missing `return` are compile errors. A handler that only throws declares `(ctx): Response` |
| Order | `onRequest` hooks, match (404/405/OPTIONS decided here, no middleware), middleware outermost first, handler, nearest `onError`, `onResponse` hooks (always), `Set-Cookie` lines appended. Hooks take `Ctx<NoParams>`: they run before or across routes |
| Middleware order | all `use` of a scope apply to all its routes regardless of call order (the chain is built per request from the scope's list), outermost scope first |
| Error scope | an error in a middleware goes to the `onError` of the scope that registered that middleware (then its parents); an error in the handler to the route's scope. The default handler: 500 `Internal Server Error` for status >= 500 (stack to stderr), else status and message for `HttpError`. A throwing `onError` is logged and the default answers; a throwing `onResponse` hook is logged and ignored |
| 405, OPTIONS, HEAD | 405 with `Allow` (sorted `GET, HEAD, POST...`, `OPTIONS` always, `HEAD` when GET exists); `OPTIONS` without a route answers 204 with the same `Allow`; HEAD without a route runs the GET route and drops the body. 404 and 405 do not run route middleware (404 runs the global ones through `onNotFound`) |
| Matching | segment trie with backtracking; per segment: static, constrained (in registration order), plain, then catch-all; a trailing slash is ignored; params are percent-decoded as UTF-8, a malformed `%` or invalid UTF-8 is 400; an empty segment never matches a param. Duplicate = same method and same pattern text node (constraints compare by source); `/a/:x` and `/a/:y` are one node, so a duplicate. Optional param `:n?` registers the route also at the node before it. Routes may be added after `listen` and apply to the next request |
| Prefix | `create({ prefix })` or `prefix()` before the first route; no params; a trailing `/` is dropped |
| Regex | `tsv:regex` exports `Regex` (also usable by programs). NFA simulation, per code point, anchored. `\d \w \s` ASCII. `.` excludes line terminators. Counts up to 1000 and 20000 instructions. Groups group, never capture. Unsupported features are `SyntaxError`s naming them. `(a+)+b` over 20000 `a` runs in the tests. Not a general-purpose RegExp: no search, captures, flags |
| Cookies | values must be RFC 6265 cookie-octets; the library never encodes, `encodeCookieValue`/`decodeCookieValue` do (UTF-8 percent-encoding, `%` included, null on malformed). Names are tokens. `SameSite=None` needs `secure`; `__Secure-` and `__Host-` rules enforced; `domain` and `path` restricted; a cookie of the same name, path and domain replaces the earlier one; one `Set-Cookie` line each. Signed cookies **are included**: `name=value.signature` with HMAC-SHA256 over `name=value` (base64url), constant-time compare through `crypto.timingSafeEqual` |
| Store | `Key<T>` objects, `ctx.set(key, value)` / `ctx.get(key): T \| null`; entries are `Box<T>` read back with the library-only `cast<T>`, sound because only the key's own `T` ever wrote that id |
| Static | `static(prefix, root, options)` strips the prefix and calls `serveStatic`; routes win over mounts; missing file continues to 404 (`onNotFound`); other methods under a mount that no route claims: 405 `Allow: GET, HEAD`; the directory redirect keeps the prefix |
| `listen` | one per router (a second throws); `close()` also resets it; no signal handling |
| Limits | no body size limit, compression, timeouts, WebSocket; no `route(method)`; hooks cannot see typed params |

## Stage 39: compiled libraries (`.tsvl`), decided by the owner on 2026-12-14

Goal: ship a package without its source. Bytecode only makes reading harder (as a `.jar` or a .NET
DLL); `tsv disasm` still reads it, and the docs must say so.

| Question | Decision |
|---|---|
| Generic exports | Shipped as a **typed intermediate form** (no comments, no local names); the consumer's compiler monomorphizes them for its own types, as Rust does with its metadata. |
| Trust in third-party bytecode | A **bytecode verifier** in the VM (types, stack heights, jumps, constant and function indices, handler ranges) runs on every linked library, so a tampered `.tsvl` never runs; plus an **optional ed25519 signature**, with trusted keys listed in `tsv.package.json`. |
| Declaration format | A **`.d.tsv` text file**, as TypeScript's `.d.ts`: the language's own syntax with `declare` and no bodies, each export preceded by its `/** */` comment. `tsv build --lib` writes it next to the `.tsvl` and also embeds it there. The compiler reads it with the existing parser. Generic bodies are **not** in it; they stay in the `.tsvl` as the typed intermediate form. Unlike TS, a `.d.tsv` that lies would break the VM's guarantees, so the linker checks every declared export against the bytecode (same name, same type, verified by the 39a verifier); a mismatch is a compile error. `tsv.sum` and the signature cover both files. |
| Editor support | A `.tsvl` carries everything the LSP needs, so a compiled package works in the editor like a source one: every export's declaration (types, signatures, members, overloads, generics with bounds, decorators that affect typing) **and its documentation comments** (`/** ... */`, kept verbatim with `@param`/`@returns`/`@example`/`@deprecated`). Hover, completion (with the doc) and signature help read them; go to definition opens the package's `.d.tsv`. As a prerequisite, the LSP learns to show doc comments for source code too, which it does not do today. |

Split: 39a verifier; 39b the `.tsvl` format, `tsv build --lib`, declarations, generic IR and linking
into one `.tsvc`; 39c signatures and distribution with `tsv get` and `tsv.sum`.

## LSP doc comments (taken without consultation)

Prerequisite of stage 39 ("Editor support"). No bytecode change; the language is unchanged.

| Question | Decision |
|---|---|
| Which comments | Only `/** ... */` (not `/*`, `/***` or `//`). It documents the declaration that follows it with only whitespace and other comments between; with several, the nearest wins. A comment separated by code is not attached. Decorators and modifiers (`export`, `static`, `async`, `native "k"`...) may sit between. |
| Storage | By the position of the declaration's name, in an unexported map of `File` (`compiler/jsdoc.go`). No AST node changes, so the formatter, codegen and bytecode cannot depend on it. |
| Tags | `@param`, `@returns`/`@return`, `@throws`, `@see`, `@example` (kept as code, fenced as `tsv` unless it has its own fence), `@deprecated [reason]`; any other tag is kept verbatim. `{type}` in `@param`/`@returns` is dropped: types come from the signature. |
| Inheritance | A method or property without a comment shows the one of the member it overrides or implements (base classes, then interfaces, transitively). |
| Signature help | Triggers `(` and `,`; one signature per call (the language has no overloads). The text up to the cursor is closed with the missing brackets so an unfinished call still parses. |
| Deprecation | A use of a `@deprecated` symbol is a Hint (severity 4) with `DiagnosticTag.Deprecated`; completion items carry `CompletionItemTag.Deprecated`. They are not errors: `tsv build` and `tsv run` never see them. Tags are always sent; clients that do not know them ignore them. |
| Stdlib | The most used APIs of `tsv:http`, `events`, `di`, `tdbc`, `crypto`, `fs`, `path` and `process` got `/** */` (existing `//` notes were converted, not dropped). The comments shift the line numbers of the stdlib in the line tables of programs that import those modules, so their `.tsvc` differ from before in line tables only. |

## TSDoc (taken without consultation)

Upgrade of "LSP doc comments"; language, formatter and bytecode unchanged. `/** */` is parsed as TSDoc
(tsdoc.org) and the old JSDoc spellings keep working.

| Question | Decision |
|---|---|
| Modifier tags | Labels only, including `@alpha`/`@beta`/`@experimental`: no hint, no diagnostic. |
| `{@link}` | Resolved with the go-to-definition resolution (`Name`, `Class.member`, `ns.name`) to `file://path#Lline`; no location (the standard library) or no match renders as code. `{@inheritDoc X}` fills the empty parts of the comment from X (depth 8). |
| `@packageDocumentation` | The first such comment is the module's and attaches to no declaration. Shown on hover over an import path and a default-import name, with the exports. |
| Diagnostics | Hints only (severity 4): bad `@param`/`@typeParam`, unknown tag, malformed or unresolved `{@link}`. Not checked: arrow functions in variables, properties. |
| Stdlib | No rewrite; its comments already use the standard tags. |

## Stage 39a (taken without consultation)

The verifier (`vm/verify*.go`, `vm.Verify`) and bytecode **v11**.

| Question | Decision |
|---|---|
| Type information | A new trailing section of declared types (`spec/bytecode.md`, "Type declarations"): descriptors, local, field, global, upvalue, method and native signatures, three hint kinds. The smallest addition that lets the stack height and the operand types be proved; closures, interfaces and natives have no static callee, so their result arity needed it too. The interpreter ignores it. |
| Unions | Checked by membership, not by narrowing: one member of the right kind is enough, the interpreter's checked readers trap the rest. Re-deriving the checker's flow typing in the verifier, or emitting a narrowing instruction at every narrowed read, would have been a redesign and a slower interpreter. |
| Natives | The signature is image-declared per call site (the native table has one entry per name, arity and signature); the host does not hold typed signatures for its natives. Decided in 39b (and in Security P1): a library's natives are checked against the host table. |
| `cast<T>` | A class target now emits a checked `CAST` (was no code), so the verifier sees a typed value and a wrong class traps. Other targets stay unchecked and are typed by their declaration. |
| Unreachable returns | A non-void function ends with `HALT` then `RET` (was `RET`), and the failure path of an exhaustive `match` ends in `HALT`, so no path leaves a missing value on the stack. |
| When it runs | Always for a `.tsvc` from a file; for in-memory programs only with `tsv run --verify` or `TSV_VERIFY=1` (set in CI by the self-check test). About 0.5 ms per KB of code. |
| `tsv dev` | Rebuilds that reuse the running image's tables are not verified; the restart builds are. |

## Stage 39b (taken without consultation)

`tsv build --lib`, the `.tsvl` and the `.d.tsv`, and linking into one `.tsvc`. No change to the bytecode
(still v11) or to the `.tsvc` format; the `.tsvl` is a new container (`spec/bytecode.md`, "Compiled
libraries"). Open questions for the owner are marked **ask**.

| Question | Decision |
|---|---|
| The file | `.tsvl` = magic `TSVL`, version 1, the library's name, the standard modules its code links, the `.d.tsv` text, the generic IR text, two name tables (exported functions and classes to indices of the program) and the library's program as an embedded, complete `.tsvc` image (own header, validation and trailer), closed by a SHA-256 trailer of the whole file. The embedded image is read by the existing `Unmarshal`, so every structural check of the loader applies to a library too. `tsv disasm x.tsvl` prints the declarations, the IR and the disassembly. |
| What is built | `tsv build --lib entry.tsv [-o x.tsvl]` compiles the entry and its files like a program, except that the top-level code of the standard modules is left out (the consumer runs its own), then writes `x.tsvl` and `x.d.tsv` next to each other and links the result into a probe program that imports every export, the way a consumer will: a library that does not link against its own declarations is not written. Local and upvalue names and columns are dropped (not needed by a stack trace). A library may import its own files (relative paths) and the standard library; another `.tsvl`, a remote package or an alias import is an error. The library's top-level code runs, once, where the consumer imports it, before the consumer's own. |
| The `.d.tsv` | Written **by cutting the library's own source**, token by token, so a declaration is exactly what was written: `export declare function f(...): T;` (body replaced by `;`, parameter defaults and modifiers kept), `export declare class C { private x: T; constructor(...); m(): T; get p(): T; static s(): T; }` (every field and method **in source order, private ones included**: the consumer's field and vtable slots must equal the library's), interfaces, aliases and enums verbatim. Each declaration keeps its `/** */` comment; so does each class member. A field written `x = 0` gets the type the checker inferred. A class that has no constructor gets `constructor();`. Declarations the exports mention (a type, or, from a generic body, a helper function or class) are pulled in, not exported. The standard-library imports of the library files are repeated at the top. |
| Not supported yet | Refused with `file:line:col` at build: exported variables, generic classes and generic methods, static fields, decorators and decorated members, traits, enums with data, `export ... from`, `export * from`, renamed exports (`as`), arrow-function generics (`const f = <T>(...) =>`), a subclass without a written constructor, two declarations of one name among the library's files. Each can be lifted later without changing the file format. |
| Parsing the `.d.tsv` | The existing parser, in a mode chosen by the `.d.tsv` file name: `declare` before a declaration, and a function, method or constructor ending in `;` instead of a body. Such a function is `Extern`: the checker skips its body and the definite-assignment rule, codegen emits an empty body marked with the library as its `Stub`. The formatter needed no change (round trip covered by `compiler/testdata/fmt/declarations.d.tsv`). |
| Generic IR | The IR is the **source text of each generic function with its comments removed and its local names replaced**, the same tokens the compiler already keeps to monomorphize (`FuncDecl.Toks`). It is not a checked AST. Reason: a serialized checked AST would duplicate the AST and the checker's type tables, and re-parsing the text is the path generics already use. The consumer parses the text, and gives the bodies to the generic declarations of the `.d.tsv` (which has them body-less); a body that uses something the library never declared is a compile error at build (`--lib` links a probe). A generic body can call the library's non-generic functions, which stay bytecode. Local names are renamed by a scope-aware pass over the parsed body (`compiler/library_rename.go`): every `let`/`const`, nested function and its parameters, `for`/`for of` and `catch` variables and `match` bindings become `$0`, `$1`... (a `{ x }` shorthand becomes `{ x: $3 }`, a `match` pattern `{ x }` becomes `{ x: $3 }`); hoisted nested functions see the whole block. **Kept:** the generic function's own parameter names (they are in the `.d.tsv`, and callers may use named arguments), module-level names, members, types, named-argument names (only declared functions accept them) and string contents. A consumer's error inside a generic body points at `<lib>.ir.tsv` and shows the opaque names. |
| Linking | After the consumer is compiled, `Program.Link` (`vm/link.go`) appends the library's tables to the program's, rewriting every index (constants, globals, functions, natives, types, descriptors, files, handlers, hints, local and field types, jump-table keys of `SWITCH_STR`, class metadata). The consumer was compiled from the `.d.tsv`, so each declared function, method, constructor and class is a **stub** (a `Function`/`TypeInfo` with `Stub` set, never serialized): the library's code is put **in the stub's slot**, so every call the consumer emitted stays valid, and the class's `TypeInfo` is the stub's (the library's layout must equal the declared one). The library's own top-level code is the stub `$init`, called by a statement the loader adds to the `.d.tsv` module. A stub nothing implements (a `.d.tsv` imported alone) is an error. |
| Declarations against bytecode | Every stub is compared with its function: parameter count, `async`, generator, every parameter type and the result, as verifier descriptors (so a class or a view is compared by identity, a union by members). A class is compared field by field (slot, kind, declared type), method by method (slot, signature), base class and interfaces. A mismatch is `lib.d.tsv:L:C: "add" is declared (number, number) => string but the bytecode is (number, number) => number`, at the declaration. Missing in the library: also an error at the declaration. |
| Standard library inside a library | A library carries its own copies of the standard code it uses (`Map<string, number>` methods, `Error`...). The linker merges **standard classes and structural views** with the program's of the same name and layout (a `RangeError` thrown by a library is the one a `catch` of the consumer names; `instanceof` works), appends everything else, and maps **standard globals by name** to the program's (the library never runs the standard modules' own top-level code; the program does, and the library records which standard modules it needs, which the loader adds to the program). A user class of the library never merges (it has a file; a standard one has none or an `@std/` file). Limitation: merging looks at name, layout and the text of the member types, not at the type arguments' identity; a `Map<string, Foo>` of the library's `Foo` merges with a `Map<string, Foo>` of the program's own `Foo` only if their declarations read the same, and if they do not match the verifier refuses the program. |
| Verification | `Program.Link` is followed, always (also for an in-memory `tsv run x.tsv`), by `vm.Verify` of the **whole linked program**: the library is third-party code and the verifier is what lets the interpreter skip checks. The library's own program went through `Unmarshal` first. |
| Natives (the open question of 39a) | A library may only call natives the host has: every `NativeRef` is compared with `vm/native_sigs.go` (`checkNativeRef`), after the descriptors are remapped, and the linker refuses an unknown name or a signature that disagrees (`the library calls the native "Os.exec", which this VM does not provide`). A library cannot declare natives itself (`native` is parsed only in `@std/` files). |
| Resolving imports | A path ending in `.tsvl` is a library, from a relative import (`./x.tsvl`) or an alias target; a directory import (alias, vendored or cached remote package) loads `index.tsv`, else `index.tsvl`. A bare `./x` is still an error. A `tsv.package.json` is not needed. Not done (39c): `tsv get` of a package that ships only a `.tsvl`, `tsv.sum` over both files, signatures. |
| Editor | The `.d.tsv` is the module the checker sees, so hover, completion, signature help and diagnostics work as for source; docs come from its `/** */`. Go to definition opens `x.d.tsv` next to the `.tsvl` (a library in a directory without its `.d.tsv` still works, the position just has no file to open). |
| `tsv dev`, `tsv repl` | Refuse a program that links a library (`not supported ... yet`): their seeded rebuilds assume every function comes from the compiler. |
| Side fix | `orderClasses` listed a base class imported from another module again in its own `ordered` list, so a class extending an imported class that has constructor metadata repeated that class's `ClassMeta` and failed verification (`class metadata 1 repeats type N`). A base is now visited only inside its own file. |
| Not protection | A `.tsvl` is bytecode: `tsv disasm` reads it, as a `.jar` or a .NET assembly is read by a decompiler. It makes reading harder; the owner's code is not secret. Stated in `docs/language/creating-packages.mdx`. |

## Stage 39c (taken without consultation)

Signatures and distribution of compiled libraries. The `.tsvl` container goes to **version 2**; the
`.tsvc` format and the bytecode (v11) do not change. Open questions for the owner are marked **ask**.

| Question | Decision |
|---|---|
| Embedded or detached | **Embedded**, in a new section of the `.tsvl` before the SHA-256 trailer: `u8 signed; if 1: str keyId, [64] ed25519 signature`. Reason: the file travels alone through `tsv get`, `vendor` and `tsv.sum` with no second file to forget or strip, and the `.d.tsv` text is already inside the `.tsvl`, so one signature covers the declarations, the generic IR and the bytecode. Version 1 files (never released) are refused with "rebuild the library". |
| What is signed | `"TSVL-sig-v1\0"` followed by every byte of the file before the signature section (header, name, standard modules, declarations, IR, export tables, program image). The signature and the key id are not part of it; the trailer, which is not a signature, covers all. |
| Disk `.d.tsv` | The compiler reads the declarations from the `.tsvl`, never from the `.d.tsv` next to it. That file only serves go to definition, so a `.d.tsv` on disk that differs from the embedded text is a compile error at the import (a tampered copy would mislead the editor). A missing one is fine. |
| Keys | ed25519 from the Go standard library only. Public key text: `ed25519:<64 hex>`. Key id: the first 16 hex digits of the SHA-256 of the 32 public bytes. `tsv keygen <name>` writes `<name>.key` (`tsv-ed25519-private:<64 hex seed>`, mode 0600, refuses to overwrite) and prints the public key and the id; the private key is never in the manifest. `tsv build --lib --sign <keyfile>` refuses a key file readable by group or others (Unix), as ssh does. |
| Trust | `tsv.package.json` of the **root project** (the one being built; a dependency's list is ignored, like its permissions): `"tsv": { "trustedKeys": ["ed25519:..."], "requireSigned": true }`. Both optional. One list for every library, not a mapping per package: the smallest design; a per-package mapping can be added without breaking it. |
| Policy | Unsigned: loads, unless `requireSigned` is true. Signed with a key not in `trustedKeys`: compile error (also when the signature would be valid: an unknown signer is not trusted). Signed by a trusted key with a bad signature: compile error. All errors are reported at the import statement (`file:line:col`) and name the library and key id. `requireSigned` with an empty list refuses every library. The check runs for every `.tsvl` the program links, from a relative path, an alias or a remote package; the verifier of 39a still runs on top of it. |
| `tsv disasm` | Prints `signed by key <id>` or `not signed`. It does not say whether the signature is valid: that needs a trusted key, which is the manifest's business. |
| Distribution | Nothing new in `tsv get`: it fetches a git tree, `tsv.sum` hashes every regular file of it (`dirHash`), so a package that ships `index.tsvl` and `index.tsvl`'s `.d.tsv` is covered like source, and `tsv vendor` copies the tree. Resolution already falls back to `index.tsvl`. A test with a local git repository proves get, build, tsv.sum, vendor and tamper detection. |
| Limits kept | A library still cannot import another `.tsvl` or a remote package (stage 39b, same reason: the link of nested libraries and their trust are not designed). The other 39b "not supported yet" items stay. |
| Not protection | A signature says who published the bytes; it does not make them safe (the verifier and the permissions do that), and a trusted key that is stolen signs anything. No revocation, no expiry, no timestamps. Decided by the owner (2026-12-15): `tsv.sum` records the signers, as a fourth field `signer:<ids>` on the line of a tree with signed libraries (sorted key ids, part of the compared value), so a change of signer shows in the diff. |

## Go 1.27 and quic-go upgrade (decided by the owner, 2026-12-14)

A security audit found net/http CVEs in Go 1.22.2 (CVE-2025-22871 bare-LF chunk extension smuggling, CVE-2024-24791, CVE-2025-4673) and CVE-2024-53259 in quic-go v0.45.2.

| Question | Decision |
|---|---|
| Toolchain | Built and tested with Go 1.27.5. `go.mod` says `go 1.26.0`, quic-go's floor; `GOTOOLCHAIN=local` stays, so Go 1.26+ must be installed. |
| Dependencies | quic-go v0.66.0 (`http3.RoundTripper` is now `http3.Transport`), qpack v0.6.0, x/crypto v0.54.0, x/net v0.56.0. `x/exp`, `x/mod`, `x/tools` and the test-only modules left the graph. The authorized list in AGENTS.md is updated. |
| SQLite linking | Go 1.24+ rejects `#cgo LDFLAGS: -l:libsqlite3.so.0`. The binding now uses `dlopen`/`dlsym` (`-ldl`): hand-declared function pointers resolved once, small C shims, so the Go side is unchanged. The authorizer, defensive mode and limits are untouched. A missing library or symbol is an error at `TDBC.connect` (`TDBC_NO_DRIVER`), not a binary that will not start. `sqlite.Available` became a function: true only if the library loaded. |
| Regression | `TestServeRejectsBareLFChunkExtension` sends a bare-LF chunk extension over raw TCP and requires a refusal, so a toolchain downgrade is caught. |

## Security P0-A (2026-12-14)

Findings of the security audit, decided by the owner.

| Question | Decision |
|---|---|
| Manifest search | `tsv.package.json` and `tsv.config.json` keep governing a project automatically, but the upward search stops at the first `.git` or at `$HOME`. A manifest in `/`, the temp directory, a world-writable directory or file, or (Unix) owned by someone but the user or root is an error naming the file and the reason, not silently ignored. No ownership check outside Unix. |
| Untrusted projects | A project's own manifest grants what it lists. `tsv permissions show`/`check` first; warning box in `docs/tooling/permissions.mdx`. |
| Protected files | `Permissions.DenyWrite` (a field added in `vm/host.go`, checked first in `CheckPath`, even with `All`): the project's `tsv.package.json`, `tsv.config.json`, `tsv.sum`. `envFiles` are not protected (they are data inside the project and cannot widen permissions). Hard links are out of scope. |
| `tsv dev` | When a manifest change would grow any grant, the running grants stay and a message asks to restart `tsv dev`; shrinking applies. |
| `envFiles` | Relative and confined to the manifest's directory, symlinks compared by real path; error at `tsv.package.json:line:col`. |
| Flags and `all` | The per-kind precedence stays; a manifest `all` plus a per-kind flag prints a warning, and `permissions show` lists the kinds still granted. |
| Aliases | A pattern starting with `tsv:` or `node:` is a config error; those specifiers resolve to the stdlib before aliases. |
| `@std/` | Stdlib privileges follow the loader (`Module.Std` only for the embedded stdlib/prelude), and a user file whose display name would start with `@std/` or `<prelude:` is shown as `./@std/...`, so name comparisons (`@std/di.tsv`...) cannot be spoofed. |
| `tsv debug --port` | Loopback only; random 128-bit token printed on stderr and required in a first `authenticate` request; first line must be `Content-Length`; the command line's program and `--allow-*` always win over `launch`. Stdio (VS Code) is unchanged and has no token. |
| Union soundness | `seen` assumptions added during a failed union-branch attempt or a failed `structural` proof are rolled back, so only pairs of successful proofs persist. Recursive interfaces are still accepted (positive tests). |

## Security P0-B (2026-12-14)

HTTP denial of service and request routing, decided by the owner's audit.

| Question | Decision |
|---|---|
| String indexing | `strBox` caches on first use whether the string is ASCII or its UTF-16 units (`ustrOf`), so `length`/`charCodeAt`/`s[i]`/`slice` are O(1) per call after one O(n) pass (were O(n) per call: 63 s for 60 KB of "é"). Strings are immutable and the VM is single-threaded, so the cache needs no lock. The cache (2 bytes per unit, non-ASCII only) is not counted by `--max-memory`, as `strBox` is outside the heap registry. |
| Body limit | `serve({ maxBodySize })`, default 10 MiB, `Infinity` lifts it. Larger `Content-Length`: 413 before the handler. Growing chunked body: reads throw `NetError` code `EMSGSIZE`; `serve` and the router answer 413. |
| Header limit and timeouts | `maxHeaderSize` 64 KiB (431), `headersTimeout` 10 s, `idleTimeout` 60 s, `bodyTimeout` 30 s without progress (per-read deadline via `http.ResponseController`; `ETIMEDOUT`). No `WriteTimeout` (streaming responses). HTTP/2: 100 streams, idle timeout; HTTP/3: 100 streams, `MaxHeaderBytes`, idle timeout. Options in ms. |
| Host | A `Host` with `/ ? # @ \` or whitespace is a 400. HTTP/1.0 without `Host` uses the listener's local address, so the path cannot become the host. |
| `JSON.parse` keys | Past 8 keys an object keeps a `map` of key to position: linear, last duplicate wins, first position kept. |
| Static redirect | `Location` of the directory slash redirect is built from the non-empty path segments, never `//host`. |
| `fetch` redirects | `Authorization`, `Cookie` and `Proxy-Authorization` are dropped when the scheme, host or port changes (and stay dropped for later hops). |

## Security P1 (2026-12-14)

Bytecode verifier and VM robustness, from the security audit; stage 39b links third-party
bytecode, so a crafted `.tsvc` that passes `vm.Verify` must not desynchronize a frame, crash the
host or hang the verifier. No bytecode format change (still v11): the native metadata lives on
the host side.

| Question | Decision |
|---|---|
| Native signatures | `vm/native_sigs.go` is the host's authoritative table (argument count range, variadic, returns a value, primitive parameter and result kinds), generated from the stdlib declarations by `go test ./vm -run TestNativeSigsMatchDeclarations -update-native-sigs` and checked against them and the registry on every run. `bindNatives` refuses an image whose `NativeRef` disagrees. Four void natives (`Db.hold`, `Db.stmtClose`, `Crypto.fillRandom`, `Test.tag`) were registered as returning a value, so every call leaked a `null` onto the operand stack; they now return nothing. Non-primitive parameter and result types are still the image's word (checked per value by the native). |
| Method and interface calls | Method signature results are compared exactly with the function's (`Promise<R>` for async); overrides must keep arity and void-ness; an itable is built only for an implementation whose signature has the view's arity and void-ness (so a name collision between unrelated types is not a verifier error, it just is not a view). |
| Closures through `any` | Kept: the lattice's *any* still fits a function-typed slot (forbidding it would reject the library's `$any` plumbing). The call is checked at run time instead: `Verify` stamps each `CALL_CLOSURE`/`INVOKE_*` with whether the site leaves a value and the interpreter checks the callee before entering it. Costs one slice load per such call and nothing in verified-free (in-memory, unverified) runs. |
| Frame boundary | `RET`/`RET_VAL` trap if the frame holds fewer operands than its base; a Go `runtime.Error` anywhere in `exec` becomes an `InternalError` (not catchable by the program, stack trace, every fiber stops, exit status 1) and says it is a VM bug or a malicious image. |
| Generators | The verifier refuses `CALL` of a generator body and a generator entry function; entering one through a closure traps at the call; `GEN_YIELD` with no generator traps. |
| Verifier cost | Overlap is memoized per type pair with a 20 million comparison budget (`the program's type declarations make the verifier compare more than N type pairs`); all declarations are range-checked before cross-checks; `Unmarshal` validates the descriptor table; descriptor rendering visits at most 200 nodes. |
| Host goroutines | Async natives decode every argument on the VM thread; every host goroutine and database job runs under a recover that rejects the promise with an internal error and delivers at most once; completion builders run under a recover too. |
| JSON schemas | Validated (`jsonSchema.check`) before first use: kinds, element counts, shape in range and not an interface, every named field present; a class without the layout `Json`, `Date` or `Uint8Array` helpers expect is left alone instead of indexed. |
| bigint | `**` and `*` refuse results over 2^24 bits (2 MiB) with `RangeError: Maximum BigInt size exceeded` and check `--max-memory` before computing; node allows 2^30 bits, this VM's pure Go arithmetic cannot be interrupted, so the cap is lower. |
| `JSON.stringify` / inspect | Cycle detection by a set (O(1)), output written in place (no per-level copy), nesting capped at 10000 (`RangeError: maximum nesting depth exceeded`). `console.log` follows Node's depth 2: a container nested deeper prints `[Object]`, `[Array]` or `[ClassName]` (empty ones still print `[]`, `{}`). This changes the output of programs that print more than three levels. |
| Other | `NUM_TO_I64` rejects 2^63; `AWAIT` only in async functions, generator bodies and the entry function; `JUMP` and `JUMP_IF_TRUE` honour `Options.Interrupt` backward once the step budget is spent, the verifier refuses every other backward conditional jump or switch, and a handler placed before the code that threw is checked when the scheduler resumes into it (a crafted loop without `YIELD` could not be interrupted; checking all jumps cost 70% on `bench/numeric.tsv`, checking these two costs nothing measurable); `tsv disasm` is covered by the loader's descriptor check. |
| Not done | A host-side check of non-primitive native parameter and result types (needs the compiler's type lowering in the VM); preempting a crafted loop that is not interrupted still depends on `Options.Interrupt` (the CLI sets none, so `tsv run` of a hostile image can spin until killed). |

## Security P2 (2026-12-14)

Hardening findings (resource limits, defaults, supply chain, tooling) of the security audit. Where a
decision changes what users see, it is marked **default change**. No bytecode change (still v11).

### HTTP

| Question | Decision |
|---|---|
| `fetch` gzip | `DisableCompression: true` on the transport: `fetch` no longer sends `Accept-Encoding` nor decodes. A program that wants gzip sends the header and decodes. (A 200 KB body no longer becomes 200 MB.) **Default change** |
| `maxResponseSize` | `fetch(url, { maxResponseSize })`, default 64 MiB, `Infinity` lifts it. Bounds `bytes()`, `text()` and `json()` (not chunked `read()`): over it, `NetError` code `EMSGSIZE` ("the response body exceeds maxResponseSize (N bytes)"), like the server's `maxBodySize`. The body is cancelled. |
| OPTIONS and 405 | Run through the middleware chain of the scope of the first route found on the path under another method (`RouteHit.allowScope`), with the automatic answer as the innermost step; a static mount's 405 goes through the mount's scope. Auth and CORS now apply to them. **Behavior change** |
| Signed cookie secret | Shorter than 32 UTF-8 bytes: `TypeError` (in `setSignedCookie` and `getSigned`). Generate with `randomBytes(32).toString("base64url")`. No expiry (not cheap and compatible): documented, put a timestamp in the value. **Default change** |
| Cookie defaults | `ctx.setCookie`, `setSignedCookie` and `deleteCookie` default `httpOnly: true`, `sameSite: "Lax"`, `path: "/"`, and `secure: true` when the request URL is `https:` (the scheme the server saw: TLS, h2 or h3); what the caller passes, `false` included, wins. `serializeCookie` (low level) has no defaults. `deleteCookie` applies the same defaults so it matches the cookie it deletes. **Default change** |
| Static | `X-Content-Type-Options: nosniff` on every `serveStatic` response; the weak ETag is `W/"` + 16 hex digits of SHA-256 of `size-mtime` + `"` (deterministic across restarts, 304 behavior unchanged). |
| Router security headers | `X-Content-Type-Options: nosniff`, `Referrer-Policy: strict-origin-when-cross-origin`, `X-Frame-Options: DENY`, and `Strict-Transport-Security: max-age=15552000` only over TLS, added to every router response (after `onResponse` hooks) unless already set. No CSP by default. `http.create({ securityHeaders: false \| { xContentTypeOptions, referrerPolicy, xFrameOptions, strictTransportSecurity, contentSecurityPolicy } })`, each a string or `false`. Plain `serve` is untouched. **Default change** |
| Huge regex segment | Verified, not changed: a 64 KiB path with `:id(\d+)` matches linearly (test `a regex route parameter on a 64 KiB segment stays bounded`). |

### Resource limits

| Question | Decision |
|---|---|
| Argon2 | `verifyPassword(password, hash, { maxMemory, maxTime, maxParallelism })` (the argument order stays password, hash): defaults 64 MiB (bytes), 10, 4; over them it rejects with `RangeError` before running. A semaphore of `min(GOMAXPROCS, 4)` bounds concurrent jobs (hash and verify) and the memory of the jobs in flight (`Machine.argonBytes`) is checked against `--max-memory` with `fitsErr` before starting. **Default change** for hashes made elsewhere with more than 64 MiB / 10 passes / 4 lanes |
| TDBC results | `Stmt.Run(params, names, maxBytes)` stops building rows past the budget with `TDBC_TOO_LARGE`; budget = min(`maxResultSize` (connect option, default 256 MiB, `Infinity` none), `--max-memory` minus the live heap). **Default change** (a 300 MiB result used to work) |
| Strings and buffers | `replace`/`replaceAll` bound the result size (`replaceSizeBound`, with `$&`, `` $` ``, `$'`) before building and fail with `invalid string length` or `out of memory`; `Buffer.byteLength` checks `fitsErr` and the latin1 encoder no longer builds `[]rune` and `[]uint16` (6x the input); dotenv expansion caps a value at 1 MiB and the file at 16 MiB (`env file: the expanded value of K is too large`); `joinArray` writes into one builder, detects cycles with a set, fails at depth 10000 (`maximum nesting depth exceeded`) or at 512 Mi units (or what `--max-memory` leaves in `Array.join`); `String(array)` keeps what it built past those bounds. |

### Compiler

| Question | Decision |
|---|---|
| Nesting | 1000 levels of expressions, statements and types (`parser.nest` in `assignment`, `statement`, `postfixType` and prefix operators): `nesting is too deep` with file:line:col; operator chains do not count (100000 terms check fine). |
| Type size | `resolve` rejects a type of more than 100000 tree nodes (`type is too large to expand`); alias and generic instantiation of `[T, T]` 20 times used to take 4.6 s and 30 times over 50 s. |
| `$any` | An expression of type `$any` (or holding it) in a non-std module is an error. `Resolves.value()`, `Buffer.wrap` and `adopt` stay in the library, unusable from a program. |
| `K extends keyof` | In library declarations, a union for `K` is an error: one literal per call. |
| `export internal` | Compared by the real directory (symlinks resolved). |

### Packages and tooling

| Question | Decision |
|---|---|
| First pin | `tsv get`/`tidy` of a module without a `tsv.sum` line always download into a temporary directory, hash it there and replace the cache entry (`replaceTree`: rename the old away, rename the new in); the cache is not evidence. Vendor and offline paths are unchanged. |
| Import policy | `remoteSet.imports` is applied in `walk` to every node before its manifest is fetched; `tsv get`/`tidy` use the manifest's policy. Message: ``the dependency X@v is not allowed by the `import` permission``. |
| Module hosts | IP literals (any `net.ParseIP` form), hosts whose last label is not alphabetic (`x.1`, `127.1`) and any `localhost` label are refused by `validModule`. |
| `TSV_GIT_REWRITE` | No longer read from the environment: the package variable `gitRewrite`, set by tests only. `ls-remote` gets `--`. |
| `tsv fmt` | Writes through a temp file and `rename` (`writeAtomic`, shared with `tsv fix`): permissions kept, a symlink is replaced by the file, its target untouched. |
| VS Code | `tsv.path` has `"scope": "machine"`, and `extension.js` reads it with `inspect()` using only the user's global values (an `.vscode/settings.json` cannot choose the binary). The extension was rebuilt and reinstalled. |
| `cmpVersion` | Semver.org precedence for pre-release identifiers (`rc.2` < `rc.10`). |

### SQLite, TDBC and misc

| Question | Decision |
|---|---|
| Side files | Read-write open: `CheckPath(write)` on `<db>-journal`, `-wal`, `-shm` (a grant of one file no longer opens a database for writing: `PermissionDenied` naming the side file). Read-only open of a WAL database (header bytes 18-19 = 2): the same for `-wal` and `-shm`, else refused (chosen over `immutable=1`, which would let a concurrent writer corrupt the read and needs a `file:` URI the binding refuses). Non-WAL read-only: unchanged. **Behavior change** |
| `debug` logging | `logParams` defaults to **false** (`"?"` in the log); `setLogger(logger)` without the flag also hides values; a custom `logger` is also given `"?"` unless `logParams: true`. **Default change** (tests that read values pass `logParams: true`) |
| `registerDriver` | Throws `TdbcError` for a taken name; `{ replace: true }` swaps on purpose. **Behavior change** |
| `Process.cwd` | Left ungated, documented as information, no change. |
| `tsv permissions check` | `vm.NativePermissions` lists every kind a native may need: `Http.serve`/`Http.fetch` are `net` and `read` (certificate and CA files), `Db.open` `read` and `write`; `NativePermission` is its first element. |
| Snowflake | A non-finite clock is `RangeError: ... not a finite number of milliseconds`; a logical clock more than `maxBackwardMs` ahead because of throughput says "the id clock is N ms ahead of the clock", and only a clock that really went back says "moved back" (it did for both). `createHash("blake2b")` and `"blake2b512"` (512 bits, `x/crypto/blake2b`, already a dependency) are accepted; HMAC works with them. |
| Not done | A cookie expiry (documented instead), preempting a native that is already running when `--max-memory` is hit by Argon2 itself (it is refused before it starts), and `immutable=1` for read-only WAL opens. |

## Rest parameters in arrows, function types and constructors (taken without consultation)

| Topic | Decision |
|---|---|
| Where | Arrows, function expressions, function types (`(a: A, ...xs: T[]) => R`), constructors, and also interface/trait method signatures, as well as declared functions and methods. Same rules as before: last, array or tuple type, not optional, no default, no named arguments, no pattern. Untyped `(...xs) =>` takes its type from a rest function type in context |
| Function types stay exact | a rest function type is a type of its own (a flag in the interned signature, printed `(...number[]) => R`). `(...xs: number[]) => R` is not the same as `(xs: number[]) => R`: neither is assignable to the other, and the rest element types must be equivalent. A declared rest function, method or arrow has the rest type. This changes what the stage 34a row said ("a normal array parameter in the function type"): a rest function used to be assignable to `(number[]) => R` |
| Calls through a value | the checker packs the trailing arguments into an array literal, as for a declared rest function (`f(1, 2)`, `f(...xs)`); no opcode, no bytecode change (the runtime value is an ordinary closure taking the array) |
| Constructors | `new C(...)` and `super(...)` pack the rest; a subclass with no constructor declares the same rest (a tuple rest is expanded into one parameter per element) and passes it on with a spread |
| Parameter properties | `constructor(public ...xs: string[])` is an error |
| DI | a rest parameter in the constructor of an `@injectable`/`@singleton`/`@scoped` class is an error: the container resolves each parameter as a dependency |
| `Parameters<F>` | of a tuple-rest function type: the fixed parameters followed by the tuple elements; of an array-rest one: an error (no variadic tuple) |
| Array-method callbacks | a rest function is refused as a callback (the helper passes elements, not a packed array) |
| Bytecode | no change |

## Package commands renamed (decided by the owner 2026-12-15)

The commands follow npm/pnpm, not Go, because the language looks like TS/JS. Rows above that say `tsv get`, `tidy` or `mod` keep the old names as history. `tsv get`, `tidy` and `mod` print a one-line hint and exit 2.

| Old | New |
|---|---|
| `tsv get <module>[@v]` | `tsv add <module>[@v] ...` (aliases `install <module>`, `i`); several modules |
| (none) | `tsv install` / `i`: downloads the graph, writes `tsv.sum`, never touches the manifest; `--frozen` fails if `tsv.sum` would change |
| (none) | `tsv remove` (`rm`, `uninstall`, `un`): drops direct dependencies and stale `tsv.sum` lines; error if not a dependency |
| (none) | `tsv update [module...]` (`up`): latest semver tag for the given or all direct dependencies |
| `tsv tidy` | `tsv prune` |
| `tsv mod why` / `tsv mod graph` | `tsv why <module>` / `tsv list` (`ls`) |
| `tsv vendor`, `tsv keygen` | unchanged |

## Object spread (decided by the owner 2026-12-15)

| Topic | Decision |
|---|---|
| What is copied | Only the fields of the operand's **static** type; the result has exactly the type the compiler sees. A class instance gives its public instance fields only (no methods, getters, private/protected, static), as TS's own-enumerable copy. A subtype's extra fields are not copied (difference from JS, documented). |
| Nullable source | `T \| null` is accepted as in TS: null copies nothing, and the fields from it become optional in the result unless a later spread or property defines them. |
| Typing | As TS: later entries win and the field takes the later type; an optional later field over an earlier one gives `earlier \| later`; left to right, each operand once. Result is a plain mutable object type (`readonly` dropped); with an expected object type the literal takes its members, excess check only for written properties. |
| Taken without consultation (TS as guide) | A union of object types is an error ("narrow it first"; distributing needs runtime branching). Arrays, strings, numbers, enums, functions and library classes (`Map`, `Set`...) are errors. A written property overridden by a later always-present spread field is an error, as in TS. Interface method members are not copied. `as const` with a spread is an error. A generic `T` is checked per instantiation (monomorphization), not rejected up front. |
| Bytecode | No change: `NEW` + per-field read and `SET_FIELD`; the operand goes in a scratch local. |

## Destructuring (decided by the owner 2026-12-15)

| Topic | Decision |
|---|---|
| Scope | Full, as in TS: array and tuple patterns, object patterns (`{ x, y: yy }`), defaults, rest (`[a, ...rest]`, `{ a, ...rest }`), nesting, holes (`[, b]`), in `let`/`const`, in the parameters of functions, arrows and methods (type on the whole pattern: `({ x, y }: Point) =>`), in `for (const [k, v] of map)` / `for (const { id } of list)` and in assignment expressions (`[a, b] = [b, a]`, `({ x } = p)`). |
| Destructuring an array `T[]` | Each element binding has type `T \| null`, and a missing element (array shorter) gives `null`, **not** a RangeError. With a default (`[a = 0] = xs`) the binding is `T` and the default is used when the element is missing. `...rest` gives `T[]` (possibly empty). |
| Destructuring a tuple | Exact element types; the arity is checked at compile time (a binding past the end is an error, as in TS). |
| Taken without consultation (TS as guide) | An object pattern reads only the declared fields; an unknown key is an error with line and column. An optional field binds `T \| null`; a default on it gives `T` and applies when the field is absent (`null` at run time). **A default on a field that is not optional is an error**, also on a required `T \| null` field: `null` is a value there, not "absent", and the language has no `undefined`, so a default would silently diverge from TS's undefined-versus-null rule. A default on a tuple element is an error for the same reason (the element is always present). Object rest copies the remaining fields of the static type exactly like an object spread (class instances: public fields; library classes and non-objects are errors). The source may not be null, nullable or a union (narrow first). A class instance may be destructured: public fields are read, methods are read as bound closures (as `const f = obj.m`), `private`/`protected` fields are errors. Evaluation order is left to right, the source once, a default only when needed, and it sees the names bound before it. A nested array pattern needs a default (the element may be null). A literal source of an array pattern is typed as a tuple (so `[a, b] = [b, a]` keeps the types). Parameter patterns take no `?` or default of their own (a default must be a literal, which a pattern is not): give the fields defaults. `catch ({ message })` and a pattern in the initializer of a classic `for` stay refused with dedicated messages. |
| Bytecode | No change: the parser lowers a pattern to a hidden `const` for the source and one declaration or assignment per name; the checker types each part (`PatGet`) and rewrites it to an index, a `.length` test, a field read, `??`, `slice` or an object spread, using scratch locals. The debug locals table, the outline and hover skip the hidden names (prefix `%`). |

## Narrowing in generic bodies (taken without consultation)

| Topic | Decision |
|---|---|
| Problem | A generic body is checked once per instance with concrete types, so narrowing over a type parameter (`v === null`, `typeof v === "string"`) is a lint hit for instances lacking that member. TypeScript never reports it inside a generic body. |
| Rule | Inside the body of any instantiated generic function or method (`checker.cur != nil`), the "this comparison is always true/false" diagnostics (non-nullable vs `null`, literal sets with no value in common, `typeof` of a kind the type cannot have) are not reported. The comparison still compiles as a real test. Minimal sound rule: after substitution the checker cannot tell a type-parameter operand from a concrete one, so the whole instance is exempt; non-generic code keeps the lints. |
| Dead branches | An `if`/`else if`/`else` branch whose condition narrows a variable to `never` in an instance is replaced by an empty block before checking: it is neither checked nor compiled. Sound because the narrowing is by type: no value of the instance's types can reach it. The verifier sees only live code. |

## tsv:querystring (taken without consultation)

| Topic | Decision |
|---|---|
| Module | `tsv:querystring` and `node:querystring`, written in TSX-VM (`stdlib/modules/querystring.tsv`), no natives. `parse`/`decode`, `stringify`/`encode`, `escape`, `unescape`. |
| Typing | No index signatures, so, as `dotenv.parse`, `parse` returns `Map<string, string \| string[]>` (alias `ParsedUrlQuery`, insertion order) and `stringify` takes `Map<string, QueryValue \| QueryValue[]>` with `QueryValue = string \| number \| boolean \| bigint \| null`. `stringify`/`encode` are generic over the value type `V extends QueryValue | QueryValue[] | string[] | number[] | boolean[] | bigint[]`, so they accept `parse`'s result, `Map<string, number>`, `Map<string, string[]>` and so on (see "Narrowing in generic bodies"). `URLSearchParams` is not accepted (it has its own `toString`). |
| Behaviour | As Node: `maxKeys` 1000 (0 unlimited), `+` is a space, repeated keys make an array, empty segments are skipped, a key without `eq` has "", `unescape` keeps malformed `%` sequences, `escape` keeps `A-Za-z0-9 - _ . ! ~ * ' ( )`. Non-finite numbers and null are written as "". A throwing custom decoder falls back to `unescape`, as Node. |
| Difference | Strings are UTF-8, so there are no lone surrogates and `escape` never throws (Node throws `URIError`). |

## Buffer parity with Node (taken without consultation)

Stage 31 (binary `Buffer`), in `stdlib/modules/bytes.tsv` and `vm/bytes.go`; no bytecode change.

| Topic | Decision |
|---|---|
| Encodings | `utf8`/`utf-8`, `hex`, `base64`, `base64url`, `latin1`/`binary`, `ascii`, and now `utf16le`/`utf-16le`/`ucs2`/`ucs-2`, for `from`, `toString`, `write`, `byteLength`, `isEncoding`, `indexOf`, `fill`, `transcode`. An odd last byte of utf16le is dropped when decoding. An unknown name is `TypeError: Unknown encoding: x`. |
| Where the code lives | Searching, comparing, writing a string, 64-bit and float access, `swap*`, `reverse`, `isUtf8`/`isAscii` and the integer readers and writers are natives (hot loops, bit patterns). `fill`, `copy`, `compare`, `alloc`, `transcode` and the argument rules are TSX-VM. |
| Errors | The messages are Node's (`The value of "offset" is out of range. It must be >= 0 and <= 4. Received 5`, `... must be an integer ...`, `Attempt to access memory outside buffer bounds`, `Buffer size must be a multiple of 16-bits`, numbers over 2^32 with `_` separators, bigints with `n`) and the errors carry Node's `code`: see "Buffer slice and error codes" below. |
| `null` for `undefined` | `at(i)` and `find` answer `number \| null`, where Node answers `undefined` (the language has no `undefined`; same as `Array.at`). |
| Indexing | `buf[i]` out of range keeps the language rule: `RangeError` on read and on write (Node reads `undefined` and ignores the write). |
| `isBuffer` | Takes `Uint8Array \| null` (there is no `unknown`/`any`); `Buffer.isBuffer("x")` does not compile. |
| `allocUnsafe`, `allocUnsafeSlow` | Zeroed, as `alloc`: a program can never see recycled memory. No pool; `Buffer.poolSize` is 8192 and unused. |
| Limits | `kMaxLength` and `constants.MAX_LENGTH` are 2 GiB (what `newBytes` accepts), not Node's 2^53-1. `kStringMaxLength` is Node's (536870888) and the VM's. `INSPECT_MAX_BYTES` is the fixed 50 that `console.log` uses. |
| Uint8Array superset | Because an override cannot widen parameters, `Uint8Array.indexOf`/`lastIndexOf`/`includes` take `number \| string \| Uint8Array` and `fill` takes `number \| string \| Uint8Array` with Node's `(value, offset, end, encoding)` forms; this is a superset of the TS signatures. A plain `Uint8Array.fill(number, ...)` keeps its clamped, relative-index behaviour; a `Buffer` is strict (`The value of "offset" is out of range...`). |
| Callbacks | `map`, `filter`, `forEach`, `some`, `every`, `find`, `findIndex` on `Uint8Array` take `(value) => ...` only: a callback with fewer parameters than the type is not assignable, so the index and array arguments are left out. `Buffer.map`/`filter` return a `Buffer`. |
| Skipped | `ArrayBuffer`-based `Buffer.from(arrayBuffer)`, `buf.buffer`/`byteOffset`/`parent`, instance `byteLength` (clashes with the static of the same name), `Blob`, `File`, `resolveObjectURL`, `SlowBuffer`, `toLocaleString`, `readUIntBE` with a non-number, `Buffer.from({type:"Buffer",data})`, `sort`, `reduce`, `copyWithin`, `with`/`toSorted`/`toReversed`, `Symbol.iterator`, `buffer.INSPECT_MAX_BYTES` assignment. The utf16le search is not 2-byte aligned. `fill` out-of-range uses `ERR_OUT_OF_RANGE` wording (Node's exact error for it was not checked against a Node binary). |

## Buffer slice and error codes (decided by the owner 2026-12-15)

Supersedes the parity rows "Errors" (no `code`) and the copying `slice`.

| Topic | Decision |
|---|---|
| `Buffer.slice` | Shares memory with the original, exactly like `subarray` (Node: `slice` is deprecated but still a view). `Uint8Array.slice` keeps copying (TypedArray/TS semantics; Node's `Buffer` overrides it). Both `subarray`s already shared. A view is a second `*Bytes` over a sub-slice of the same Go array, so the Go GC keeps the parent's bytes alive. No stdlib module relied on a copying `Buffer.slice`. |
| Error classes | `BufferRangeError extends RangeError` and `BufferTypeError extends TypeError`, both with `code: string`, in the prelude (`stdlib/error.tsv`, names in `preludeClasses`; global like `FetchError`). `name` stays `"RangeError"`/`"TypeError"` as in Node, so `instanceof RangeError` and `instanceof BufferRangeError` both hold. Natives raise them by kind name (`bufferError` in `vm/bytes.go`, as `FsError` is raised). Messages are Node's. |
| Codes | `ERR_OUT_OF_RANGE` (offsets, values, sizes, `copy`, `alloc`, `Invalid typed array length`), `ERR_BUFFER_OUT_OF_BOUNDS`, `ERR_INVALID_BUFFER_SIZE` (`swap*`), `ERR_UNKNOWN_ENCODING`, `ERR_INVALID_ARG_VALUE` (`fill`), `ERR_ENCODING_NOT_SUPPORTED` and `ERR_ENCODING_INVALID_ENCODED_DATA` (`TextDecoder`). `buf[i]` out of range stays a plain `RangeError`; `transcode` failing stays a plain `Error` (Node's has no matching class either). `ERR_INVALID_ARG_TYPE` is not needed: the checker rejects wrong argument types. |

## tsv:os and --allow-sys (decided by the owner 2026-12-15)

Node's `os` as `tsv:os` (and `node:os`), `stdlib/modules/os.tsv`, natives in `vm/os*.go`. No bytecode change. Protected by a new permission like Deno's `--allow-sys`.

| Topic | Decision |
|---|---|
| Permission | `--allow-sys` (all) or `--allow-sys=hostname,cpus,...`; manifest `tsv.permissions.sys` (`true` or a list), profiles, `tsv permissions show/describe/check` (`uses sys: Os.*`), `--allow-all` covers it; REPL, `dev`, `debug` and `test` go through the same `permFlags`. One gate, `Host.CheckSys(name)` in `vm/host.go` (next to `CheckPath`/`CheckEnv`/`CheckNet`); no other path. Denied: `PermissionDenied` naming the flag and the manifest key, like the other kinds. An unknown scope name is an error at the flag or in the manifest (`ValidateSysScopes`). |
| Scope keys | Node's function names: `cpus`, `freemem`, `getPriority`, `homedir`, `hostname`, `loadavg`, `networkInterfaces`, `release`, `setPriority`, `tmpdir`, `totalmem`, `uptime`, `userInfo`, `version`. (Deno groups some of them, e.g. `systemMemoryInfo`; Node's names were chosen as the owner asked.) |
| Free (build-time or harmless) | `EOL`, `devNull`, `platform()`, `arch()`, `type()`, `machine()`, `endianness()`, `availableParallelism()`, `constants` (signals, errno, priority, dlopen). `machine()` is derived from the build's `GOARCH`, not from `uname`. |
| Gated | Everything that reveals identity, users, network, load, memory, uptime, CPU model, kernel release/version, or paths of the user: the 14 scope keys above. `tmpdir` is gated by `sys` only: it reads `$TMPDIR`, `$TMP`, `$TEMP` (else `/tmp`) without `--allow-env`. `homedir` reads `$HOME`, else the passwd entry. |
| Shapes | `cpus(): CpuInfo[]` (`{ model, speed, times: { user, nice, sys, idle, irq } }`, ms), `loadavg(): [number, number, number]`, `networkInterfaces(): Map<string, NetworkInterfaceInfo[]>` (only interfaces that are up; `scopeid: number \| null`), `userInfo(options?): { uid, gid, username, homedir, shell: string \| null }` (`options.encoding` only `"utf8"`), `endianness(): "BE" \| "LE"`, `constants` a typed `OsConstants` (interfaces with one field per name, no index signatures). `freemem` is `MemAvailable`. |
| Priority | `getPriority(pid?)`, `setPriority(pid?, priority)` (`syscall.Getpriority`/`Setpriority`, Linux); range -20..19 and integers are checked first (`RangeError` with Node's text). A failed call throws `OsError extends Error` with `code` (errno name: `ESRCH`, `EACCES`...), message `A system error occurred: uv_os_set_priority returned EACCES (permission denied)`. |
| Other systems | Linux is the target. Elsewhere Go's stdlib answers hostname, homedir, userInfo and network interfaces; uptime, memory, load, release, version and priorities are `OsError` `ENOSYS` or empty strings, and `constants` still holds Linux's numbers. |
| Skipped | `os.constants.signals.SIGBREAK`/`SIGLOST`/`SIGINFO`, `os.setPriority` on Windows, `userInfo({ encoding: "buffer" })`, `os.EOL` of Windows (`\r\n`: the target is POSIX). |

## tsv:child_process and --allow-run (taken without consultation, following the owner's Deno choice for os)

Node's `child_process` as `tsv:child_process` (and `node:child_process`), `stdlib/modules/child_process.tsv`, natives in `vm/child.go` (`child_linux.go`/`child_other.go` for the wait status). No bytecode change. A new permission like Deno's `--allow-run`.

| Topic | Decision |
|---|---|
| Permission | `--allow-run` (all) or `--allow-run=git,ls,/usr/bin/x`; manifest `tsv.permissions.run` (`true` or a list; a scope with a slash that is not absolute is relative to the manifest), profiles, `tsv permissions show/describe/check` (`uses run: Child.spawn`), `--allow-all` covers it; REPL, `dev`, `debug` and `test` go through the same `permFlags`. One gate, `Host.CheckRun(file, cwd)` (`vm/child.go`), called by `Child.spawn` and `Child.runSync` before anything is created. Denied: `PermissionDenied`, `run access to "git" denied; run with --allow-run=git or add it to permissions.run in <manifest>`. Any non-empty scope is valid (no name list). |
| Matching rule | A scope is a bare name (the program of that name in the VM's `PATH`) or an absolute path. Bare `file`: allowed when a bare scope equals it, or when `file` searched in `PATH` is the same executable path as the scope (a scope path, or a scope name searched in `PATH`). `file` with a slash: taken relative to the `cwd` option (else the VM's cwd) and compared as a path with every scope the same way; the text alone never matches (the same `./x` is another program in another cwd). A path is canonical in its directory part only (`/bin/echo` = `/usr/bin/echo` on a merged-usr system); the program's own symlink is not followed, so busybox applets (`ls`, `rm` -> busybox) stay different names. |
| Shell | With `shell: true` or a `shell` string, and always in `exec`/`execSync`, the program started (and so checked) is the shell: `/bin/sh` or the given string. Granting the shell grants every program (Deno warns alike). Denial names `/bin/sh`. |
| Not a sandbox | A child is a normal OS process: tsv permissions do not limit it (it can read, write and use the network at will, and see the whole environment). `--allow-run` therefore escapes the sandbox; documented in `docs/stdlib/child_process.mdx` and `docs/tooling/permissions.mdx`. The default `env` of a child is the OS process environment (the program's `process.env.set` changes are not seen, as the `Env` doc already says). |
| Resolution | The VM resolves the program itself (PATH of the VM, not of the `env` option) and executes that path, so what was checked is what runs (no check/exec gap but a PATH changed between two calls). |
| Async model | `spawn` returns a `ChildProcess` (an `EventEmitter<ChildProcessEvents>`: `spawn`, `exit(code, signal)`, `close(code, signal)`, `error`). Host side: `Child.spawn` starts at once (a failed start is a value, turned into a `SpawnError` event, as in Node: `error` then `close(-errno)`), `Child.read(id, fd)`, `Child.write`, `Child.wait` are promise natives on goroutines that post completions (like `net.tsv`); a running child is pending work, so the loop stays alive and the deadlock detector does not fire. A child is never killed when the VM exits (as Node). Pipes are real `os.Pipe`s, `Process.Wait` (not `Cmd.Wait`) is used so reads are never cut short. |
| Streams | `Readable` (`stdout`, `stderr`): `data(Buffer)`, `end`, `close`, and `for await`; chunks go to the listeners as they arrive and are dropped when nobody listens (iterate or listen right after `spawn`). `Writable` (`stdin`): `write(string | Uint8Array)`, `end(data?)`, `destroy()`; an EPIPE is an `error` event only when someone listens. `stdout`/`stderr`/`stdin` are `null` unless that stream is `'pipe'`, so they must be checked (no `!`). |
| stdio | `'pipe' \| 'inherit' \| 'ignore'` for all three or an array of them. `'inherit'` of stdout/stderr is the real descriptor when the VM writes to a file/tty (the VM's buffered output is flushed first), otherwise (tests, a captured writer) the VM copies the child's bytes into its own output in order. `'inherit'` stdin is the process's stdin. Node's numbers, streams and `'ipc'` are skipped. |
| Events listeners | A listener declares all the parameters of its event (`(code, signal) => ...`): the generic emitter has no fewer-parameters rule (as for every `EventEmitter<E>`). |
| exec / execFile | Node's positional forms with the optional `options` and callback in any of Node's places (`exec(cmd, cb)`, `exec(cmd, options, cb)`, `execFile(file, args, options, cb)`); the callback is `(error: ExecError \| null, stdout: string, stderr: string)` (always utf8: `encoding` is not an option). Unannotated arrow parameters get their types from the one function type of the union (a small compiler rule, `soleFunc` in `compiler/check.go`). `ExecError`: `code` (exit code, or the string `ENOENT`/`ERR_CHILD_PROCESS_STDIO_MAXBUFFER`), `status`, `killed`, `signal`, `cmd`, `stdout`, `stderr`, `errno`, `syscall`, `path`, `spawnargs`; message `Command failed: <cmd>\n<stderr>`. `maxBuffer` (default 1 MiB, per stream): the output is cut at the limit, the child is killed with `killSignal`, code `ERR_CHILD_PROCESS_STDIO_MAXBUFFER`. A denied permission throws from `exec()` itself, not through the callback. |
| Promises | No promisified names in the module (Node's `child_process` has none): `promisify(exec)` from `tsv:util` gives `{ stdout, stderr }` (see "tsv:util promisify"). |
| Sync | `spawnSync` -> `{ pid, status, signal, stdout: Buffer, stderr: Buffer, error: SpawnError \| null }` (stdout/stderr are empty Buffers for a stream that is not piped; Node's `output` array and `encoding` are skipped). `execSync`/`execFileSync` return stdout as a `Buffer` (Node's default; `.toString()`), and throw an `ExecError` (status, stderr...) on a non-zero exit, a signal, a timeout or a failed start. Their stderr is captured and also echoed to the program's stderr unless `stdio` says otherwise (Node prints it too). `timeout` -> error `ETIMEDOUT` and the kill signal; `maxBuffer` -> `ENOBUFS`. They block the VM thread (like `readFileSync`): no fiber runs meanwhile. |
| Errors | `SpawnError extends Error` (`name` `"SpawnError"`; `code`, `errno` (negative, as Node), `syscall` `"spawn <file>"`/`"spawnSync <file>"`, `path`, `spawnargs`, message `spawn <file> ENOENT`), built in the TSX-VM (a native error cannot carry those fields). An unknown signal name is a `TypeError`. |
| kill | `kill(signal?)` with a Linux signal name or number (default the `killSignal` option, `SIGTERM`); returns `false` for a process that is gone, sets `killed` when delivered. `timeout` (spawn/exec) arms a timer on the VM clock that calls `kill()`; with a virtual clock (tests) it does not fire while the child is the only pending work, so tests use the sync forms for timeouts. |
| Skipped | `fork` (`cluster.fork` exists instead, see "tsv:cluster"; `child_process.fork` stays skipped), `detached`, `uid`/`gid`, `argv0`, `windowsHide`, `ref`/`unref`, `ipc`, `signal` (AbortSignal), `encoding`, `stdout.setEncoding`/`pause`/`resume`, `stdio` numbers and streams, `child.stdio`, `child.send`/`disconnect`, `spawnSync` `output`. |

## tsv:cluster (decided by the owner 2026-12-16)

Node's `cluster` as `tsv:cluster` (and `node:cluster`), `stdlib/modules/cluster.tsv`, natives in `vm/cluster.go` (`cluster_linux.go`/`cluster_other.go` for SO_REUSEPORT), hidden command `tsv __cluster-worker` in `cli/main.go`. No bytecode change.

| Topic | Decision |
|---|---|
| Permission | `cluster.fork()` needs none (not `--allow-run`): it can only start the program already running. The worker has EXACTLY the primary's effective `Permissions` (incl. `DenyWrite`, manifest path, cwd, `--env-file` defaults, memory limit), never more; a worker cannot fork (so a nested chain cannot grow either). |
| How image and permissions reach the worker | The primary runs `/proc/self/exe` on Linux (the same inode; `os.Executable()` elsewhere) with argv `[exe, "__cluster-worker"]` (no PATH lookup, nothing from the program in argv) and two private pipes as fd 3 (primary to worker) and fd 4. The first frame (kind `B`) is a JSON bootstrap: id, the primary's in-memory image (`Program.Marshal`, cached at the first fork, so source edits between forks change nothing), the `Permissions` struct, args, cwd. The worker `Unmarshal`s and always `Verify`s the image, builds its Host and runs. Started by hand with no fd 3 it fails with an error and runs nothing. |
| fork(env) | A `Map<string,string>` that is NEVER put in the worker's OS environment (security review 2026-12-16: PATH, LOCALDOMAIN/HOSTALIASES, SSL_CERT_*, ZONEINFO, GODEBUG... would redirect `--allow-run` lookups or `--allow-net` host scopes). It travels in the bootstrap (`EnvExtra`) and is an overlay seen only by the program: `process.env.get/has/keys` (still behind `--allow-env`) and the default env of `child_process` children (Node: the worker's `process.env` includes it). `CheckRun`/`command` look programs up in the VM process's own PATH, never the overlay. The `LD_*`/`DYLD_*`/`TSV_*`/`GODEBUG` denylist is dropped: it protected the OS environment, which is no longer reachable, and children already get program-chosen env through spawn's `env` option. Entries must be `NAME=value` without NUL. |
| Connections | The kernel distributes: every listener (`serve`, `http.listen`, `net.listen`, and HTTP/3's UDP socket) sets `SO_REUSEPORT` only in a worker and in a primary that has called `fork` (set at the first fork); importing `tsv:cluster` alone keeps ports exclusive. A primary must fork BEFORE listening: a socket bound earlier has no `SO_REUSEPORT` and the workers get `EADDRINUSE` (documented, tested both orders). A QUIC connection that migrates address may reach another worker and be dropped. `schedulingPolicy` is informational (`SCHED_NONE`); `SCHED_RR` is accepted and does nothing (documented). Linux only: elsewhere fork works and sharing a port may fail. A same-user process can also bind a port with SO_REUSEPORT (documented). |
| IPC | Newline-delimited frames, `<kind byte><payload>\n` (payloads are JSON or plain words, so they hold no raw newline; max 256 MiB). Kinds: `B` bootstrap, `m` message, `d` disconnect, `o` online, `l` listening (`host\tport\ttype`). One writer goroutine per channel (the VM never blocks on a pipe); its queue is capped at 64 MiB (`send` returns `false` past it; a bootstrap that does not fit makes `fork` throw a clear `Error`). Live workers are capped at `max(4*CPUs, 64)` (`fork` throws; an exited worker frees its slot). fd 3 and 4 are close-on-exec in the worker (grandchildren cannot forge frames or hold the channel open). `settings.args` replace the arguments after the program, keeping `argv[0]`. `stopCluster` waits for all channels under one 2 s deadline; `Cluster.recv` is a promise native, so an open channel is pending work (the loop stays alive, no false deadlock). |
| Messages | JSON. `send<T>(message: T)` is `JSON.stringify`; listeners receive `JsonValue` (no `any`); `messageAs<T>(m)` converts with `JSON.parse<T>`. Node's `process.send` and `process.on("message")` are not provided (the worker uses `cluster.worker.send/on`), to keep `process.tsv` independent of cluster. |
| Lifecycle | `online` is sent before the program runs; `listening` is sent by the host when a listener is created in a worker. A worker whose channel ends without a graceful disconnect (the primary died) emits `disconnect` and exits with 0, as Node does. `worker.disconnect()` (either side): the worker closes its servers and TCP listeners (in-flight requests finish), closes the channel, and ends when nothing else keeps it alive. `exit(code, signal)`: `code` is `number \| null`, `signal` `string \| null` (as the `child_process` `exit`). `worker.kill(signal?)` sets `exitedAfterDisconnect` and signals at once (Node first disconnects). A worker exiting never affects the others. |
| Settings | `args` (the workers' `process.argv` after the program) and `silent` (discards output). `exec`, `execArgv`, `serialization` are not part of the type: a worker always runs this program (running another file would need the compiler in the worker). Stdout/stderr of a worker are the primary's own streams (or forwarded through the VM when it is not a file). |
| Skipped | `worker.process` is only `{ pid }` (no stdout/stderr streams, no ChildProcess), the worker `error` event and `send` callbacks, sending handles, `process.send`/`on("message")`, `child_process.fork`, auto-registration of messages that arrive before a listener exists (register listeners at the top level), `cluster.workers` is a `Map` (no index signatures). |

## tsv:util promisify (taken without consultation)

`tsv:util` and `node:util`, `stdlib/modules/util.tsv`, type hooks in `compiler/check_util.go`. No natives, no bytecode change. Only `promisify`; the rest of Node's `util` (`inspect`, `format`, `types`, `TextEncoder`...) is not part of it.

| Topic | Decision |
|---|---|
| Typing | Node's overloads need variadic tuples, which TSX-VM does not have, so the checker does it, like `$params` for routes. `promisify<F extends $cb>(f: F): $Promisified<F>`. `$cb` (a library pseudo-bound, like `$prom`) accepts a function whose last parameter is a non-null callback type `(err: E \| null, ...values) => void` (E an Error type, result void, no rest). `$Promisified<F>` is `(the other parameters) => Promise<R>`, R the type of the callback's first value, `Promise<void>` when the callback takes only the error. Any other shape is an error at the `promisify(...)` call: `type T does not satisfy the constraint a function whose last parameter is a callback (err: Error \| null, value) => void of type parameter "F" in function "promisify"`. |
| Runtime | `promisify` calls the library-only `promisifyOf<F>(f)`, which the checker expands from F's types to the arrow `(a0, ..., an) => promisifyValue<R>(done => f(a0, ..., an, (e, v, ...) => done(e, v)))` (`promisifyVoid` for the error-only callback). `promisifyValue/Void` (TSX-VM) wrap a `new Promise`: a callback called synchronously works, and only the first call counts (Node ignores later ones too); a throw in `f` rejects (the executor catches it). The rejection value is the callback's `Error`. |
| More than one value | Node resolves with the first value unless `util.promisify.custom` exists. Same here: the extra values are dropped. |
| `util.promisify.custom` | TSX-VM has no symbols. Convention, precedent `readFileSync$text`: when `promisify(X)` is called with a name `X` of a top-level function whose module also declares `X$promisified` (exported or not), the call is that function (typed by its own signature, checked by `customPromisify`). It is found by the declaring module, so it works through import aliases. Only a plain function name counts (not a method, not a local variable). `child_process`: `exec$promisified(command, ...options: ExecOptions[])` and `execFile$promisified(file, args: string[], ...options: ExecFileOptions[])` give `Promise<ExecResult>` = `{ stdout: string, stderr: string }`, rejecting with the `ExecError` (which has `stdout` and `stderr`, as in Node). A function type has no optional parameters, so the options are a rest of at most one (`run(cmd)` or `run(cmd, { cwd })`; two throw `RangeError`) and `execFile`'s `args` is required (`[]`). Node's `.child` property of the promise is not provided. |
| Methods and generics | A method used as a value is already bound (`promisify(obj.method)` works). A generic function cannot be used as a value in TSX-VM, so `promisify(id)` for `id<T>` is the existing error `generic function "id" cannot be used as a value; call it, e.g. 'id<number>(...)'`; write an arrow with the type spelled out. |
| Skipped | `util.callbackify` (the inverse needs a second type hook for appending a callback; add when needed), `promisify(setTimeout)` (in Node it is `timers/promises`; `setTimeout` is a global here), `promisify.custom` itself, other `fs` callback forms (the `fs` module has no callback API; `fs/promises` exists). |

## Security P3: integers and resource limits (2026-12-16)

Fixes of the audit of integer overflow/truncation and resource limits. No bytecode change. Each fix has a regression test (`vm/security_p3_src_test.go`, `vm/security_p3_internal_test.go`, `vm/sqlite/sqlite_test.go`). Items marked **(user-visible)** change a default or an error.

| Topic | Decision |
|---|---|
| Host panics | `safeExec` turns every panic other than `kindMismatch` (a `TypeError` trap) into an `InternalError` (stack trace, exit 1), not only `runtime.Error`; the debugger's goroutine does the same (`runGuarded`). A stdlib `panic("...")` can no longer kill the host. `Unmarshal`, `UnmarshalLibrary`, `vm.New`, `Program.Link` and `tsv disasm` recover to an error. |
| `repeat` | `""` or a count of 0 gives `""`; the count is compared with `maxStringUnits` before any `int()` conversion. **(user-visible)** `NaN` is 0 as in JS; negative and Infinity are `RangeError`. |
| Strings | `CONCAT_STR` (and so template literals) refuses a result over `maxStringUnits` (bytes of UTF-8, stricter than UTF-16 units) with `RangeError: invalid string length`. |
| `maxBuffer` (child_process) | **(user-visible)** negative or `NaN` throws `RangeError` (`ERR_OUT_OF_RANGE`, as Node); `Infinity` or over 2^53-1 means no limit. `limitWriter` clamps `room >= 0`. `clampInt` (NaN is 0, +-2^53) converts program numbers to int in `vm/child.go`. The other `int(asNum())` in `os`, `cluster` and `db` only index handle tables (a bad id finds no handle) or go to syscalls that take any int. |
| Timers | `msDuration` caps a duration at 2^31-1 ms before it becomes a `time.Duration` (a `1e300` ms wait spun at 100% CPU, a `1e300` ms `timeout` fired at once). **(user-visible)** as in Node, `setTimeout`/`setInterval` with NaN, under 1 or over 2^31-1 ms wait 1 ms (before: over 2^31-1 waited that long, now 1 ms); Node's `TimeoutOverflowWarning` is not printed. |
| Date | `dateMake` truncates the fields to integers and checks the sum in floats before any `int()`: far out-of-range fields give `NaN` (MakeDay/MakeTime/TimeClip), no longer wrap or saturate. |
| `.tsvl` and the linker | `UnmarshalLibrary` refuses globals without declared types and a type whose file index is past the file table (`validateType`, so every `.tsvc` too). `Link` recovers to an error. `describeVT` has a 2000-node budget (7 chained 255-parameter closures were 1.8 GB). |
| itables | Resolved lazily per (shape, view) on first use (`itableFor`), no longer shapes x views at `vm.New` (8000 x 8000 was 2.1 GB, outside `--max-memory`). |
| Verifier | Each function has a work budget (100M state slots copied or compared) and a kept-state budget (32M slots) in `fverify.charge`; past it the image is rejected as "too costly to verify", like the 20M overlap budget. A handler is merged only when the locals changed since its last merge. The superclass cycle check is linear (`validateSupers`; it ran per type, quadratic on a long chain, twice). |
| SQLite | A string or blob parameter over 1e9 bytes is `SQLITE_TOOBIG` (the length was converted to a C int, negative at 2^31); `maxBytes` of a `Uint8Array` is `1<<31 - 1`. `SQLITE_LIMIT_LENGTH` is 1e9. The size of each cell is asked with `sqlite3_column_bytes` before copying and checked against the budget left, so a huge cell stops the read before the copy; a NULL from `column_text`/`column_blob` is `SQLITE_NOMEM`. With `--max-memory`, `sqlite3_hard_heap_limit64` is set to the limit (process-wide, only lowers; skipped on SQLite < 3.31). `maxResultSize`: **(user-visible)** `NaN` or negative is a `TdbcError`; 0 or a fraction under 1 is the default (it was "no bound" through `int(NaN)`/`int(0.5)`). |
| `statementTimeout` | **(user-visible, new)** `TDBC.connect(dsn, { statementTimeout: ms })`: a per-statement timer calls `sqlite3_interrupt` (not `sqlite3_progress_handler`: the interrupt flag is checked by the VDBE loop at the same points, and there is no C callback into Go); the statement fails with `TDBC_TIMEOUT` and the connection stays usable (a generation counter keeps a late timer from hitting the next statement). Default: none (a default would break legitimate long queries and migrations; the caller decides). The end of the program still interrupts a running statement (`stopDB`). `NaN`/negative is a `TdbcError`. |
| Natives vs `--max-memory` | `JSON.parse` charges 160 bytes per node while scanning (checked every 1024 nodes), `split`, `for...of` over a string (`String.codePoints`) and `Uint8Array.values()` call `fitsErr` with the predicted size before building. |
| Bigint parsing | **(user-visible)** `BigInt(string)` and bigint constants of a `.tsvc` over 2^24 bits, or over 200 000 digits in a radix that is not a power of two (Go's conversion is quadratic: 1e6 digits took 4.2 s), are `RangeError: Maximum BigInt size exceeded` (a load error for a constant); leading zeros do not count. `parseInt` and `Number("0x...")` accumulate as a float: a run whose value is past the float range is `Infinity` without building an integer. `Unmarshal` checks a bigint constant's form and size and no longer converts it (the machine converts once). |
| Debug info | `Program.fileName(i)` is `""` for a file index with no table entry (the debugger, `disasm`). |
| Skipped | `tsv.package.json`-level knob for the SQLite statement timeout default; Node's `TimeoutOverflowWarning`; a native SQLite progress handler. |

## Security P3: HTTP and remote surface (2026-12-16)

Audit of the remote attack surface. `vm/http*.go`, `stdlib/modules/http*.tsv`, `debugger/`. No bytecode change; `Http.serve` takes one more argument (`maxConnections`), so `vm/native_sigs.go` was regenerated.

| Topic | Decision |
|---|---|
| h2c (P1) | `x/net/http2/h2c.NewHandler` read the body of an `Upgrade: h2c` request whole (`io.ReadAll`) before our handler, bypassing `maxBodySize` and `bodyTimeout`. Dropped. `h2c: true` now sets `http.Server.Protocols` (HTTP/1 + unencrypted HTTP/2): prior-knowledge h2c only. **User-visible:** `Upgrade: h2c` is not supported; such a request is plain HTTP/1.1 with every limit. `golang.org/x/net` stays in `go.mod` (the tests use its HTTP/2 client; quic-go needs it). |
| Static FIFO | `openUnder` does `Lstat` first and refuses anything that is not a regular file or directory, then opens with `O_RDONLY\|O_NONBLOCK\|O_NOFOLLOW` (unix; plain `O_RDONLY` elsewhere). A FIFO is a 404 and never blocks the VM thread. |
| Absolute-form target | `req.url` is always transport scheme (TLS or not) + `r.Host` + `RequestURI()`. A client can no longer pick `https:` (HSTS, secure cookies, `ctx.url.protocol`) or userinfo. The host of an absolute-form target is still the request's host, as before. |
| `%2F` in routes | `:param` keeps Express semantics (`%2F` decodes to `/` in the value; documented). A `*catch-all` answers 400 when any captured segment decodes to `.` or `..` or holds `/`, `\` or NUL. (A whole `%2e%2e` segment is already collapsed by the URL parser.) |
| Shutdown | `Http.shutdown` waits for requests in flight for `min(idleTimeout, 10 s)`, then `Server.Close`; `closeH3` has the same deadline. Not configurable. |
| HTTP/3 timeouts | quic-go's `ReadHeaderTimeout` = `headersTimeout`, `IdleTimeout` = `idleTimeout`. The body timeout already worked through `ResponseController.SetReadDeadline` (tested). |
| `maxConnections` | New serve option. **Default 10000 (user-visible default change)**; `Infinity` lifts it. TCP: `Accept` is held while that many connections are open (the excess waits in the kernel queue). HTTP/3: caps requests in flight, extra get 503 (quic-go has no connection cap). |
| Bad JSON | A `NetError` with code `EBADJSON` (thrown by `Request.json` on a `SyntaxError`/`TypeError` from the parse; fetch's `Response.json` is unchanged) that reaches the router's default error handler or `serve`'s dispatch answers `400 Bad Request` with a one-line log (no stack). A custom `onError` still sees the error first. |
| Debugger | Before and after authentication, a DAP header line is at most 1 KiB and a message has at most 32 header lines; violating closes the connection. |
| `msDur` | Timeouts are clamped to `1<<62` ns (the product wrapped to a negative or tiny `Duration` for `1e300`). |

## Intl (decided by the owner 2026-12-16)

`Intl` (ECMA-402) as a global namespace, `stdlib/modules/intl.tsv` + `vm/intl/` + `vm/intl.go`. No bytecode change. Full notes in `spec/intl.md`.

| Topic | Decision |
|---|---|
| Locale data | Embedded CLDR data for en (en-US, en-GB), pt (pt-BR, pt-PT), es, fr, de, it, ja, zh (zh-Hans) and ru; any other locale resolves to the default locale (LC_ALL, LC_MESSAGES, LANG) if supported, else `en-US` (Node's small-icu behaviour: `new Intl.NumberFormat("xx").resolvedOptions().locale` is `en-US`; `fr-CA`, `en-IN`, `es-MX`... resolve to the bare language). The data is generated from the CLDR 48 data of a full-ICU Node (`vm/intl/gen/gen.js`, `go generate ./vm/intl`; it needs Node only to regenerate, never to build) and stored gzipped (`data.json.gz`, ~115 KB) with the patterns, symbols and names; the Go code only interprets them. |
| x/text | `golang.org/x/text` is a direct dependency (it already was indirect): `collate` (Collator), `unicode/norm` (`String.prototype.normalize`), `feature/plural` (rules; plus the "many" of whole millions CLDR added for es, fr, it, pt), `language` (tags, matching, likely subtags), `cases` (`toLocaleUpperCase`/`toLocaleLowerCase`). `language/display` is **not** used: it is 0.5 MB, so the display names come from the generated data instead. No other new dependency. |
| What stays in the language | The classes, option interfaces and the extension methods are written in TSX-VM (`intl.tsv`); the host only holds data and algorithms (number rounding and layout, pattern formatting, collation, segmentation). Options are validated by the host and kept as one resolved `spec` string the class hands back on each call, so natives are stateless and the decoded formatter is cached by the spec (256 entries). |
| Global and typing | `Intl` is a namespace of the implicit module (`Intl.NumberFormat`, `Intl.DateTimeFormatOptions`...), like `ns.X` of `import * as ns`. The option bags are interfaces whose optional fields are literal unions, so a bad literal is a compile error; a non-literal still fails at run time with Node's message. `toLocaleString`, `toLocaleDateString`, `toLocaleTimeString`, `localeCompare`, `toLocaleUpperCase` and `toLocaleLowerCase` are `extension` methods of number, bigint, Date and string that every program sees as soon as it writes the name. `normalize` is a plain string native (`String.normalize`). `Array.prototype.toLocaleString` came later (see "Intl follow-ups"). |
| Default locale and time zone | Read from the environment with **no `--allow-env`**, the way Deno does for Intl: LC_ALL, LC_MESSAGES, LANG (`pt_BR.UTF-8` is `pt-BR`; `C`, `POSIX` or unset is `en-US`) and TZ (else the zone `/etc/localtime` links to, else `UTC`). They are formatting defaults of the host, not secrets; `process.env` still needs the permission. The program reads them through `Host.lookupEnv`, so tests inject them. |
| IANA time zones | `time.LoadLocation` over the host's tzdata (public, read-only, no permission: the program names a zone, never a path, and a name with `\`, `.` or a leading `/` is refused). The Go tzdata copy is **not** embedded (it is 450 KB); build with `-tags timetzdata` for hosts with no zoneinfo. Fixed offsets (`+05:30`) and `UTC`/`Etc/UTC`/`GMT` (resolved as `UTC`) are always available. |
| Narrow no-break space | Node's V8 prints the U+202F ICU 72 put before AM/PM as a plain space in `format()`; the engine does the same (the data has U+0020), so `"3:30 PM"` is the answer in every locale. |
| Not supported (recorded) | Calendars other than gregory and numbering systems other than latn (the `-u-ca`/`-u-nu` keywords are ignored), `roundingIncrement` other than 1 and `roundingPriority` (accepted, ignored), number `formatRange`, `formatRangeToParts`, `hourCycle` h24 patterns beyond swapping the letter, compound units outside a fixed list (`kilometer-per-hour`, `mile-per-hour`, `meter-per-second`, `liter-per-kilometer`, `mile-per-gallon`, byte-per-second units), `Intl.DisplayNames` of `calendar` and `dateTimeField`, `DurationFormat`, `Intl.supportedValuesOf("timeZone")` is the list Node 24 gives (Go may lack some). |
| Simplified | `formatRange` joins the two dates with the locale's range separator and does not collapse shared fields ("Dec 16 - 18, 2026"). `Intl.Segmenter` implements UAX #29 graphemes (Hangul, emoji ZWJ, regional indicators, marks), a simplified word rule (letters, digits, mid-letter and mid-number punctuation; each Han or Hiragana character stands alone, ICU uses a dictionary) and a simplified sentence rule (terminators, closers, spaces, no abbreviation list). `sensitivity: "case"` compares the shape of the case after a base comparison (the collation tables have no case level). A `Collator` is also built for any language x/text has a tailoring for (sv, pl, ...), whose `resolvedOptions().locale` is the requested tag. `DisplayNames` has the names Node (CLDR 48) gives for regions, languages, scripts and 43 currencies in the eleven locales; any other code answers with the code itself (or `null` with `fallback: "none"`). |
| Tests | `vm/intl/intl_test.go` replays 18000 calls recorded from Node (ICU 78, CLDR 48) over the eleven locales (`testdata/cases.json.gz`, regenerated with `node vm/intl/gen/cases.js`); `examples/intl.test.tsv` checks each API through the language with recorded outputs and the Node error messages; `examples/intl.tsv` runs in `TestEveryExampleRuns`. |

## Promise catch and reject typed like TS (decided by the owner 2026-12-16)

Replaces the stage 12 rows that said `catch` must return `T` (to keep a `Promise<T>`) and that `reject` is always `Promise<never>`.

| Topic | Decision |
|-------|----------|
| `p.catch(f)` | `Promise<T \| R>` as in TS, `R` being the result of `f` (a `Promise<R>` is awaited). The old error "the callback of 'catch' must return T..." is gone. |
| `void` callback | `void` cannot be a union member, so it maps to `null`, as in `Promise.all` of void: `Promise<T \| null>`. At runtime `f` returning nothing yields `null`, so values match the static union; the result must be narrowed before use as a `T`. `Promise<void>.catch(f)` with a void `f` stays `Promise<void>`. |
| `Promise.reject<T>(e)` | Honours the type argument: `Promise<T>`; `void` is an error. Without it, `Promise<never>` (as TS). |
| `then(f, g)` | Not supported (one callback, stage 12 row stands); use `catch`. |
| `finally` | Unchanged, `Promise<T>`. |

## Stage 42: inference that was missing (taken without consultation)

No bytecode change. Proposal: `docs/superpowers/specs/2026-12-16-roadmap-40-49-proposta.md`, "Stage 40".

| Topic | Decision |
|---|---|
| Async arrow | `f<R>(fn: (...) => Promise<R>)` infers `R` from an `async` arrow, as it already did from a sync one. An arrow with no value is `Promise<void>` and binds `R = void`; before, `void` never bound, so `taskGroup`/`transaction` had to take `Promise<void>`. |
| `void` as inferred type argument | Only inference may bind `R = void` (a written `<void>` is still the error "'void' cannot be a type argument"). So a generic function written in user code with `return await fn()` cannot be instantiated with `R = void` (`returns void and cannot return a value`), as before for `R` unbound: the standard library alone may return a void value from such a function (`FuncDecl.VoidReturn`, set for std generic functions and methods). It writes `const p = fn(); await p; ...; return await p` so no local holds the value. |
| `transaction` | `transaction<R>(fn): Promise<R>` returns the callback's value; `transactionOf<R>` stays as an alias. `runTransaction` no longer takes an explicit `<R>`. |
| `taskGroup` | Made `taskGroup<R>(body, signal?): Promise<R>` (it was trivial with the same trick). Stage 44 (`withTimeout`, `g.async`, supervision) builds on it. |
| Array context | A call to a generic function with a type parameter that no parameter mentions (`after(5)`) takes it from the expected type of its result (`unifyExpected`, only parameters nothing else bound). In an array literal such calls are checked last: the expected element type if there is one, otherwise the join of the other elements (`select([ch.recv(), after(5)])`). All such calls and no other element still error `cannot infer type argument`. |
| Generic extensions | `extension<T> Target { methods }`: the parser rewrites each method to `function ext$Target$m<T>(this$: Target, ...)` (tokens re-parsed, so it is monomorphized like a generic function); `genericExtFor` finds the extension whose target matches the receiver. A concrete extension wins. Methods cannot have their own type parameters; `Iterable<T>` matches structurally (a class or object with `iterator()`); arrays are not assignable to `Iterable<T>` in this language, so use `T[]`. Generic traits and defaults in generic classes stay out. |

## Stage 43: `using` and `await using`

No bytecode change. Proposal: `docs/superpowers/specs/2026-12-16-roadmap-40-49-proposta.md`, "Stage 41".

| Topic | Decision |
|---|---|
| Syntax | `using x = e` / `await using x = e` (optional `: T`), contextual (`const using = 1` stays valid), only directly in a block (error at top level of a file or as an unbraced `if`/`for` body). Parser rewrite to `try`/`catch`/`finally` like `defer` (`compiler/parser_using.go`). |
| Protocol | No Symbol: `dispose(): void`, `asyncDispose(): Promise<void>`, structural like `iterator()`. `Disposable`, `AsyncDisposable`, `DisposableStack`, `AsyncDisposableStack` exported from `tsv:flow` and globals. This revises the stage 21 note that refused `await using`. |
| Errors | Compile errors, with position of the initializer: `using` on a type without `dispose()`; `using` on a type with only `asyncDispose()` (says to write `await using`); `await using` outside async code (top level of a module is allowed). |
| `await using` on sync | Allowed as in TC39: calls `dispose()` without awaiting. If both exist, `asyncDispose` wins. |
| SuppressedError (owner, 2026-12-17) | Exactly TC39: `new SuppressedError(error, suppressed, message)`; `error` is the error from dispose, `suppressed` the one being propagated; disposers chain (the outer one wraps the inner `SuppressedError`). If the block ended normally, the dispose error propagates alone. Fields are `Error` (not `any`). Class in `stdlib/error.tsv`, part of the Error prelude. |
| Stacks | `DisposableStack`/`AsyncDisposableStack`: `use`, `adopt`, `defer`, `move`, `dispose()`/`asyncDispose()`, `disposed`. An error in one disposer does not stop the others; they chain as SuppressedError. `AsyncDisposableStack.useSync` takes a sync resource. Both are themselves Disposable. |
| Adoption | `asyncDispose()` (alias of `close()`) on TDBC `Connection` and `Statement` and on the `serve` `Server`; `dispose()` on `net` `Socket`/`Listener` and `Channel`. There is no `fs/promises` FileHandle, so nothing there. Driver interfaces are untouched. |
| Limits | `stack.use(null)` with a bare `null` literal does not infer `T` (pass a `D \| null` value); a `using` whose type is a union of two different disposable classes is not accepted (needs one type with the method); the hidden names are `$uerrN`, `$ueN`, `$udN`. |

## Stage 44: structured concurrency

No bytecode change. Proposal: `docs/superpowers/specs/2026-12-16-roadmap-40-49-proposta.md`, "Stage 42". Everything is in `stdlib/modules/flow.tsv`.

| Topic | Decision |
|---|---|
| Awaiting a task (owner, 2026-12-17) | `await task.promise`. `Task<T>` is not awaitable itself: the checker has no awaitable protocol. |
| Cancelled task | `task.cancel(reason?)` rejects `task.promise` immediately with the reason (default `AbortError`), like AbortSignal-based APIs. The function behind it is only asked to stop; the group waits for it. A cancelled task never fails the group. `done` is true once the promise settled (cancel included). |
| Unhandled | `task.promise` is created already handled (`.catch`), so a task nobody awaits does not raise an unhandled rejection; its failure is the group's. |
| `withTimeout` | Own timer (cleared on return, so it does not keep the program alive), aborts with a `TimeoutError` ("timed out after N ms"); the body is wrapped in `abortable`, so a body that ignores the signal is given up on at `ms` (the work itself is not stopped). `withTimeoutOrNull` compares by identity with its own error, so a `TimeoutError` thrown by the body is rethrown. |
| `supervisedGroup` | `g.errors()` = child failures minus echoes of the group's own cancellation. In a plain group `errors()` holds the first failure. |
| Handle | `taskGroupHandle(signal?)` returns the `TaskGroup` itself (it has `asyncDispose()`), not a second type. |
| Parser | `async<T>(...)` as a method name: `async` followed by `<` is no longer taken as a modifier (an async generic method is `async name<T>()`). |
| Deadlock | The promise a group waits on is labeled `taskGroup (waiting for N children)`; the report prints the label and the fiber's stack. No VM change. |
| Limits | A task of type `Task<void>` needs an explicit `Promise<void>` arrow (inference binds `R = void` only through the std rule). `withTimeoutOrNull` with a `void` body is not expressible (`void` cannot be in a union). |

## Stage 45: channels in the CSP style

No bytecode change. Proposal: `docs/superpowers/specs/2026-12-16-roadmap-40-49-proposta.md`, "Stage 43". Everything is in `stdlib/modules/flow.tsv`; the only compiler edit is the list of global names in `compiler/parser_module.go`.

| Topic | Decision |
|---|---|
| `Channel.bounded<T>(n)` | **Not possible as written**: a generic class cannot have `static` members (stage 11b). Taken without consultation: global functions `boundedChannel<T>(n)`, `unboundedChannel<T>()`, `rendezvousChannel<T>()`. Open question for the owner: allow `static` factories on generic classes (`Channel.bounded<T>`), which needs checker work. Resolved in stage 47: `Channel.bounded/unbounded/rendezvous<T>` exist; the global functions stay as aliases. |
| Direction | `ChannelReader<T>`/`ChannelWriter<T>` are `final` wrapper classes over the channel (one allocation per `ch.reader`/`ch.writer`): `reader.close()` is a compile error. `Channel<T>` itself is not assignable to them; use `ch.reader`/`ch.writer`. |
| `produce` | Method of `TaskGroup` (`g.produce`, also `fanOut`, `fanIn`), because fiber context exposes no current group and a hidden global would be unsound. `fn` takes only the writer. |
| Errors | `Channel.closeWith(e)` (public: the group needs it); the reader rejects after draining the buffer. |
| `receiveResult` | `IteratorResult<T, null>` as proposed; the null-end `receive()` is unchanged. |
| Globals | `ChannelReader`, `ChannelWriter` and the three constructors are global with `Channel`. `Mutex`, `MutexGuard`, `Semaphore` are imports from `tsv:flow` only (common user names, same reason as `Task`). |
| Limits | `fanOut`/`fanIn` have no `.seq()` (stage 47). Unbounded channels never apply backpressure. A Mutex is not reentrant. |

## Stage 46: `record`

No bytecode change. Proposal: `docs/superpowers/specs/2026-12-16-roadmap-40-49-proposta.md`, "Stage 44" (the stage numbers moved by two). Spec: `spec/types.md` section 25.

| Topic | Decision |
|---|---|
| `Map`/`Set` (owner, 2026-12-17) | A record key compares by value with the record's `equals`/`hashCode`, resolved when `Map<K, V>` is instantiated (`$keyEq<K>`, `$keyHash<K>` in `collections.tsv`); other key types compile to the same natives as before. Nested records hash recursively. `K | null` with a record works; arrays and tuples stay by identity. |
| Construction (owner, 2026-12-17) | Only `new Point(1, 2)`. `Point(1, 2)` is `record "Point" is created with 'new': write 'new Point(...)'`. |
| Stage 38 | `record` replaces the data part of the Lombok-style stage (`@Value`/`@Data`/`@EqualsAndHashCode`); stage 38 keeps `@Builder`, `@Slf4j` and the rest (`docs/roadmap.mdx`, `AGENTS.md`). |
| Syntax | `record Name[<T>](field: Type, ...) [implements ...] [{ methods }]`, top level, `export` allowed; contextual keyword (`record Ident` followed by `(` or `<`). The body holds methods only; no constructor, no `copy`; no `?` or default on a field; `equals`, `hashCode`, `toString`, `copy`, `constructor` are not field names. |
| Implementation | The parser writes the class as tokens (no new AST); `ClassDecl.Record` is the only trace. Everything else is the ordinary class machinery. |
| `equals` | Record field: its `equals`; array field: element by element (any depth, elements by the same rules); `R \| null`/`T[] \| null`: null-safe; `string`/`boolean`/`bigint`: `===`; every other type: SameValueZero as `Map` keys (so `NaN` equals `NaN`; objects, interfaces, tuples and maps by identity). |
| `hashCode` | Non-negative integer below 2^31, consistent with `equals`; the array hash folds the elements. A body method named `equals`/`hashCode`/`toString` replaces the generated one (the author keeps them coherent). |
| `copy` | Every parameter defaults to the receiver's field, filled at the call site, so it works for nullable fields (`copy(email: null)`). This is the only default that is not a literal; the general rule (L4) is unchanged. A receiver that is not a name or a field chain is evaluated once into a hidden variable. |
| Immutability | Shallow: `readonly` fields; a `T[]` field is typed `readonly T[]`. |
| `toString` | The host's inspect text (`Record.text` native = `console.log`): `Point { x: 1, y: 2 }`, strings quoted. `console.log` never called a user `toString`, and still does not. |
| JSON, TDBC | `JSON.parse<R>` and `query<R>` accept a record. The VM builds it by shape, field by field (not through the constructor, which only assigns). A record cannot be a column. Classes stay refused. |
| Libraries | `.tsvl` carries a non-generic record as `declare record` (generated members are not written). |
| Limits | `record` inside a function is a parse error; two records with the same fields are different types (classes are nominal). |

## Stage 47: `Seq<T>` and `AsyncSeq<T>`

Decided by the owner 2026-12-17 (the LINQ question was asked twice; the second answer wins).

| Topic | Decision |
|---|---|
| Names | JS names are primary (`map`, `filter`, `flatMap`, `reduce`, `some`, `every`, `find`, `forEach`, `includes`, `join(sep)`). **LINQ aliases** are thin methods over them: `where`, `select`, `selectMany`, `aggregate`, `any`, `all`. LINQ-only concepts keep their names (`orderBy`, `groupBy`, `distinct`, `take`, `skip`, `zip`...). The relational join is `innerJoin`/`groupJoin`, because `join(sep)` is the JS one |
| Static in generic classes | allowed for methods (owner); see the stage 11b note. Enables `Seq.from`, `Seq.of`, `Seq.range` and `Channel.bounded<T>` |
| Entries | `new Seq<T>(iterable?)` (empty without argument), `Seq.from(iterable)`, `Seq.of(...)`, `Seq.fromArray`, `Seq.range`, `Seq.repeat`, `Seq.generate`; `.seq()` on arrays, `Map`, `Set`, `string` and `ch.reader`. Arrays are not `Iterable`, so `new Seq(array)` is an error: use `array.seq()` |
| Shape | `Seq` is not `final`: `OrderedSeq` (`thenBy`) and `Grouping` extend it. Lazy and re-iterable; `break` stops the source |
| Numeric terminals | `sum()`, `average()`, `min()`, `max()` are extensions on `Seq<N extends number>`; with a selector they are `sumBy`, `averageBy`, `minBy`, `maxBy`. `chunk`, `window`, `withIndex`, `join(sep)` are extensions too (a method returning `Seq<T[]>` recursed at class layout) |
| Callbacks | element only, no index (`withIndex()` gives it) |
| `flatMap` | takes an array-returning callback; the `Seq`-returning one is `flatMapSeq` |
| Equality | `distinct`, `groupBy`, `includes` use `Map` equality, so records compare by value (stage 46) |
| `AsyncSeq` | sync and async selectors are separate (`map`/`mapAsync`, `filter`/`filterAsync`); `mapConcurrent(n, fn)` keeps source order with at most `n` in flight. No `orderBy`/`groupBy` yet |
| Limits | a full pass is about 3x slower than chained array methods (`bench/seq.tsv`); `Seq.of(...xs)` does not infer `T` (spread into a generic rest parameter, a pre-existing gap) |

No bytecode change. Code: `stdlib/modules/seq.tsv`, `compiler/generics.go` (`checkStaticOfGeneric`, `genericStaticCall`), `spec/seq.md`, `docs/stdlib/seq.mdx`, `examples/seq.test.tsv`.

## Stage 48: TDBC 2

No bytecode change. Proposal: `docs/superpowers/specs/2026-12-16-roadmap-40-49-proposta.md`, "Stage 46: TDBC 2". Spec: `spec/tdbc.md` sections 12 to 16.

| Topic | Decision |
|---|---|
| Postgres (owner, 2026-12-17) | The Postgres driver (stage 32) does not exist yet: the full API and the driver interface are built now on SQLite. SQLite implements what it can and refuses the rest with `TDBC_UNSUPPORTED` (isolation other than serializable). Postgres will only implement the driver. |
| Optional driver members | Interfaces cannot have optional methods, and the checker devirtualizes calls to methods no already-seen subclass overrides, so default bodies in a base class the core calls would never reach a driver. Taken without consultation: abstract roots (`DriverConnectionExt`, `DriverStatementExt`) for the core's calls and `*Base` classes with the defaults for drivers to extend. |
| `readOnly` on SQLite | `PRAGMA query_only` plus a per-statement `sqlite3_stmt_readonly` check, so SQL cannot switch it off. |
| Batch | The core loops inside a transaction/savepoint for every driver; `runBatch` is the hook for a one-trip driver. |
| `returning` | The core appends `RETURNING` with validated, quoted identifiers; `generated` is also filled by SQL that has its own `RETURNING`. |
| Cancellation | A signal abort is `TDBC_CANCELED` (kind `canceled`, added to the proposal's list), not the signal's own reason. `timeoutMs` never lifts `statementTimeout`. |
| SQLSTATE | SQLite has none; the four integrity kinds report the standard class 23 values. |
| `Date` | SQLite keeps ISO text; `supportsDate` exists for Postgres. |
| Limits | `connectTimeoutMs` has no effect on SQLite. The `tsv test` virtual clock stands still during a running statement, so the mid-statement interrupt is tested in Go (`vm/db_test.go`). `batch` and `runBatch` are not queued behind `transaction()` (section 8). |

## Stage 49: cursors and fetchSize

No bytecode change. Proposal: `docs/superpowers/specs/2026-12-16-roadmap-40-49-proposta.md`, "Stage 47". Spec: `spec/tdbc.md` section 17.

| Topic | Decision |
|---|---|
| API | `db.stream<T>` (lazy `AsyncSeq<T>`, re-iterable) and `st.cursor<T>` (`Cursor<T>`, `AsyncIterable`, `AsyncDisposable`, plus `nextBlock`). `iterate` is a loop over `cursor`. |
| Driver | `DriverCursor` through the stage 48 pattern (`supportsCursor`/`open` in `DriverStatementExt`/`Base`); a plain driver is run whole and paged by the core (`MemoryCursor`). `fetch(n)` has no options: signal and timeout are given at `open`. |
| Busy (taken without consultation) | The proposal says the SQLite connection is busy until close. Chosen: only the **statement** is busy (`TDBC_BUSY`); the connection is not, because queueing would deadlock the usual loop that updates while it reads, and SQLite supports several active statements. Visibility of concurrent writes is undefined (documented). |
| Budget | `maxResultSize` and `--max-memory` per block. |
| Leaks | No finalizer: a cursor is released with its connection or at program end, as statements are. |

## Stage 50: connection pool

No bytecode change. Proposal: `docs/superpowers/specs/2026-12-16-roadmap-40-49-proposta.md`, "Stage 48". Spec: `spec/tdbc.md` section 18.

| Topic | Decision |
|---|---|
| `Queryable` (taken without consultation) | The proposal's common interface is not possible: interfaces cannot declare generic methods and abstract methods cannot be generic. `Pool`, `PooledConnection` and `Connection` share method names only. |
| Timers | None. Idle and lifetime limits are lazy (checked on borrow and return), so the pool cannot keep the event loop alive. `min` is an eviction floor, not a warm-up. |
| Waiting | `Semaphore` (FIFO); the timeout is a `TdbcError` `TDBC_TIMEOUT`, kind `timeout`. |
| Dirty return | Open transactions are rolled back; kind `connection` errors discard the connection. |
| `sqlite::memory:` | Refused with `TDBC_UNSUPPORTED` unless `max` is 1 (the safe option over a shared-cache URI, which the binding does not accept). |
| Limits | `transaction` on the pool takes the callback's `R` through an await of the promise twice (as `Connection.transaction`). A statement from `prepare` on a `PooledConnection` is valid only while it is held. No `beforeExit` hook: connections are released with the program (`stopDB`). |

## Stage 51: schema metadata

No bytecode change, no new natives. Proposal: `docs/superpowers/specs/2026-12-16-roadmap-40-49-proposta.md`, "Stage 49". Spec: `spec/tdbc.md` section 19.

| Topic | Decision |
|---|---|
| Hook | Through the stage 48 pattern (`supportsMeta` plus five `meta*` methods in `DriverConnectionExt`/`Base`); a plain driver gets `TDBC_UNSUPPORTED`. |
| Shape (taken without consultation) | `kind` for table/view, `declaredType` beside `ColumnType`, `primaryKey` as a position on the column (the key list is derived), `origin` on indexes. |
| SQLite | `sqlite_master` and `pragma_*(?)` functions with the name bound; checked to exist first (`TDBC_NOT_FOUND`). No allowlist change. |
| Limits | Main database only; no check constraints, triggers, comments or generated-column info; views have columns but no keys. Migrations are the next step. |

## Dispatch fix (2026-12-17)

No bytecode change. Soundness fix: the checker decided `CALL` versus `INVOKE_VIRTUAL` when it met the call, looking only at the subclasses seen so far, so a subclass in a module checked later (or a consumer's subclass of a compiled library's class) never received calls already compiled as `CALL`.

| Topic | Decision |
|---|---|
| When | `super.m()` and `final` methods (or methods of a `final class`) are direct at once; every other call starts as `INVOKE_VIRTUAL` and `checker.devirtualize` (`compiler/check_class.go`) makes it direct after the whole program is checked, when no subclass overrides the slot. |
| Open hierarchies | `tsv build --lib` and `tsv repl` keep non-final calls virtual. A consumer keeps calls of a linked library class's methods virtual (the `.d.tsv` hides the library's private subclasses). |
| Workarounds | `OrderedSeq` (`stdlib/modules/seq.tsv`) overrides `iterator()` again instead of handing its walk to `super(...)`. The TDBC `*Ext` roots plus `*Base` classes of stage 48 are no longer required, but are kept for API stability. |
| Tests | `compiler/dispatch_test.go`. |

## Imports without namespaces, stdlib default exports, extensionless paths (decided by the owner 2026-12-17)

| Topic | Decision |
|---|---|
| No namespaces | `import * as ns from` and `export * from` are removed from the language (TS has them; the owner chose to drop them). Both are compile errors with file:line:col and a hint: stdlib `use import path from "tsv:path"`; user module `import the names you use: import { a, b } from "./x"`; `export *`: `list the names: export { a, b } from "./y"`. The parser still reads them (so `tsv fix` can), the loader refuses them (`noNamespaces`, `compiler/module.go`). |
| `tsv fix` | `import * as x from "tsv:..."` becomes `import x from`; `import * as ns from "./m"` becomes `import { used members } from "./m"` (`ns.m` becomes `m`, types too); `export * from "./y"` becomes `export { all named exports of y } from "./y"`. A file is left alone, reported (`cannot fix:`) and exits non-zero when a member collides with any local identifier, `ns` is used other than as `ns.member`, the form is `import d, * as ns`, or y's exports cannot be listed (`compiler/fix.go`, `UnfixableError`). |
| Stdlib default | Every `tsv:`/`node:` module's default import is the compile-time namespace of its named exports, the binding `import * as` used to create (no runtime object). `tsv:dotenv` lost its `export default config`: `import dotenv from "tsv:dotenv"; dotenv.config()` (use `import { config } from "tsv:dotenv"` for the old default). `process` and `cluster` already declared a real default object (`export { x as default }`) and keep it. A user module has a default only if it writes `export default`. The namespace is not a value (`const x = path` is an error). |
| Extensionless paths | `X` resolves to `X.tsv`, then `X.tsvl` (with its `.d.tsv`), then `X/index.tsv` (then `index.tsvl`); both `X.tsv` and `X.tsvl` is an ambiguity error naming both; an explicit `.tsv`/`.tsvl` is used as written; not found lists every candidate. Applies to relative paths, aliases of `tsv.config.json` and remote packages (`loader.find`). The root and `--allow-import` checks are unchanged. |

## Intl follow-ups and Date helpers (decided by the owner 2026-12-17)

| Topic | Decision |
|---|---|
| tzdata | `vm/intl/zone.go` imports `time/tzdata`: time zones (Intl and `Date` local time) work on hosts without `/usr/share/zoneinfo`; the system database still wins when present. Cost: +0.4 MB in `bin/tsv`. |
| Collation | `golang.org/x/text/collate` is no longer imported by the program (only by `vm/intl/ucol` tests). `vm/intl/ucol` holds x/text's engine (`internal/colltab`, `collate` Compare path, BSD license kept) over the same CLDR 23 arrays, generated by `vm/intl/gen/collate.go` into `data.bin.gz` (planar bytes, gzip, ~300 KB against 1.26 MB of Go tables). Results are identical to x/text for every tailored locale (`TestMatchesXText`) and to Node for the recorded cases (`cases.js`: sv, pl, da, fi, tr, cs, hu, fr-CA, ko, el, uk, ar, he, th...). Where Node differs because x/text has CLDR 23 data (`nb`, `es-u-co-trad`, `de-u-co-phonebk` for some letters) those cases are not recorded. `x/text` stays a direct dependency for `language`, `unicode/norm`, `feature/plural`, `cases` and `message`. |
| `Array.prototype.toLocaleString` | A generic extension `extension<T> T[]` (`stdlib/modules/intl.tsv`): `null` elements give `""`, the others call their own `toLocaleString(locales, options)` (static dispatch per `T`), joined with `","`. `options` is `ArrayLocaleStringOptions` (number and date options together; the names do not clash). `string` and `boolean` get a `toLocaleString` extension so they work in arrays; a `T` without the method is a compile error. |
| `Intl.Locale` info | `getCalendars`, `getCollations`, `getHourCycles`, `getNumberingSystems`, `getTimeZones`, `getTextInfo`, `getWeekInfo` (not the property forms). Data from Node's CLDR 48 (`gen/info.js`, `info.json.gz`, 18 KB): per region (calendars, zones, week info, hour cycle, numbering), per language (collations, hour cycle, numbering), pairs where a region changes them. `-u-ca/co/hc/nu/fw` win. `getTimeZones()` is `null` (JS `undefined`) without an explicit region. Limits: an unknown language is `und` (the tag is canonicalised first); script-only tags take the hour cycle of the likely region. |
| `dayPeriod` | `narrow`, `short`, `long` with the 12-hour clock (`B` pattern, generated data in `data.json.gz`: runs by minute and the exact-time periods). Ignored (and not resolved) when the hour cycle is 24-hour, like Node. Not supported: a lone `minute`/`second` with `dayPeriod` (ICU prints `30 ├AM/PM: ...┤`; the period is dropped). |
| Zone names | `timeZoneName` long/short/generic come from `names.json.gz` (75 KB; 539 zone names including the IANA links, 11 locales), gotten by probing Node at a standard and a daylight instant of each zone; daylight variants apply when the offset is above the zone's 2026 standard offset. Replaces the old abbreviation table. A name the locale lacks falls back to a GMT offset (`GMT+0` for zero). Limit: zones renamed by history (metazone changes) use today's names; the generic name of a past DST era can differ. |
| Date helpers (non-JS) | `d.diff(other?: Date \| null, unit?: DiffUnit)`, `isAfter`, `isBefore`, `isFuture`, `isPast` in `stdlib/modules/date.tsv`. `diff` is `d - other` (null or omitted is the VM clock `Date.now()`); `"ms"` default; seconds, minutes, hours, days (24 h), weeks fixed and truncated toward zero; `"months"` and `"years"` are calendar differences in **local time** (as `getFullYear`/`getMonth`), truncated toward zero, with no day clamping (Jan 31 to Feb 28 is 0 months). An invalid date gives `NaN`. `isAfter`/`isBefore` are strict; `isFuture`/`isPast` compare with the VM clock (equal is false for both). |

## Bitwise operators (decided by the owner 2026-12-17)

| Topic | Decision |
|---|---|
| Operators | `&`, `|`, `^`, `<<`, `>>`, `>>>`, unary `~`, and `&=`, `|=`, `^=`, `<<=`, `>>=`, `>>>=`, exactly like TypeScript. Precedence as JS: `|`, `^`, `&` between `&&` and `===`; shifts between `+` and `<`. Reverses the "no `<<` or `&`" notes of stages 29 and 31. |
| Types | `number`, `bigint`, `i32`, `i64`; both operands the same type, result the same type; mixing number and bigint (or i32 and number) is a compile error; strings and booleans are an error. `>>>` on `bigint` is a compile error ("BigInts have no unsigned right shift, use >> instead"). |
| `number` | JS: ToInt32 operands (NaN, infinities, -0 give 0), count masked `& 31`, `>>>` result unsigned, result float64. |
| `bigint` | Arbitrary precision, two's complement; a negative count flips the direction; a left shift past the BigInt size limit traps `RangeError: Maximum BigInt size exceeded`; a right shift by a huge count gives 0 or -1. |
| Truthiness | None: `if (a & b)` still needs a boolean (a number is not a condition). |
| Lexing | `<` and `>` stay single tokens; the parser joins adjacent ones into `<<`, `>>`, `>>>` and their `=` forms (`>>=` is `>` `>=`), so `Map<string, Array<number>>` is untouched. `a > > b` is not a shift. The formatter keeps them joined. |
| Bytecode | Version 12. No new opcode: `BIT_AND`, `BIT_OR`, `BIT_XOR`, `BIT_NOT`, `SHL`, `SHR`, `USHR` (0x71-0x77, reserved until now for i32/i64) accept number and bigint too; the VM reads the operand kind, the verifier proves both operands share one of the four types and rejects `USHR` on bigint. Older images are refused (rebuild). |
| Limits | The pipe topic `%` and `|>` are unchanged. Operator overloading of the bit operators in classes is not offered (`operator &` is still an error). The checker does not fold constants. |

## devDependencies and peerDependencies (decided by the owner 2026-12-17)

| Topic | Decision |
|---|---|
| devDependencies | Under `tsv`, like `dependencies`. An import that reaches one is a compile error with file:line:col under `tsv build` (also `--lib`) and `tsv run` (`BuildOptions.AllowDev` false); `tsv test`, `tsv dev`, `tsv repl`, `tsv debug` and the language server set `AllowDev`. In a build the root's devDependencies are not in the graph (never fetched, `tsv.sum` need not list them). A dependency's own devDependencies are never read: not in the graph, `tsv.sum` or `vendor/`. The same module in `dependencies` and `devDependencies` is a manifest error. |
| peerDependencies | Module -> npm semver range (`>=18 <20`, `^1.2.3`, `~1.2`, `1.x`, `*`, `\|\|`, `1.2 - 1.4`, exact; `compiler/semrange.go`). Pre-releases only match a set with a pre-release comparator on the same major.minor.patch. Never fetched for the declaring package. After MVS the root's `dependencies` must hold the module at a selected version that satisfies the ranges of all packages declaring it, else an error lists who requires what and what the root has. `peerDependenciesMeta.<m>.optional` lets it be missing (present still must match; importing it then fails with a clear error). Peers of the root are ignored (syntax still validated). A dependency's import of its peer resolves through the single selected copy (MVS keeps one version per module). Same module in `dependencies` and `peerDependencies` is allowed. A commit-hash pin satisfies no range. `peerDependenciesMeta` must name a module that is in `peerDependencies` (a deliberate departure from npm). Peer names are module paths (`github.com/u/r`), not bare names. Only the root's `dependencies` satisfy a peer, not its devDependencies. |
| CLI | `tsv add -D/--save-dev/--dev`, `tsv add --peer/--save-peer <mod>@<range>` (no range: `^<latest>`); `remove` takes a module out of every section; `list`/`why` print `(dev)` and `(peer[, optional])`; `prune` counts every import (tests included) and handles devDependencies; `install --production|--omit=dev` and `vendor --production` skip the root's devDependencies. |
| tsv.sum | Dev lines of the root are normal lines (no extra field): `tsv install` writes them, `install --production` leaves the file as is. Limit: `tsv add a` fails when `a` declares a required peer the root lacks, so add the peer first. |

Revised by the owner 2026-12-17: an entry of `peerDependenciesMeta` missing from `peerDependencies` is accepted, as in npm; with `optional: true` it is an optional peer with the range `*` (`Manifest.Peers`), otherwise it has no effect. Its key must still be a module path.

## Toolchain gaps found by tsv-pg (2026-12-18)

Fixes asked by the owner while writing the Postgres driver (`tsv-pg`).

| # | Fix |
|---|-----|
| 1 | `tsv test` virtual clock: with host I/O outstanding next to a timer, the clock waits for the I/O in real time for at most the distance to the timer (cap 1000 ms) and then jumps to it (`vm/clock.go`). A silent peer no longer hangs a test racing a read against `setTimeout` / `AbortSignal.timeout`. Without outstanding I/O nothing changes. A reply inside the window wins, as with the wall clock. Rule in `spec/testing.md`; test in `cli/test_test.go`. |
| 2 | `Socket` as `ByteSource`: **declarations adjusted, not the checker**. An interface method has no optional parameters and a call through an interface cannot pad one for the implementation (no adapter), so a method with extra optional parameters is not conformance-compatible here. `ByteSource.read` is now `read(signal: AbortSignal \| null)`, which `Socket.read(signal?: AbortSignal)` matches; `MessageReader` calls `read(null)`. A test double must declare the parameter too (`examples/message_reader.test.tsv`). Breaking only for doubles written against the old `read()`. The TS rule (fewer or extra optional parameters) is not implemented: it needs a bridge method per class and interface. |
| 3 | `private constructor` / `protected constructor`: `new C()` outside the class (outside it and subclasses for `protected`) is an error with line:col; `super(...)` to a private base constructor is an error. Static factories inside the class may call it. `compiler/check_class.go` (`checkCtorAccess`), `compiler/ctor_access_test.go`. The formatter already keeps the modifier tokens; no LSP change needed. |
| 4 | `startsWith(s, position?)`, `endsWith(s, endPosition?)`, `includes(s, position?)`, `lastIndexOf(s, from?)` with JS semantics (`indexOf` already had `from`). `examples/string_uri.test.tsv`. |
| 5 | `String.fromCharCode`, `String.fromCodePoint` (RangeError on invalid code point), `encodeURIComponent`, `encodeURI`, `decodeURIComponent`, `decodeURI` (new `URIError` class in `stdlib/error.tsv`). `String.fromCharCode(...xs)` works only as the single argument and `number[]` (natives `…Array`); spread into other library variadics (`Math.max(...xs)`) is still an error. A lone surrogate becomes U+FFFD (strings are UTF-8). |
| 6 | A loop on literal `true` (`while (true)`, `for (;;)`, `do {} while (true)`) with no `break` of its own ends the path, as in TS; a `break` in a nested loop or switch does not count; other constant conditions are not proved (`compiler/check.go`: `alwaysReturns`). The old test that wanted the error became the `break` case. |
| 7 | `TdbcError.detail` and `.hint` (`string \| null`, default `null`), constructor `(message, code, sql, kind, sqlState, detail, hint)`, all optional. `spec/tdbc.md`, `docs/stdlib/tdbc.mdx`, `examples/tdbc/error_fields.test.tsv`. |
| 8 | `p.then(onFulfilled, onRejected)`: `Promise<A \| B>` (a promise result is awaited, void is `null`, both void keeps `Promise<void>`); an error thrown by `onFulfilled` is not handled by `onRejected`. 16 helpers `promiseThen2XY` in `stdlib/promise.tsv` (kinds V value, P promise, N void, Q void promise). Replaces the "`then(f, g)` not supported" row of "Promise catch and reject typed like TS". `examples/promise_then2.test.tsv`. |

## tsv publish to OCI registries (ghcr.io) (decided by the owner 2026-12-18)

- Manifest: new top-level keys `author` (object `{name, email?, url?}` or npm's `"Name <email> (url)"`), `repository` (`<registry-host>/<path>`, lowercase OCI path), `main` (entry, default `index.tsv`), `description`, `homepage`. `author`, `repository` and `main` are checked when any manifest loads, with file:line:col. `name` (`<owner>/<package>`, `^[a-z0-9][a-z0-9._-]*/[a-z0-9][a-z0-9._-]*$`) and `version` (semver, no leading `v`) are strict only for `tsv publish`; a plain name stays valid otherwise. For `ghcr.io` the path must equal `name`. The email is optional.
- `tsv publish [--sign key] [--dry-run] [--tag latest] [--registry-token-env NAME]` builds the library of the entry into a temp dir (as `tsv build --lib`, link-checked, optionally signed as in 39c) and pushes an OCI image manifest (Distribution Spec v1.1, `net/http`, no new dependency): `artifactType application/vnd.tsv.package.v1`; config `application/vnd.tsv.config.v1+json` (name, version, author, description, dependencies, peerDependencies, peerDependenciesMeta, so a consumer resolves the graph without git); layers `application/vnd.tsv.library.v1` (`index.tsvl`) and `application/vnd.tsv.declarations.v1+text` (`index.d.tsv`); annotations `org.opencontainers.image.{title,version,authors,source,created,description}` (`source` = `homepage`, else the git `origin` remote without credentials: ghcr.io links the package to the repository by it).
- Tag = version (`0.1.0`). A published version is immutable: there is no `--force`; an existing tag is an error. `--tag` adds mutable non-version tags (`latest`). The check is a HEAD before the push, not atomic.
- Auth: token only from the environment (`--registry-token-env`, else `GITHUB_TOKEN`, then `TSV_REGISTRY_TOKEN`), never the manifest, never printed (also scrubbed from transport errors). 401 with `WWW-Authenticate: Bearer` goes to the realm with Basic auth (user = owner, password = token); the credentials only go to the registry's own host, a realm elsewhere gets an anonymous request. Without a token, pulls ask for an anonymous token (public packages). HTTPS only (http for loopback, tests); redirects must be https too. Blobs are limited to 64 MiB, manifests and token replies to 1 MiB; every download is verified by sha256 and size.
- Uploads are monolithic (POST + PUT), a HEAD skips blobs the registry has. `--dry-run` builds and prints the manifest and digests and never touches the network.
- Consumption: `tsv add ghcr.io/owner/pkg[@0.1.0]` (no version = highest semver tag from the tag list, paginated). The manifest and `tsv.sum` keep `vX.Y.Z` like git modules (the tag has no `v`; `@0.1.0` is accepted and normalized). Only `ghcr.io` is a consumable registry host for now (`ociHosts` in `compiler/oci.go`); publishing accepts any OCI host. The package is a tree in the same cache (`<module>@<version>`): `index.tsvl`, `index.d.tsv`, a `tsv.package.json` rebuilt from the config blob (so MVS, peers and `import` permission work as for git packages) and `oci-manifest.json`, the manifest as sent. The `tsv.sum` line is unchanged (`<module> <version> h1:<hash> [signer:<ids>]`); the h1 covers `oci-manifest.json`, hence the layer digests and annotations, so a tag moved to another manifest is a checksum mismatch and a separate digest field is unnecessary. The downloader checks that the config names the package and version asked for. Signature policy (`trustedKeys`, `requireSigned`) is the 39c one, on the downloaded `index.tsvl`.
- Limits: a library cannot depend on another compiled library (39b), so the config's dependencies serve peers and graph resolution only; a version is a plain semver (no digests in imports); `tsv dev`/`repl` do not load `.tsvl` (39b); no private-registry login other than the token; GitHub makes a new package private: change it to public in the package settings.

## Stage 54: faster build and whole-program build cache (done; owner 2026-12-20)

The owner asked (2026-12-19) for per-file outputs like Java's `.class` for incremental builds in large projects. The per-module cache (each module a unit in the `.tsvl` internal form, keyed by the hash of its source and of the declarations it imports, linked at the end into **one** `.tsvc`) turned out to need the `.tsvl` limits of 39b lifted first (no exported variables, generic classes, `static`, decorators; no library importing another). Decided 2026-12-20: do **B + C now** and move the per-module cache to a later stage, **55 "Cache por módulo"** (planned; prerequisite: lift those `.tsvl` limits). Per-file runtime loading stays out: the VM takes one linked, verified, hashed image.

Measured with `bench/genproject` (100k lines, 884 modules, this machine, noisy, ranges of 5 runs):

| | before | after |
|---|---|---|
| cold `tsv build`, wall | 2.5-2.9 s (3.5-3.6 s with `--timings`, which also verifies) | 1.7-2.0 s |
| load (read+parse) | 0.89-0.94 s | 0.47-0.83 s |
| check | 1.20-1.24 s | 0.60-0.74 s |
| codegen | 0.48-0.65 s | 0.34-0.38 s |
| peak RSS | 540-590 MB | 700-730 MB |
| warm `tsv build` (cache hit) | n/a | 0.06-0.07 s (lookup 39 ms, 13.5 MB image copied, 36 MB RSS) |
| warm `tsv run` (hit) | n/a | 0.7-0.8 s: unmarshal + `vm.Verify` of the image (cold run, no cache: 1.6-1.9 s) |

C, the front end: (1) GC relaxed only while the compiler runs (`cli/gctune.go`): `SetGCPercent(800)` plus a soft `SetMemoryLimit(1 GiB)` so a huge project cannot balloon, both put back before the VM starts (`run`, `test` per compiled file); an explicit `GOGC` or `GOMEMLIMIT` wins; the VM heap and `--max-memory` do not depend on the Go GC. About half of the compile time was GC. (2) The lexer sizes its token slice up front and no longer ranges over the loose-equality map for every punctuator; codegen builds type-descriptor keys without `fmt`; the checker sizes its big per-program maps from the number of declarations. No semantic change.

B, the cache (`compiler/buildcache.go`, `cli/cache.go`): on by default for `tsv build` and `tsv run` of a `.tsv` (not `--lib`, not `tsv dev`, not `tsv test`: a test file is compiled with a runner appended and compiled per file, left uncached). `--no-cache` turns it off; `tsv cache dir|clean [file|dir]`.
- Location: `.tsv-cache/` next to the manifest that governs the entry (the entry's directory without one). The location is refused like a manifest's (filesystem root, shared temp directory, world-writable or other-owner directory: silently no cache); an existing `.tsv-cache` that is a symlink, world-writable or owned by another user is refused with a warning. Entries are mode 0600, written to a temp file and renamed, and the folder is trimmed to 256 MiB by least recent use (a hit touches the file).
- Entry file: magic, JSON meta, the image (exactly the bytes `tsv build` writes), SHA-256 of all before; a mismatch is a miss and is rebuilt over. The file name is a hash of: the toolchain (Go version, OS/arch, bytecode version, VCS stamp, size/mtime/path of the executable), the entry path, `--release` vs debug, the import policy (profile and `--allow-import`), `Offline`, `SkipSignatures`, `AllowDev`.
- Validated on every lookup, all by content hash: every file the build read through the loader (sources, `.tsvl`, `.d.tsv`, remote package files), **negative probes** (a path tried and absent, so a new `X.tsv` that changes `./X` resolution invalidates), the manifest, `tsv.config.json` and `tsv.sum` of the project and of each package, the location of the manifest and config found by the upward search, the `vendor/` directory's presence, and the `autoImport` result (re-run, compared as a list). The stdlib is embedded, so the toolchain id covers it. A read that fails for any other reason leaves the build uncached.
- `tsv run` on a hit unmarshals the image and runs `vm.Verify` like any image from a file (that is the cost above); a cold run uses the program in hand.
- Limits: a symlink retargeted without changing the content it reaches is not seen; the manifests of dependency-graph nodes the program does not import are not hashed (module-cache trees are immutable per version, `vendor/` files that are imported are hashed); the toolchain id uses the executable's mtime, so replacing it with an identical build invalidates (harmless).

## Stage 55a: compiled libraries without the 39b limits (taken without consultation, owner requests of 2026-12-20 included)

Prerequisite of stage 55 (per-module cache): any ordinary module must be compilable as a `.tsvl` unit. The `.tsvl` container goes to **version 3**; versions 1 and 2 are refused with "rebuild the library". The `.tsvc` bytecode version does **not** change (a flags bit that was reserved is used).

| Limit of 39b | Decision |
|---|---|
| Exported variables | Lifted. `.d.tsv`: `export declare const x: T;` / `declare let x: T;` (`VarDecl.Extern`). The type is the one written, else the checker's, printed as a source type (`Type.str(true)`: function types get parameter names `p0`, `p1`). A declared variable is a *global stub* (`Program.GlobalStubs`, not serialized); the container's new `Vars` table (name to global index; every own module-level variable with a unique name, exported or not) lets `Link` point the stub at the library's global and compare the descriptors (`lib.d.tsv:L:C: variable "x" is declared as string but compiled as number`). A reader sees the live value (one global). Private variables a shipped generic body or trait default reads are declared the same way, not exported. Init order: the stub `$init` call is now the **first** statement of the `.d.tsv` module, so the library's top level (its own files in import order) runs once, before the importer's code and before the consumer-side module code of the declarations. |
| Generic classes, generic methods | Lifted by shipping source, as for generic functions. The `.d.tsv` declares the class (`class Box<T> { ...; }`); the IR carries the whole class with locals renamed (`renameMembers`); for a non-generic class only its generic methods are shipped (a partial `class C { m<T>(): T { } }`). `parseLib` attaches the IR to the declared members (`attachClassIR`: `Toks` of the template and of each generic or static member). **Identity:** the container lists the generic classes; at link a library instance of one (`Box<number>`) is replaced by the consumer's instance of the same name, layout and member types, so a `Box<number>` returned by a library function is the type the consumer instantiated. Generic classes still cannot have `static` fields (language rule) and need an annotation on every field. |
| `static` fields and accessors | Lifted. `static n: number;` in the declaration; the field is a global `C.n` stub linked like a variable (so reads and writes from both sides share it); static accessors and methods were already plain functions. The consumer never runs the library's static initializers, decorators or DI registrations (`classStmt` skips a `Linked` class). |
| Decorators, DI, `@OnEvent` | Lifted. Decorators stay in the `.d.tsv` (`@injectable() export declare class S { constructor(@inject(X) private l: L); @route("/h") hello(): string; }`): the consumer's checker needs them (providers, graph proof, metadata sites, `@OnEvent` bridge) and never runs them; the library's own init runs them. The functions, constants and types they mention are declared as non-exported stubs (queued like generic-body references). **Class ids:** decorator runners, `metadataOf`, DI tokens and `ClassRef` pass the class's type index as a number constant; a library build writes it as a signaling NaN (`vm.LibClassMark`, payload `0x7FF4...|index`, `Info.Open`) and `Link` maps it to the linked index, so metadata and registrations done in the library's init are keyed by the final class ids. The class metadata of an exported (stubbed) class comes from the consumer's own compile of the declaration; the library's is copied only for the classes it adds. |
| Traits, `impl`, extensions, enums with data | Lifted. A `trait` with defaults and an `extension` (also generic) ship as **source** in the `.d.tsv` (locals renamed, comments of those declarations dropped): a class that implements the trait gets its copy of the defaults compiled by the consumer, extension functions are compiled by the consumer (generic ones monomorphized). An `impl T for C { }` is declared with body-less methods (bytecode stays the library's, stubs `C.method`). An enum with data is copied verbatim (objects built inline, no runtime type). Members that came from an `impl` or a trait default are not written in the class text. `CheckLibrary` imports the module for its side effect (extension methods are not importable names). |
| `export { a as b }`, `export { x } from`, arrow generics, subclass without constructor | Lifted. The declarations follow `Module.exports` (the resolved export table): a plain export keeps `export` before the declaration, a renamed or re-exported name is emitted once, not exported, and listed in one `export { a as b, c };` clause; a re-export of a standard module is repeated as written. `const f = <T>(x: T): T => x` is declared `function f<T>(x: T): T` and its IR is the arrow text. A subclass without a written constructor gets `constructor(a0: T, ...)` from the inherited signature (optional and rest parameters: write the constructor, error says so). |
| A library importing another library or a remote package | **Not lifted.** A sound link needs the importing library to refer to the other's items instead of embedding copies, plus the identity of the shared types, the idempotent init of the shared library and a loader key by checksum; not designed in this stage. Still an error at `tsv build --lib` with the import named. Source packages (git, ghcr.io) remain importable by the *consumer*; what a library cannot do is import them. 55b must treat such a unit as part of the program being linked (all in one link) rather than as a `.tsvl`. |
| Dispatch | Unchanged and tested: calls on overridable methods inside the library stay virtual (`open: true`), a consumer subclass of a library class overrides what library code calls (`TestLibDispatchStaysVirtualAcrossTheBoundary`). |

Owner requests added to this stage (2026-12-20):

| Question | Decision |
|---|---|
| A package is not a program | `tsv run`, `tsv debug` and `tsv dev` refuse a `.tsvl` before anything else, by extension **or** by the magic `TSVL` followed by two small bytes (any extension, any container version): `x.tsvl is a compiled package (library), not a program: import it from a .tsv entry file`. `vm.Unmarshal` refuses a file with the `TSVL` magic (`this is a compiled package (library) file, not a program`), so a package renamed `.tsvc` is refused too. |
| Marker in the embedded image | Header `flags` bit 1, `FlagLibrary`, set on the image inside a `.tsvl` (it was reserved: no layout change, no version bump). `Unmarshal` refuses an image that carries it (`this is the code of a compiled package (library), not a program`); `UnmarshalLibrary` reads it through the internal path; `Program.Link` clears it in the linked program; `tsv disasm` prints `flags: library image`. The flag is inside the signed bytes and the SHA-256, so removing it breaks both. |
| Build takes source only | `tsv build` and `tsv build --lib` (CLI check) and `LoadProgram` (so `tsv publish`, `tsv run x`, the debugger and every API that loads an entry) refuse bytecode as the entry: by extension or by magic, `x.tsvc is already compiled bytecode; build takes a .tsv source file` and `x.tsvl is a compiled package; build takes a .tsv source file (import the package from your .tsv instead)`. |

Known limits of 55a: the editor shows the `/** */` of generic classes and exported variables, not of generic methods or `static` fields (the IR text has no comments); a variable whose inferred type is an anonymous object or a function is written as the checker prints it; the library's own copy of a shipped trait default, extension function or generic instance is dead code in the linked program (the consumer's copy is the one called); `Link` of two libraries that both declare the same standard module global still maps by name.

## Named dependencies and package defaults (decided by the owner 2026-12-20)

| Topic | Decision |
|---|---|
| Named entries | `dependencies`, `devDependencies` and `peerDependencies` accept `"owner/pkg": { "<module path>": "<version or range>" }` besides the plain form (ghcr.io module paths too). Both import forms and subpaths (`owner/pkg/sub`) name the same module: one copy, one identity, one init. Names are per manifest; a package's imports resolve against its own manifest. `peerDependenciesMeta` keys may be a name (read as the module). |
| Name rules | `owner/pkg` or one segment, lowercase `[a-z0-9][a-z0-9._-]*`; not starting with `.`, `/`, `@`, `tsv:`, `node:`; not a stdlib module name; no dot in the first segment (it would look like a host, which also keeps a name from equalling a module path); no name used for two modules, no module with two names; the inner object has exactly one key. Errors carry file:line:col (the first occurrence of the key). |
| Resolution | relative/absolute, then `tsv:`/`node:`/stdlib bare names, then `tsv.config.json` aliases, then the named dependency (longest prefix), then the module path. |
| `tsv add` | Records the name found in the added package's own manifest (`owner/pkg` form) and prints `named <n>`; an existing name is kept; `--name <n>` overrides (one module only); `--no-name` keeps the plain form; a name already used by another module is an error suggesting `--name`; peers are named only with `--name`. Accepts `https://host/owner/repo[.git]` and `git@host:owner/repo.git` (normalized, with a note); other schemes: "expected host/owner/repo ... (drop the https:// prefix)". `remove`, `update`, `why` take a name or a module path; `remove` and `prune` drop the name with the module; `tsv.sum` stays keyed by module path. |
| Package default | A dependency package module (git or ghcr.io, source or `.tsvl`) without its own `export default` has the namespace default of its exports (`import pg from "owner/pkg"; pg.PgDriver`); an explicit `export default` wins. Local files keep TS semantics. |
| LSP | Completion inside an import specifier lists the dependency names and module paths of the manifest; definition and hover of names imported through a named dependency work like any import. |
| Limits | A key of `peerDependenciesMeta` written as a name is saved back as the module path. |


## Local vendor by default and `--global` (decided by the owner 2026-12-20)

| Topic | Decision |
|---|---|
| Always local | `tsv add`, `install`, `update`, `prune` and `remove` end by syncing `<root>/vendor` with the graph: a missing `module@version` is copied there (through a temporary name, hashed against `tsv.sum` before it takes its place) and entries the graph no longer has are deleted. `install --production` adds but never deletes; `install --frozen` writes nothing. `vendor/` no longer means "vendor-only mode": it is the first lookup place, and a module missing from it falls through. |
| `--global` | `tsv add --global`/`-g` and `tsv install --global`: manifest and `tsv.sum` as usual, the copy goes to `~/.tsv/vendor/<module>@<version>` (`TSV_HOME` replaces `~/.tsv`), `./vendor` is not created or changed. The global folder is never pruned. |
| Resolution | `<root>/vendor`, then `~/.tsv/vendor`, then the download cache (`TSV_CACHE`, `~/.cache/tsv/pkg`) and the network. The first copy found is the one used, even if a later one exists. |
| Integrity | `tsv.sum` is checked for the copy used, wherever it is: a tampered vendor or global copy is a `checksum mismatch` error naming the folder (no silent fallback to another copy). The first pin of a module not in `tsv.sum` is still downloaded fresh. |
| `tsv vendor` | Unchanged and explicit: replaces `./vendor` with the whole graph, reading from `~/.tsv/vendor` or the cache, so global-only dependencies are copied in. |
| Limits | No `tsv remove --global`; delete the folder by hand. Build-cache keys already hash every file read, so global copies are covered. |

## Install progress (decided by the owner 2026-12-20)

| Topic | Decision |
|---|---|
| Where | `tsv add`, `install` and `update` print to stderr only; `--quiet`/`-q` silences. `compiler.SetProgress` turns it on (nil = silent), so builds, `tsv run` and the language server never print. |
| Per package | `[k/n NN%] module@version  source  NN%`; source is `download`, `cache`, `vendor` or `global` (the last three are 100% at once). `n` is the packages seen so far (the graph is found while walking) and the total is `(done + current fraction) / n`. The copy into `./vendor` or `~/.tsv/vendor` prints `copied to <dir>`, uncounted. |
| Git | `git clone --progress`; stderr is read at `\r`/`\n` for `Receiving objects: NN%`. All of git's output is still kept for error messages. OCI: bytes read over the sum of the three blob sizes. |
| TTY | `os.Stat` mode `ModeCharDevice` on stderr: the current line is redrawn with `\r` and clear-line and one final line per package stays; otherwise only the final lines print. A summary ends the run (`installed 3 packages (2 downloaded, 1 from cache)`). |

## Stage 55b: per-module build cache (units), on by default (owner decision 2026-12-20)

Plan and phase notes: `spec/stage55b-plan.md`. A build that misses the stage 54 cache and has at least 16 user modules compiles one **unit** per module (`.tsvl` v4, `.tsv-cache/units/<key>.unit`), cuts them from a unit-mode round (`vm.Split`) and links them (`vm.LinkUnits`) into a single `.tsvc`; `index/<entry>.json` remembers the keys and what the last build read.

- **Keys:** the unit key is the hash of the source, the resolved imports, the toolchain and context, and the interface closure of the direct user dependencies; an interface is the declaration text plus the IR of generics. A body edit recompiles one module; an interface edit recompiles the dependents (two rounds at most).
- **Fast path:** if only module sources changed, nothing else is parsed: unchanged modules enter the round as declarations read from their units. An edit that changes a module's imports or the program-wide async/errors facts loads the whole program (same result).
- **Fallbacks (whole-program build, reason in `--timings`):** programs with `tsv:di`, `tsv:events` or decorators (their program-wide registry needs closed-world analysis; stage 55c), importers of a `.tsvl`, fewer than 16 modules, an unresolvable unit (stale or damaged: one cold retry, then whole), anything that cannot be cached. `tsv dev` stays whole (the hot reload image needs the closed program). `--no-cache` turns off all caching; `--no-unit-cache`/`TSV_UNIT_CACHE=off` only the units.
- **Output:** behaviour-equivalent to the whole build, not byte-identical. Copies of generic instances are carried by the first unit that has them and referenced by the later ones (units 22 MB instead of 178 MB for 100k lines); foreign class stubs keep their shape and a layout digest (`ForeignRef.Check`). Copy keys of named interfaces include their members.
- **Runtime:** the `.tsvc` of units and of the whole program run the same (100k-line genproject, 3 runs each: 0.81-0.92 s vs 0.84-0.96 s), so link-time devirtualization (plan phase 8) was not done.
- **Measured (bench/genproject 100000 lines, 885 modules):** cold whole 1.8-2.0 s / 730 MB; cold units 2.6-2.9 s / 950 MB (about 1.4x time, 1.3x RSS: accepted by the owner); body edit about 0.85-1.0 s (budget 0.8 s not met: load of declarations 0.2 s, unit read 0.1 s, check 0.1 s, link 0.12 s, plus the stage 54 lookup and the 13 MB write); interface edit mid-chain about 2.5 s; no-op 0.06 s (stage 54 hit).
- **Limits:** a line shift above a generic/trait/extension body recompiles importers; a symlink retarget without content change is not seen; when a dependency's copy set changes the link may differ in bytes from a cold unit build; unit declarations of a module on its first line or an `export internal` under another name fall back to the whole build.

## Typed catch (decided by the owner 2026-12-24)

| Topic | Decision |
|---|---|
| Syntax | `catch (e: T)` with `T` an Error class or a union of them; several clauses `catch (e: A) {...} catch (e: B \| C) {...} catch (e) {...}`. |
| Semantics | A filter: the block runs only for an instance of `T` (subclasses match); otherwise the error propagates unchanged, with its original stack trace, and `finally` still runs. First matching clause wins. |
| Errors | A catch-all (untyped, `catch { }`, `: Error`) that is not last; a clause fully covered by earlier ones; a non-Error type. All with file:line:col. |
| Implementation | Compile-time desugaring in codegen onto the one existing handler: the error goes to a temp, each typed clause tests `IS_TYPE` per class, no match emits `RETHROW` (which does not refill the stack). No opcode or format change. A single catch-all clause compiles exactly as before. |

## Auto-imported entry (false import cycle)

When the entry is itself matched by `tsv.autoImport` (the LSP analyzes the open file as the entry; `tsv run` of a non-main file), matched files that transitively import the entry are not attached before it: they could only precede it through a cycle. Real cycles among user imports are still reported. DI diagnostics for such an entry are those of the program as seen from it.

## Stage 59: project type in tsv.package.json (owner decisions 2026-12-24)

| Topic | Decision |
|---|---|
| Key | Top-level `"type"` (next to name/version/main): `application`, `library`, `tool`, `workspace`. An unknown value is a manifest error with file:line:col. Missing = `application`, deliberately **breaking** for existing library repos: they must add `"type": "library"` (the error says so). |
| application | build, run, dev, debug, test, repl allowed; `tsv build --lib` and `tsv publish` refused, naming the manifest and the fix. |
| library | `tsv build --lib` and `tsv publish` allowed; `tsv build` without `--lib`, `tsv run` and `tsv dev` refused. `test`, `repl`, `debug` (for tests), `lsp`, `fmt` allowed. |
| Which manifest | The nearest one (the usual lookup). A folder with its own `tsv.package.json` (an `examples/` folder, say) is its own project with its own type. Dependencies' types are not checked: only the governing manifest. |
| No manifest | Loose files are not gated at all: `tsv build --lib` and `tsv run` both work (they behave as applications for permissions, but refusing `--lib` there would break the single-file libraries of `examples/`). The gate needs a manifest to read. |
| Phases | 59a application/library; 59b tool; 59c workspace (below, as they land). |

### Stage 59b: tool (owner decisions 2026-12-24)

| Topic | Decision |
|---|---|
| Manifest | `"type": "tool"` needs `"bin"`: a file (the command is the last segment of `name`) or `{"cmd": "./main.tsv"}`; `bin` on any other type is an error; commands are `[a-z0-9._-]`, never `tsv`; entries are `.tsv` files inside the project. A tool also runs locally like an application; `build --lib`/`publish` are refused. |
| Install | `tsv add --global <module>[@ver]` (or a local directory, `.`): resolved in a scratch project, so the current manifest is not touched; a package that is not a tool takes the old `--global` path. The sources are copied to `~/.tsv/tools/<cmd>/src.tmp`, dependencies installed (production) and the entry built into `<cmd>.tsvc` + `tool.json` (module, version, image SHA-256, approved permissions); the sources are then deleted. |
| Launcher | `~/.tsv/bin/<cmd>` is a **symlink to the tsv binary**; `main` sees `argv[0]` is an installed tool and runs the image: no shell, no script, no interpolation. A one-time hint (marker `~/.tsv/tools/.path-hint`) when `~/.tsv/bin` is not in PATH. The bin dir and tools dir are refused if writable by others; a launcher that tsv did not make is never overwritten. |
| Permissions | Shown at install: the manifest's base plus its `default` profile. Approval: `y/N` on a terminal (`/dev/null` is not one), `--yes` otherwise, refusal without both. The run uses the recorded set and nothing else (no flags, no env, no manifest read at run time; the tool's own directory is write-protected). Relative path scopes mean the directory the command runs from. Update asks again only when something is not covered by the recorded grants (a scope covers itself or a whole-class grant; no prefix reasoning, so it may ask more often than needed). |
| Safety on run | Refuses a tool dir/record/image owned by another user or group/world-writable, or whose image hash differs from the record. The image is verified like any `.tsvc`. |
| Update/remove | `tsv update --global [--yes] [cmd\|module]` re-resolves latest (skips when the version is the same, always rebuilds a local one); `tsv remove --global <cmd\|module[@ver]>` deletes launcher and tool dir (the shared `~/.tsv/vendor` stays). Same command from another module: error, remove first. |
| Not done | `tsv list --global`; Windows launchers (symlinks; Unix only); tools from OCI registries (registries carry libraries). |

### Stage 59c: workspace (owner decisions 2026-12-24)

| Topic | Decision |
|---|---|
| Manifest | `"type": "workspace"` needs `"members": ["packages/*", ...]` (relative `filepath.Match` globs of folders that hold a `tsv.package.json`; no `**`); no dependencies of its own; `members` on any other type is an error. A workspace cannot be a member; member `name`s must be unique. |
| Membership | A project is a member when the nearest manifest above it is a workspace whose globs match its folder. A folder with its own manifest that no glob matches is a separate project. Inside a member its own type rules apply; build/run/dev/`build --lib`/`publish` at the root are refused. |
| Shared state | One `tsv.sum` and one `./vendor` at the workspace root (also for builds, `tsv add` inside a member, `tsv vendor`; the build cache probes them). Members are resolved as **one graph**: each module at the highest version any member names (MVS; two different commit hashes still conflict unless... they are reported as the usual conflict). Consequence: a member can build against a newer version than its own manifest pins. `tsv install [--frozen]` at the root installs the union and drops stale sum/vendor entries; `tsv add/remove/update/prune` at the root are refused (run them in a member). |
| Members importing each other | `import x from "<member name>[/path]"` resolves locally to the member's `main` (else `index.tsv`) or the path inside it, compiled from source, with the member's own config, manifest and dependencies (which must be in the shared graph, so listed by that member). Checked after relative, stdlib and aliases, before dependency names. No download, no version. |
| tsv test | At the root (no path, or the root itself) it runs `tsv test --pass-with-no-tests` once per member as a subprocess, each under its member manifest and permissions, and fails if any member fails. A path inside a member behaves as before. |
| Not done | `**` globs, a `--filter`/`--workspace` flag, running a script in every member, per-member tsv.sum, workspace-level permissions. |

### Stage 59d: entrypoint (owner request 2026-12-24)

| Topic | Decision |
|---|---|
| Key | Top-level `"entrypoint": "./src/main.tsv"`, relative to the manifest, inside the project, a `.tsv` file that exists; otherwise a manifest error at the key. An error on `library` (its entry is `main`) and on `workspace` (set it in a member). |
| Use | `tsv build`, `run`, `dev`, `debug` without a file use the entrypoint of the nearest manifest (from the working directory, any folder below the manifest). Program arguments follow `--` (`tsv run -- a b`; flags before `--`); an explicit file still wins and then everything after it is the program's, as before. `tsv debug` over stdio (a DAP client) only defaults to it; `--repl`/`--port` need one. |
| Missing | No file and no entrypoint (or no manifest): a usage error that says to pass the file or add `"entrypoint"`. |
| Library | `tsv build --lib` without a file uses `main`, else `index.tsv` next to the manifest (what `tsv publish` already did). |
| Tool | `bin` may be omitted when `name` and `entrypoint` exist: the command is the last segment of `name`. |
