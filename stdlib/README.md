# TSX-VM standard library

The library keeps the JavaScript and TypeScript API surface, so ported code
needs no edit. What differs is underneath: these are natives in the Go host or
code written in TSX-VM itself, never a JavaScript engine.

## Layout

| Path | Contents |
|------|----------|
| `*.d.tsv` | native signatures for the type checker |
| `*.tsv`   | library code written in TSX-VM |
| `error.tsv` | the `Error` hierarchy (stage 10), compiled into every program that uses `try`, `throw` or an Error name |
| `embed.go` | embeds the `.tsv` sources into the compiler |

A `.d.tsv` file declares what the host provides. The `native "name"` form
binds a declaration to a key in the VM's native registry (`vm/native.go`); the
compiler emits `CALL_NATIVE` against the module's native table, and the VM
resolves names to host functions at load time. An unknown native fails at load,
not mid-execution.

`stdlib_test.go` asserts that every declared native exists in the registry and
that every registered native is declared, so the two cannot drift.

## What is written in TSX-VM, and why

Anything that can be is: `map`, `filter`, `reduce`, `Set` over `Map`, `JSON`,
the `Promise` combinators. Writing them in the language is a deliberate stress
test of the compiler, and it is how a missing feature gets found before a user
finds it.

Natives are reserved for what the language cannot express: I/O, the file
system, `Math` intrinsics, the clock, and the primitive string and array
operations the VM implements directly.

## Roadmap

### Stage 1

| API | Status |
|-----|--------|
| `console.log`, `console.error`, `console.warn` | native, done |

### Stage 8 — arrays, strings, Math (current)

Natives are receiver-first: for a method, the first argument is the receiver.
String lengths and indices count UTF-16 code units, like JavaScript.

| File | Natives |
|------|---------|
| `string.d.tsv` | `String.length`, `String.index`, `String.at`, `String.charAt`, `String.charCodeAt`, `String.codePointAt`, `String.indexOf`, `String.lastIndexOf`, `String.includes`, `String.startsWith`, `String.endsWith`, `String.slice`, `String.substring`, `String.toUpperCase`, `String.toLowerCase`, `String.normalize`, `String.trim`, `String.trimStart`, `String.trimEnd`, `String.repeat`, `String.padStart`, `String.padEnd`, `String.split`, `String.codePoints`, `String.replace`, `String.replaceAll`, `String.fromCharCode`, `String.fromCodePoint`, `String.fromCharCodeArray`, `String.fromCodePointArray`, `URI.encodeComponent`, `URI.encode`, `URI.decodeComponent`, `URI.decode` |
| `array.d.tsv` | `Array.pop`, `Array.shift`, `Array.unshift`, `Array.at`, `Array.slice`, `Array.concat`, `Array.indexOf`, `Array.lastIndexOf`, `Array.includes`, `Array.join`, `Array.reverse`, `Array.fill`, `Array.sortNumbers`, `Array.sortStrings`, `Array.reduce`, `Array.reduceRight` (the seed of a reduce without an initial value) |
| `math.d.tsv` | `Math.abs`, `Math.floor`, `Math.ceil`, `Math.round`, `Math.trunc`, `Math.sign`, `Math.sqrt`, `Math.cbrt`, `Math.exp`, `Math.log`, `Math.log2`, `Math.log10`, `Math.sin`, `Math.cos`, `Math.tan`, `Math.asin`, `Math.acos`, `Math.atan`, `Math.atan2`, `Math.pow`, `Math.hypot`, `Math.min`, `Math.max`, `Math.random` |
| `number.d.tsv` | `Number.fromString`, `Number.fromBigInt`, `Number.parseInt`, `Number.parseFloat`, `Number.isNaN`, `Number.isFinite`, `Number.isInteger`, `Number.isSafeInteger`, `Number.toFixed` |
| `bigint.d.tsv` | `BigInt.fromString` |

| API | Implementation |
|-----|----------------|
| `Array<T>.push`, `length`, indexing | VM opcodes |
| `String(x)`, `x.toString()`, `BigInt(n)`, `i32(x)`, `i64(x)` | VM conversion opcodes |
| `Math.PI` and the other constants, `Number.MAX_SAFE_INTEGER` etc. | compiler constants |
| `Array<T>.map`, `filter`, `forEach`, `find`, `findIndex`, `findLast`, `findLastIndex`, `some`, `every`, `reduce`, `reduceRight`, `flatMap`, `sort(cmp)` | bytecode synthesized by the compiler per element and callback type (stage 9); TSX-VM source once generics land |
| `Error` and its subclasses | TSX-VM, over the exception tables |

### Stage 12 — promises and timers

`promise.tsv` is TSX-VM source: the `Promise` methods (`then`, `catch`,
`finally`), `new Promise<T>(...)`, `Promise.resolve`, `reject`, `all`,
`allSettled`, `race`, `any`, and `setTimeout`, `setInterval`, `clearTimeout`,
`clearInterval`. It is written over the opcodes `AWAIT`, `PROMISE_NEW`,
`PROMISE_RESOLVE` and `PROMISE_REJECT` and these natives (`promise.d.tsv`),
which only the library calls:

| Native | What it does |
|--------|--------------|
| `Timer.add`, `Timer.clear` | register or cancel a callback on the scheduler's timer heap |
| `Promise.failed`, `Promise.reason`, `Promise.value` | read a settled promise |
| `Promise.forward` | settle one promise with the outcome of another |
| `Abort.token`, `Abort.cancel`, `Net.interrupt`, `Http.gone` | cancellation handles for `fetch(url, { signal })`, an aborted socket read and a client that left a server request (`modules/flow.tsv`, `net.tsv`, `http.tsv`) |
| `Events.firstError` | the first element of an `emit` argument tuple when it is an `Error`, else null: the "error" rule of `EventEmitter` (`modules/events.tsv`) |
| `Promise.label` | name what a pending promise stands for (a channel operation), for the deadlock report (`modules/flow.tsv`) |
| `Gen.new`, `Gen.take` | make a generator of a generator body, and take the value it yielded or returned (`modules/iter.tsv`) |

### Stage 13 — modules, collections, JSON, I/O

These are modules in `stdlib/modules/*.tsv`, written in TSX-VM, linked into a
program when it imports them (`fs`, `fs/promises`, `path`, `process`, with or
without `node:`; `tsv:` is canonical) or mentions a global they declare (`Map`, `Set`, `JSON`,
`Date`, `process`). Their host functions are declared in the module itself,
with `native "key" function name(...): T;`, a form only embedded sources may
use. Every file-system native passes `Host.CheckPath`, and `process.env`
passes `Host.CheckEnv`.

| Module | Implementation |
|--------|----------------|
| `collections.tsv` (`Map`, `Set`) | TSX-VM over `Hash.code` and `Hash.same` |
| `record.tsv` (helpers of `record`) | TSX-VM over `Hash.code`, `Hash.same` and `Record.text` |
| `json.tsv` (`JSON`, `JsonValue`) | scanner, validator and writer in the host |
| `date.tsv` (`Date`) | TSX-VM over `Date.*`; the clock is injectable |
| `process.tsv` | `Process.*`; `env` needs `--allow-env` |
| `events.tsv` (`EventEmitter`, `once`) | TSX-VM over `keyof`, rest parameters and the library-only `cast`, `applyArgs`, `collectArgs`; one native, `Events.firstError` |
| `fs.tsv`, `fs_promises.tsv` | `Fs.*` blocking; `FsP.*` on the completion queue |
| `path.tsv` | TSX-VM, POSIX |
| `bytes.tsv` (`Uint8Array`, `Buffer`, `TextEncoder`, `TextDecoder`, `btoa`, `atob`) | TSX-VM over `Bytes.*` (stage 16a) |
| `crypto.tsv`, `webcrypto.tsv` | TSX-VM over `Crypto.*`; Argon2 on a goroutine |
| `tdbc.tsv`, `tdbc_core.tsv`, `tdbc_sqlite.tsv` | TDBC (spec/tdbc.md): the driver-agnostic API in TSX-VM (`Tdbc.*`), and the SQLite driver over `Db.*` (cgo, one goroutine per connection) |
| `url.tsv` (`URL`, `URLSearchParams`) | TSX-VM over `Url.parse` |
| `querystring.tsv` (`parse`, `stringify`, `escape`, `unescape`) | TSX-VM, no natives |
| `intl.tsv` (`Intl` and the `toLocale*` methods) | TSX-VM classes over `Intl.defaults`, `Intl.canonical`, `Intl.supported`, `Intl.options`, `Intl.supportedValuesOf`, `Intl.localeParts`, `Intl.localeInfo`, `Intl.localeBuild`, `Intl.localeMaximize`, `Intl.localeMinimize`, `Intl.toLocaleCase`, `Intl.nfResolve`, `Intl.nfFormat`, `Intl.nfFormatBig`, `Intl.dtfResolve`, `Intl.dtfFormat`, `Intl.dtfRange`, `Intl.colResolve`, `Intl.colCompare`, `Intl.prResolve`, `Intl.prSelect`, `Intl.rtfResolve`, `Intl.rtfFormat`, `Intl.listResolve`, `Intl.listFormat`, `Intl.dnResolve`, `Intl.dnOf`, `Intl.segResolve`, `Intl.segment`; the engine, the CLDR data and the options are in `vm/intl/` (spec/intl.md); no native touches the machine except `Intl.defaults`, which reads LC_ALL, LC_MESSAGES, LANG and TZ without `--allow-env` (spec/decisions.md, "Intl") |
| `util.tsv` (`promisify`) | TSX-VM, no natives; the types come from `compiler/check_util.go` (`$cb`, `$Promisified<F>`, `promisifyOf<F>`) |
| `os.tsv` (Node's `os`) | TSX-VM over `Os.arch`, `Os.platform`, `Os.type`, `Os.machine`, `Os.endianness`, `Os.parallelism`, `Os.hostname`, `Os.release`, `Os.version`, `Os.uptime`, `Os.loadavg`, `Os.freemem`, `Os.totalmem`, `Os.cpuModels`, `Os.cpuTimes`, `Os.networkInterfaces`, `Os.homedir`, `Os.tmpdir`, `Os.userInfo`, `Os.getPriority`, `Os.setPriority`; each is gated by `Host.CheckSys` (spec/permissions.md) except `arch`, `platform`, `type`, `machine`, `endianness` and `parallelism` |
| `child_process.tsv` (Node's `child_process`) | TSX-VM over `Child.spawn`, `Child.read`, `Child.write`, `Child.wait`, `Child.endStdin`, `Child.kill`, `Child.release`, `Child.sigNum`, `Child.sigName`, `Child.runSync`, `Child.syncOut` (vm/child.go); `Child.spawn` and `Child.runSync` pass `Host.CheckRun` (spec/permissions.md) |
| `cluster.tsv` (Node's `cluster`) | TSX-VM over `Cluster.role`, `Cluster.pid`, `Cluster.fork`, `Cluster.recv`, `Cluster.send`, `Cluster.kill`, `Cluster.wait`, `Cluster.close`, `Cluster.closeWrite`, `Cluster.release`, `Cluster.closeListeners`, `Cluster.sigName` (vm/cluster.go); no permission gate: a worker runs the primary's image with exactly the primary's permissions (spec/permissions.md) |
| `di.tsv` (container, tokens, scopes, `@injectable` and friends) | TSX-VM over `Meta.providerNums`, `Meta.providerStrs`, `Meta.typeName`, `Fiber.getContext` and `Fiber.setContext` |
| `context.tsv` (`ContextKey<T>` fiber-local slots) | TSX-VM over `Fiber.localGet`, `Fiber.localSet` and `Fiber.localRestore` |
| `test.tsv`, `test_http.tsv`, `test_di.tsv` (the test API, `testClient`, DI isolation; see `spec/testing.md`) | TSX-VM over `Tdbc.isMap`, `Tdbc.map`, `Tdbc.now`, `Test.args`, `Test.close`, `Test.compare`, `Test.contains`, `Test.equal`, `Test.event`, `Test.exit`, `Test.faults`, `Test.inspect`, `Test.isA`, `Test.length`, `Test.same`, `Test.show`, `Test.spawn`, `Test.tag`, `Test.typeName` and `Test.wall` |
| `decorators.tsv` (decorator contexts, `MetadataKey`, `metadataOf`, `TypeRef`) | TSX-VM over `Meta.className`, `Meta.superOf`, `Meta.refNames` and `Meta.refShape` |
| `dotenv.tsv` | TSX-VM over `Dotenv.*`; `--env-file` uses the same parser |
| `logger.tsv` | TSX-VM over `JSON.stringify` and `Logger.kind` |
| `net.tsv` (`connect`, `listen`, `Socket`, `Listener`) | TSX-VM over `Net.*`; sockets on goroutines (stage 16b) |
| `http.tsv` (`fetch`, `serve`, `serveStatic`, `Headers`, `Request`, `Response`) | TSX-VM over `Http.*`; Go's net/http on goroutines (stage 16b); TLS, HTTP/2, HTTP/3 and static files (stage 36) |

JWT signing and verification use `Crypto.signJwtData` and `Crypto.verifyJwtData`.

Natives declared there: `Bytes.alloc`, `Bytes.byteLength`, `Bytes.concat`, `Bytes.copy`, `Bytes.decode`, `Bytes.encode`, `Bytes.equals`, `Bytes.fill`, `Bytes.fromArray`, `Bytes.fromString`, `Bytes.get`, `Bytes.len`, `Bytes.set`, `Bytes.setArray`, `Bytes.setBytes`, `Bytes.slice`, `Bytes.toArray`, `Bytes.toString`, `Bytes.view`, `Bytes.compare`, `Bytes.indexOf`, `Bytes.isAscii`, `Bytes.isUtf8`, `Bytes.readBig`, `Bytes.readFloat`, `Bytes.readInt`, `Bytes.reverse`, `Bytes.swap`, `Bytes.write`, `Bytes.writeBig`, `Bytes.writeFloat`, `Bytes.writeInt`, `Crypto.argon2id`, `Crypto.fillRandom`, `Crypto.hash`, `Crypto.hmac`, `Crypto.pbkdf2`, `Crypto.pbkdf2Sync`, `Crypto.randomBytes`, `Crypto.randomInt`, `Crypto.timingSafeEqual`, `Crypto.uuid`, `Date.iso`, `Db.close`, `Db.cursorClose`, `Db.cursorFetch`, `Db.cursorOpen`, `Db.exec`, `Db.hold`, `Db.interrupt`, `Db.readOnlyTx`, `Db.resColTypes`, `Db.version`, `Db.open`, `Db.prepare`, `Db.resColumns`, `Db.resFree`, `Db.resInfo`, `Db.resLastId`, `Db.resReals`, `Db.resRows`, `Db.run`, `Db.stmtClose`, `Date.make`, `Date.now`, `Date.parse`, `Date.part`, `Dotenv.expand`, `Dotenv.parse`, `Events.firstError`, `Fiber.getContext`, `Fiber.setContext`, `Gen.new`, `Gen.take`, `Fs.appendFile`, `Fs.exists`, `Fs.mkdir`, `Fs.readFile`, `Fs.readdir`, `Fs.rm`, `Fs.stat`, `Fs.writeFile`, `FsP.appendFile`, `FsP.exists`, `FsP.mkdir`, `FsP.readFile`, `FsP.readdir`, `FsP.rm`, `FsP.stat`, `FsP.writeFile`, `Hash.code`, `Hash.same`, `Http.abort`, `Http.bodyClose`, `Http.bodyRead`, `Http.end`, `Http.fetch`, `Http.head`, `Http.hold`, `Http.httpDate`, `Http.next`, `Http.respond`, `Http.serve`, `Http.shutdown`, `Http.staticOpen`, `Http.staticRange`, `Http.staticRoot`, `Http.write`, `Json.any`, `Json.parse`, `Json.stringify`, `Logger.kind`, `Meta.className`, `Meta.providerNums`, `Meta.providerStrs`, `Meta.refNames`, `Meta.refShape`, `Meta.superOf`, `Meta.typeName`, `Net.accept`, `Net.close`, `Net.closeListener`, `Net.connect`, `Net.hold`, `Net.listen`, `Net.read`, `Net.startTls`, `Net.tlsInfo`, `Net.write`, `Process.argv`, `Process.cwd`, `Process.deleteEnv`, `Process.env`, `Process.envKeys`, `Process.exit`, `Process.hasEnv`, `Process.off`, `Process.on`, `Process.platform`, `Process.setEnv`, `Record.text`, `Test.args`, `Test.close`, `Test.compare`, `Test.contains`, `Test.equal`, `Test.event`, `Test.exit`, `Test.faults`, `Test.inspect`, `Test.isA`, `Test.length`, `Test.same`, `Test.show`, `Test.spawn`, `Test.tag`, `Test.typeName`, `Test.wall`, `Text.atob`, `Text.btoa`, `Url.decodeForm`, `Url.encodeForm`, `Url.parse`.

### Out of scope for now

`net`, `http` (stage 16b), `RegExp`. `RegExp` in particular is a whole
engine; it is listed here so its absence is a decision rather than an
oversight.

## Differences from JavaScript

These follow from the type system (`spec/types.md`) and are the places where a
ported program can change behaviour rather than fail to compile:

| JavaScript | TSX-VM |
|------------|--------|
| `arr[99]` on a short array gives `undefined` | **traps**: there is no `undefined` |
| `map.get(k)` on a missing key gives `undefined` | returns `T \| null`, so the check is forced |
| `arr.find(...)` with no match gives `undefined` | returns `T \| null` |
| `"1" + 1` gives `"11"` | a type error; there is no coercion |
| `[3, 20, 100].sort()` sorts lexicographically | sorts numerically, since the element type is known |
| `parseInt("abc")` gives `NaN` | gives `NaN`, unchanged |
| `JSON.parse` returns `any` | returns a declared type, or fails to check |

The array and `Map` cases are the two that matter in practice. Both replace a
silent `undefined` with something the checker makes you handle, which is the
entire point of the language.
