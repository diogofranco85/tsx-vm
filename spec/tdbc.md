# TDBC (stage 30)

TDBC, Tsv Database Connection, is a database layer in the style of PHP's PDO and Java's JDBC:
one typed, async API for every database, and drivers behind it. The core is written in
TSX-VM (`stdlib/modules/tdbc_core.tsv`); the SQLite driver (`tdbc_sqlite.tsv`) is a thin class over
natives (`vm/db.go`) and a cgo binding (`vm/sqlite`). No bytecode change.

```ts
import { TDBC, Connection, Statement, Row, TdbcError, Param } from "tsv:tdbc"   // also "tdbc"
```

Modules: `tdbc` (what a program imports: the core plus the SQLite driver, registered on import),
`tdbc/core` (the core alone, what a driver imports) and `tdbc/sqlite`.

## 1. API

| Call | Result |
|---|---|
| `TDBC.connect(dsn, options?)` | `Promise<Connection>`, dispatching on the scheme before the first `:` |
| `TDBC.registerDriver(driver, { replace? })` / `TDBC.drivers()` | register by `driver.name` (a taken name, `sqlite` included, throws unless `replace: true`); list the names |
| `db.exec(sql, params?)` | `Promise<number>`: exactly one statement, rows changed; more than one is `TDBC_MULTIPLE_STATEMENTS` |
| `db.execScript(sql)` | `Promise<number>`: a multi-statement script, no parameters; fixed scripts only, never built from input |
| `db.prepare(sql)` | `Promise<Statement>`: exactly one statement |
| `db.run(sql, params?)` | `Promise<{ changes, lastInsertId }>` (prepare, run, close) |
| `db.query<T>(sql, params?)` | `Promise<T[]>`, every row checked against `T` |
| `db.queryOne<T>(sql, params?)` | `Promise<T \| null>`, the first row |
| `db.rows(sql, params?)` | `Promise<Row[]>`, untyped |
| `db.transaction<R>(fn)` (`transactionOf<R>` is an alias) | returns the callback's value; commit on return, rollback and rethrow on throw; nested = savepoint. `fn` takes the `Connection` |
| `db.beginTransaction()`, `commit()`, `rollBack()`, `inTransaction()` | explicit control; nesting uses savepoints `tdbc_sp<depth>` |
| `db.lastInsertId()` | the id of the last write on this connection |
| `db.close()` | finalizes the statements, closes the database |
| `st.run / all<T> / one<T> / rows / iterate<T> / close` | the same on a prepared statement |

`params` is `Param[]` (by position) or `Map<string, Param>` (by name, `":name"` or `"name"`).
`type Param = DriverParam | Date` with `type DriverParam = string | number | bigint | boolean | null | Uint8Array`.
A `Date` binds as its ISO 8601 text (`toISOString()`); the core converts it before the driver, which
only sees `DriverParam`. An invalid Date (NaN time) is a `TDBC_TYPE` error naming the parameter index.
`Param` also covers named params and the `sql` tag; the query logger shows the ISO string.

`transaction<R>(fn)` infers `R` from the async arrow (stage 42) and returns `Promise<R>`, the value
of the callback (`Promise<void>` for an arrow that returns nothing); `transactionOf<R>` is kept as
an alias. An array literal of mixed values needs a context, which `Params` gives (`["ana", 30]`
works as the argument).

## 2. Driver interface

```ts
interface Driver { readonly name: string; connect(dsn: string, options: ConnectOptions): Promise<DriverConnection> }
interface DriverConnection { prepare, execScript, begin, commit, rollback, savepoint, release, rollbackTo, close }
interface DriverStatement { run(values: DriverParam[], names: string[] | null): Promise<RawResult>; close(): Promise<void> }
interface RawResult { columns: string[]; rows: Cell[][]; changes: number; lastInsertId: number }
type Cell = string | number | bigint | null | Uint8Array
```

`prepare` must refuse SQL with more than one statement (trailing blanks, `;` and comments are fine)
with a `TdbcError` coded `TDBC_MULTIPLE_STATEMENTS`; that is what makes `exec`, `run` and `query`
single-statement. `execScript` is the only entry for a script.

A driver is any class that implements these, in TSX-VM or over natives, registered with
`TDBC.registerDriver`. `Connection`, `Statement`, `Row`, `query<T>` and the transactions are
implemented once, above this interface. A driver throws `TdbcError`; the layer adds the SQL.
`examples/tdbc/fake.test.tsv` is a driver with no database behind it.

## 3. Types

Binding: boolean is 0 or 1; bigint is int64 (a `RangeError` outside it); a number is
an integer when it is integral and below 2^63, else a double; `Uint8Array` is a BLOB; null is NULL; a `Date` is its ISO text.

Reading (`Cell`): INTEGER is a `number`, or a `bigint` when beyond 2^53 (a lossless rule, so a
program never sees a rounded id); REAL is a `number`; TEXT a `string`; BLOB a `Uint8Array`; NULL null.

`query<T>` checks each row against `T` with the `JSON.parse<T>` validator (`vm/json.go`, schema
from `rowSchema<T>()`, library-only). `T` is an interface or object type of columns: `number`,
`bigint`, `string`, `boolean`, `Uint8Array`, `Date`, literals, `null` and unions of them, optional fields.
Arrays, tuples, nested objects and classes are compile errors, and so is a `Uint8Array` subclass
(`Buffer`, a user class): the check would accept a plain `Uint8Array`. Read a `Uint8Array` and wrap it
(`Buffer.from(row.data)`). `Date` is exact too: a subclass is a compile error (`Date` is final). Such errors are reported at the `query<T>` call in the user's file.
A result with the same column name twice is a `TDBC_TYPE` error when `T` asks for that column, and
`Row` throws on that column (the other columns still read); alias the columns.

| Target | Accepts |
|---|---|
| `number` | INTEGER within 2^53, REAL |
| `bigint` | any INTEGER (a REAL is refused, even 3.0) |
| `boolean` | the integers 0 and 1 (a REAL is refused, even 1.0) |
| `string`, `Uint8Array` | TEXT, BLOB |
| `Date` | TEXT parsed like `Date.parse` (unparseable: `TDBC_TYPE`, "expected a date (ISO text or epoch milliseconds), found text '...'"); INTEGER or REAL as epoch milliseconds |
| `T \| null`, optional `?` | NULL; an optional column may also be missing |

A missing column, a type mismatch and a surprise NULL throw `TdbcError` with code `TDBC_TYPE`:
`row 1, column "age": expected number | null, found string` and `row 0: missing column "age"`.
An extra column is ignored.

`lastInsertId` (of `run` and `db.lastInsertId()`) is a `number`, or a `bigint` past 2^53 like an
INTEGER cell. `Row.num` throws on such an integer; `Row.bigint` reads it.

`Row`: `get`, `str`, `num`, `bool`, `bigint`, `bytes`, `isNull`, `columns`, `has` and the nullable
`strOrNull`, `numOrNull`, `boolOrNull`, `bigintOrNull`, `bytesOrNull`, and `date` / `dateOrNull` (the `Date` rules above). A wrong type throws the same
`TDBC_TYPE` error naming the column.

## 4. Errors

`class TdbcError extends Error { code: string; sql: string }`. `code` is SQLite's primary result
name (`SQLITE_CONSTRAINT`, `SQLITE_ERROR`, `SQLITE_BUSY`, `SQLITE_RANGE` for a wrong parameter
count or name, `SQLITE_AUTH`...), or the layer's: `TDBC_TYPE`, `TDBC_CLOSED` (a closed connection
or statement), `TDBC_NO_DRIVER` (no driver for the scheme, or this build has no SQLite), `TDBC_PARAM`,
`TDBC_MULTIPLE_STATEMENTS` (more than one statement where one is expected), `TDBC_ERROR`. `message` is SQLite's text; `sql` the failing statement. Opening a file without the
grant throws `PermissionDenied`, as `fs` does.

## 5. SQLite driver

DSN: `sqlite:PATH`, `sqlite::memory:`, with `?mode=ro` (read only) or `?mode=rw` (the default,
which creates a missing file). A read-only open never creates the file. `ConnectOptions.readOnly`
is the same as `mode=ro`.

- **Build.** cgo, no Go module and no header, and **no link-time dependency on SQLite**: `vm/sqlite`
  declares the prototypes it uses as function pointers and resolves them once with
  `dlopen`/`dlsym` (`libsqlite3.so.0`, then `libsqlite3.so`; `libsqlite3.dylib` on macOS), linking
  only `-ldl` (`ponytail:` in the code). If the library or a symbol is missing, the binary still
  starts and `sqlite:` throws `TdbcError` (`TDBC_NO_DRIVER`, "sqlite driver unavailable: ...");
  `sqlite.Available()` is the same check. The
  tag `nosqlite`, or `CGO_ENABLED=0`, builds without it; `sqlite:` then throws `TdbcError`
  (`TDBC_NO_DRIVER`, "this tsv was built without the sqlite driver").
- **Threads.** A SQLite connection is not thread-safe. Each connection owns one goroutine and a
  FIFO of jobs, so its operations are serialized, in the order the fibers asked, and run off the
  scheduler thread; a slow query suspends only its fiber. A job sees Go values only; results are
  turned into VM values in the completion, on the scheduler's turn. Parameters are copied first.
  A pending operation counts as real I/O (`pendingIO`), so waiting for it is never reported as a
  deadlock.
- **Lifetime.** An open connection is a GC root (`Db.hold`) until `close()`. When the program ends,
  the VM interrupts the running statements, closes every connection and joins every goroutine.
- **Isolation.** SQL must not reach memory or files the permission gate did not see. The
  authorizer refuses `ATTACH` (also `VACUUM INTO`, which SQLite checks as an attach) and the
  functions `load_extension` and `fts3_tokenizer` (its two-argument form takes a raw C pointer);
  `SQLITE_LIMIT_ATTACHED` is 0, extension loading and the tokenizer registration are off, and
  `SQLITE_DBCONFIG_DEFENSIVE` is on (no `writable_schema`, no writes to shadow tables). Pragmas are
  an **allowlist** (`tsv_pragmas` in `vm/sqlite/sqlite_cgo.go`): `temp_store_directory`,
  `data_store_directory`, `writable_schema`, `trusted_schema` and every pragma not listed are
  refused with `SQLITE_AUTH`. The allowlist holds the tuning and introspection pragmas
  (`foreign_keys`, `journal_mode`, `synchronous`, `user_version`, `table_info`...).
- **File names.** The DSN path is passed to SQLite as the absolute path `Host.resolvePath` made,
  after the gate checked it. SQLite here is built with URI filenames, so a path that starts with
  `file:` would be a URI (`vfs=`, `immutable=1`, `file:/abs`); a relative `file:x` is made
  `<cwd>/file:x` before it gets there, and `Open` refuses any path that still starts with `file:`.
- **Side files.** SQLite creates `-journal`, `-wal` and `-shm` next to the database, and a
  temporary file in the system temp directory when it spills. The write grant must therefore
  cover the database's **directory** (`--allow-write=./data`), not only the file. `Db.open` enforces
  it (Security P2): a read-write open calls `CheckPath` for write on `<db>-journal`, `-wal` and
  `-shm`; a read-only open of a database whose header says WAL (bytes 18-19 are 2) needs write on
  `-wal` and `-shm` too (reading a WAL database creates them), else it is refused. A grant of one
  file works for `:memory:` and for read-only use of a non-WAL database.
- **Busy.** `busy_timeout` is 5000 ms. Pragmas such as `foreign_keys` or `journal_mode` are the
  program's to set with `exec`.

## 6. Permissions

Opening `sqlite:./app.db` calls `Host.CheckPath(false, path)` and, unless `mode=ro`,
`Host.CheckPath(true, path)`: the one gate, on the path after symlinks resolve. `:memory:` needs
nothing. `vm.NativePermissions("Db.open")` is `read` and `write`, an upper bound for `tsv permissions check`.
Manifest: `permissions.read` and `permissions.write` (docs/tooling/permissions.mdx).

## 7. Memory

A `query` fetches the result set whole; a cursor (section 17) reads it in blocks. The
set is built under a byte budget (Security P2): `Stmt.Run(params, names, maxBytes)` adds `RowBytes`
(32 bytes per cell plus text and blob lengths) per row and stops with `TDBC_TOO_LARGE` past the budget,
which is the smaller of the connection's `maxResultSize` (default 256 MiB, `Infinity` for none) and
`--max-memory` minus the live heap. The result that arrives is still checked with `fitsErr`. Bound a
large query with `limit` anyway.

## 8. Transactions and concurrency

One connection runs one statement at a time, in the order asked. `transaction()` and
`transactionOf()` calls on one connection are queued: a call made while another is running waits
for it, so two concurrent `transaction()` never interleave their `BEGIN` and `ROLLBACK`. A call made
through the `tx` handle of the running callback is nested (a savepoint). A call rolls back only a
transaction its own `BEGIN` opened. Plain queries from other fibers are **not** held back: while a
transaction is open they run inside it, as with PDO. `beginTransaction`/`commit`/`rollBack` are
not queued; do not mix them with `transaction()` from several fibers. `run` reports the rows the
statement changed (`total_changes` delta), so DDL and pragmas report 0.

## 9. Known gaps (for network drivers)

Left for later: the semantics of
`lastInsertId` for databases without a rowid (Postgres uses `RETURNING`, section 14). Transaction
options, batch, column types, timeouts and `Date` are stage 48 (sections 12 to 16).

## 10. SQL injection

Parameters (`?`, `:name`) and the `sql` tag are safe: the driver prepares the SQL text, then binds
the values, so a value never becomes SQL. Concatenating input into the text is the unsafe way:
`"... where name = '" + "x' or '1'='1" + "'"` returns every row.

- `exec(sql, params?)` runs exactly one statement; more is `TDBC_MULTIPLE_STATEMENTS` (the message
  points to `execScript`). `execScript(sql)` takes no params and is for fixed scripts (migrations),
  never for SQL built from input.
- `` sql`select * from users where name = ${name}` `` is a tagged template (spec/types.md, tagged
  templates) giving `SqlQuery { text: "... where name = ?", params: [name] }`, built by
  `export function sql(strings: string[], values: Param[]): SqlQuery` in `tdbc/core` (with `SqlQuery`
  and `Param` exported from `tdbc`). `query`, `queryOne`, `rows`, `run`, `exec` and `prepare` take
  `string | SqlQuery`; params passed next to a `SqlQuery` win over its own.
- Every `${}` is a value and becomes `?`; it must never sit inside a quoted SQL literal (`'${x}'`
  would become `'?'`).
- Identifiers (table and column names) cannot be parameters: validate them against an allowlist in
  code.

## 11. Query logging

`ConnectOptions` takes `debug`, `logger: QueryLogger`, `logParams` (default **false** since Security P2; `true` shows the values) and `clock`
(ms, default the host clock, `Tdbc.now`). Logging lives in `tdbc/core`, so every driver has it.

- `interface QueryLogger { log(entry: QueryLogEntry): void }`; `QueryLogEntry { kind, sql, params,
  durationMs, rows, error }`. `kind` is `exec`, `execScript`, `query`, `run`, `prepare`, `begin`,
  `commit`, `rollback` (also `ROLLBACK TO`), `savepoint`, `release` or `close` (a `string`: the
  language has no literal-union field worth the cost here). `params` is `[]` when none, a named
  parameter is `"name=value"`, and with `logParams: false` every entry is `"?"`. `rows` is rows
  returned (`query`) or changed (`run`, `exec`, `execScript`), `-1` otherwise. `error` is
  `"CODE: message"` or null.
- One entry per operation, including the `prepare` and the statement run that `exec`/`query` do
  inside, and the BEGIN/COMMIT/ROLLBACK/savepoints `transaction()` issues. A failure is logged and
  rethrown.
- `debug: true` installs a logger writing `[tdbc] 0.42ms query <sql> ["ana"] -> 1 row`, or
  `... ERROR CODE: message`, with `console.error`. `logger` wins over `debug`.
- The logger is synchronous. A throwing logger never fails the operation; the failure is printed once.
- No logger, no entry objects. `db.setLogger(logger | null, logParams?)` changes it later.

## 12. Stage 48: column types and error kinds

`RawResult.columnTypes?: ColumnType[]`, `"int" | "float" | "numeric" | "text" | "bool" | "bytes" |
"timestamp" | "json" | "uuid" | "unknown"`, optional (a driver that does not know leaves it out;
`Row.types()` then says `"unknown"`). SQLite gives the declared type of a plain column by its
affinity rules (`INT` is `int`, `CHAR/CLOB/TEXT` is `text`, `REAL/FLOA/DOUB` is `float`, plus `BOOL`,
`DATE/TIME`, `JSON`, `UUID`, `NUMERIC/DECIMAL`) and, for an expression or an untyped column, the storage
class of the first non-NULL value. `query<T>` and `st.all<T>` refuse (`TDBC_TYPE`) an `int` column that
arrives as a `number` beyond 2^53: the driver must return a `bigint` there (SQLite does already).

`TdbcError` gains `kind: DbErrorKind` (`"unique" | "foreignKey" | "notNull" | "check" | "deadlock" |
"serialization" | "timeout" | "connection" | "syntax" | "permission" | "canceled" | "other"`) and
`sqlState: string | null`, plus `detail: string | null` and `hint: string | null` (the extra
text a server sends with an error, as Postgres does; always `null` from SQLite); `code` is
unchanged. A driver passes them to the constructor
(`new TdbcError(msg, code, sql, kind, sqlState, detail, hint)`, every argument after `msg` optional); without `kind` the core derives it from `code`
(`TDBC_TIMEOUT`, `TDBC_CANCELED`, `TDBC_CLOSED`, else `"other"`). SQLite, from the extended result
code: `UNIQUE` and `PRIMARYKEY` are `unique`, `FOREIGNKEY`, `NOTNULL`, `CHECK`; `SQLITE_BUSY`,
`SQLITE_LOCKED` and `TDBC_TIMEOUT` are `timeout`; `SQLITE_AUTH`, `SQLITE_PERM`, `SQLITE_READONLY`
are `permission`; `SQLITE_CANTOPEN`, closed connections are `connection`; an `SQLITE_ERROR` while
compiling the SQL is `syntax`. SQLite has no SQLSTATE: the four integrity kinds report the
standard ones (`23505`, `23503`, `23502`, `23514`), the rest `null`. Natives set both fields
(`kindError.dbKind`, `Trap.DbKind`).

## 13. Stage 48: transaction options

`db.transaction(fn, { isolation?, readOnly? })` and `beginTransaction(options?)`; `isolation` is
`"read committed" | "repeatable read" | "serializable"`. Options apply to the outermost transaction;
on a savepoint they are `TDBC_UNSUPPORTED`. The core calls `DriverConnectionBase.beginWith(options)`
when an option is set (the driver's `begin()` otherwise); a driver without it refuses with
`TDBC_UNSUPPORTED` and nothing is opened.

SQLite: only `serializable` (its one isolation) is accepted, the others are `TDBC_UNSUPPORTED`.
`readOnly` is `BEGIN` plus `PRAGMA query_only = ON` plus a check, in the binding, that every
statement is read-only (`sqlite3_stmt_readonly`), so SQL that turns the pragma off still cannot
write; the error is `SQLITE_READONLY` (kind `permission`). `COMMIT`/`ROLLBACK` switch it off. As
section 8 says, plain queries of other fibers run inside the transaction, so they are read-only too.

## 14. Stage 48: batch and RETURNING

`st.runBatch(rows: Params[], options?)` and `db.batch(sql, rows, options?)` resolve to the rows each
row changed, all or nothing: a transaction (a savepoint inside one) around a loop in the core, or
one trip when the driver's statement has `supportsBatch()` and `runBatch`. Not queued like
`transaction()` (section 8). No rows: `[]`.

`db.run(sql, params, { returning: ["id", "name"] })` appends `RETURNING "id", "name"` (names are
identifiers or `*`, quoted; anything else is `TDBC_PARAM`) after trailing `;` and blanks, and
`RunResult.generated: Row[]` holds the rows. A statement that already says `RETURNING` fills
`generated` too (`[]` otherwise). It needs `DriverConnectionBase.supportsReturning()`; SQLite says
yes from 3.35 (`Db.version`), else `TDBC_UNSUPPORTED`.

## 15. Stage 48: Result, timeouts and cancellation

`tryQuery<T>`, `tryQueryOne<T>` and `tryRun` return `Result<..., TdbcError>` (globals `Ok`/`Err`,
usable with `?` and `match`); only a `TdbcError` is caught (an `AbortError` from your own code is
thrown).

`query`, `queryOne`, `rows`, `exec`, `run`, `batch` and the statement methods take a last argument
`{ signal?: AbortSignal, timeoutMs?: number }`. `ConnectOptions.queryTimeoutMs` is the default
`timeoutMs`; `connectTimeoutMs` is validated and is for network drivers (SQLite opens a file).
SQLite: each call has a token; the connection goroutine records which token runs, and `Db.interrupt`
calls `sqlite3_interrupt` only when it is the running one (a statement queued behind it, or one that
starts later, is never hit); a token canceled while queued does not start. A `signal` abort throws
`TdbcError` `TDBC_CANCELED` (kind `canceled`); an expired `timeoutMs`, `TDBC_TIMEOUT` (kind
`timeout`). `timeoutMs` cannot lift `statementTimeout`: the shorter wins. An already aborted signal
throws before the statement is prepared to run. Maximum result size, heap limits and the
program-end interrupt are unchanged. A driver that does not override `supportsOptions()` refuses an
explicit `signal`/`timeoutMs` with `TDBC_UNSUPPORTED` and ignores the default `queryTimeoutMs`.

## 16. Stage 48: the optional driver interface and `Date`

Optional members cannot be declared on an interface, and the checker devirtualizes a method no
known subclass overrides (the driver is compiled after the core). So a driver extends
`DriverConnectionBase` and `DriverStatementBase` (they implement `DriverConnection` and
`DriverStatement`; interface methods are `override`) and overrides what it supports:
`beginWith`, `supportsDate`, `supportsReturning`; `supportsOptions`/`runWith`,
`supportsBatch`/`runBatch`. The core reaches them through the abstract roots
`DriverConnectionExt`/`DriverStatementExt` with `instanceof`. A driver that implements only the
interfaces (`examples/tdbc/fake.test.tsv`) works unchanged. `examples/tdbc/driver_ext.test.tsv`
has both kinds.

`Date`: when `supportsDate()` is true (and `supportsOptions()`), `runWith` receives `Date`
values as they are; otherwise the core binds the ISO text as before. SQLite does not: it keeps the
ISO 8601 text (`toISOString`), which reads back as `Date`.

## 17. Stage 49: cursors and fetchSize

`db.stream<T>(sql, params?, { fetchSize?, signal?, timeoutMs? })` returns a lazy `AsyncSeq<T>`
(`tsv:seq`): each iteration prepares the statement, opens a cursor, yields the rows and, however the
iteration ends (end, `break`, error), closes the cursor and the statement. `st.cursor<T>(params?,
options?)` resolves to a `Cursor<T>`: an `AsyncIterable<T>` and `AsyncDisposable` (`await using`), with
`nextBlock(): Promise<T[]>` and `close()`. `fetchSize` is an integer >= 1 (default 500); anything else
is `TDBC_ERROR`. `Statement.iterate` is `cursor` plus a `for await`.

Blocks: `nextBlock` returns up to `fetchSize` rows, each checked against `T` (`TDBC_TYPE` as in
`query`); fewer than `fetchSize` is the last block and closes the cursor; a closed cursor gives `[]`.
An error closes the cursor. `signal` is checked before each block (`TDBC_CANCELED`) and interrupts a
block in flight; `timeoutMs` (default `queryTimeoutMs`) bounds each block, not the whole read.
`maxResultSize` and `--max-memory` apply to each block: a cursor reads a result far larger than the
budget as long as every block fits. The logger sees one `cursor` entry (open) and one `fetch` per block.

Driver: `DriverStatementBase` has `supportsCursor()` (false) and `open(values, names, fetchSize,
options): Promise<DriverCursor>`; `DriverCursor { fetch(n): Promise<RawResult>; close(): Promise<void> }`
(fewer than `n` rows: the end; `close` is called once). A driver without it (`fake.test.tsv`) is run
whole and paged from memory by the core, so the API is the same, only the memory is not saved.

SQLite: `sqlite3_step` in blocks on the connection's goroutine (`Db.cursorOpen`, `Db.cursorFetch`,
`Db.cursorClose`; `Stmt.OpenCursor/Fetch/CloseCursor`). The cursor is the statement: **a statement with
an open cursor is busy**, running it or opening another cursor on it is `TDBC_BUSY` (so `db.stream`
prepares its own). The connection is **not** locked: other statements of the connection run between
blocks (SQLite interleaves them), which allows updating while reading; whether a write to the table being
read shows up in the cursor is undefined (SQLite's rule). An open cursor holds a read lock on the
database file, so close it promptly (a writer on another connection waits, `SQLITE_BUSY`), and a
`ROLLBACK` of the transaction it reads in aborts it (the next block fails). Closing the connection
finalizes its cursors; a cursor never closed lives until its connection closes or the program ends
(`stopDB` joins every connection), like a statement.

## 18. Stage 50: connection pool

`TDBC.pool(dsn, options?)` returns a `Pool` at once (no connection is opened yet; connections open on
demand). `PoolOptions` is `ConnectOptions` plus: `max` (default 10), `min` (default 0), `idleTimeoutMs`
and `maxLifetimeMs` (0: none), `acquireTimeoutMs` (0: wait for ever), `validate` (`"ping"`, the default, or
`"none"`). Bad values are `TDBC_ERROR`.

`Pool` has the read and write API of `Connection`: `exec`, `execScript`, `run`, `batch`, `query`,
`queryOne`, `rows`, `try*`, `stream` and `transaction`. Each call borrows a connection and returns it;
`transaction(fn, options)` and `stream` keep one connection until they end. There is no shared `Queryable`
type: the language has no generic methods in interfaces (nor abstract ones), so `Pool`, `PooledConnection`
and `Connection` just have the same method names. `prepare` is only on `PooledConnection`.

`acquire(signal?)` returns a `PooledConnection` (the same API plus `prepare`, `beginTransaction`,
`commit`, `rollBack`, `connection`), returned with `release()` or `await using`; afterwards its calls are
`TDBC_CLOSED`. `withConnection(fn, signal?)` borrows around `fn`. `stats()` is `{ max, open, idle, inUse,
waiting }`. `close()` closes the idle connections now and the lent ones when they come back; later
`acquire` is `TDBC_CLOSED`.

Waiting: a `Semaphore` of `max` permits, so waiters are served in order. `acquireTimeoutMs` ends the wait
with a `TdbcError` `TDBC_TIMEOUT` (kind `timeout`); a `signal` abort rejects with its reason; either leaves the line.

State: a connection returned inside a transaction is rolled back before it goes idle; one whose last error
was kind `connection` (or whose rollback fails) is closed, not reused. With `validate: "ping"` an idle
connection runs `select 1` before it is lent, and a failing one is replaced.

No timers: `idleTimeoutMs` (closing idle connections above `min`) and `maxLifetimeMs` are checked when a
connection is borrowed or returned, so a pool never keeps the program alive and never needs closing to
let it end. The cost is that an idle pool holds its connections until the next use or `close()`. `min`
is the floor idle eviction respects, not a warm-up.

DI: a pool is a plain object; register it as a singleton, e.g. `container.register(Pool, () =>
TDBC.pool(env.DB_URL, { max: 10 }))`, and give `scoped` code `pool.acquire()` in the scope's `asyncDispose`.

SQLite: works over a file, but several writers on one file contend (`SQLITE_BUSY` after the 5 s
`busy_timeout`; prefer `journal_mode = WAL` set once, and short transactions). `sqlite::memory:` with
`max` above 1 is `TDBC_UNSUPPORTED` at `TDBC.pool`: each connection would be its own empty database; with
`max: 1` it works (one connection, kept).

## 19. Stage 51: schema metadata

`db.meta` (also `pool.meta` and `pooledConnection.meta`) is a `Meta`: `tables()`, `columns(table)`,
`primaryKey(table)`, `indexes(table)`, `foreignKeys(table)` and `serverVersion()`. Types: `TableInfo
{ name, kind: "table" | "view" }`; `ColumnInfo { name, declaredType, type: ColumnType, nullable, default: string | null,
primaryKey }` (`primaryKey` is the 1-based position in the key, 0 for none; a primary key column is not
`nullable`; `default` is the DEFAULT expression as SQL text); `IndexInfo { name, unique, columns, origin:
"create" | "unique" | "primaryKey" }`; `ForeignKeyInfo { columns, refTable, refColumns, onUpdate, onDelete }`.
`primaryKey` is derived from `columns`, in key order.

Driver: `DriverConnectionBase.supportsMeta()` (false) and `metaTables`, `metaColumns`, `metaIndexes`,
`metaForeignKeys`, `metaVersion`; a driver without them (or that only implements the interface) gets
`TDBC_UNSUPPORTED`. A missing table or view is `TDBC_NOT_FOUND` (lookup ignores case, as SQLite does); an empty
name or one with NUL is `TDBC_PARAM`. A pool runs the call on a borrowed connection.

SQLite: `sqlite_master` (engine tables `sqlite_*` are left out) and the table-valued pragma functions
`pragma_table_info(?)`, `pragma_index_list(?)`, `pragma_index_info(?)`, `pragma_foreign_key_list(?)`. The table name
is a bound value, never SQL text, and is first checked to exist. The pragma allowlist of the binding did not
change (the functions are read-only). `references t` with no column gives the primary key of `t` in `refColumns`.
`serverVersion()` is the library version (`3.45.1`). An expression in an index shows as `(expression)`. Only the
main database is described (ATTACH is refused). Migrations (`tsv:tdbc/migrate`) are the next step.
