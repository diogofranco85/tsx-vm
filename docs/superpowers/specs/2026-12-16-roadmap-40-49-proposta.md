# Proposta de etapas 40 a 49: TDBC 2, `using`, concorrência estruturada, channels, records e `Seq<T>`

Estado: **proposta**, para o dono decidir. Nada aqui foi implementado.

No roadmap (`docs/roadmap.mdx`, `AGENTS.md`) estas etapas viraram **42 a 51** (some 2 a cada número daqui), porque 40 (compatibilidade com o Node) e 41 (sintaxe do TS) já estavam ocupadas. A lacuna L10 (`-tags nosqlite`) já foi corrigida em `9d98cc9`.

Base: `main` em `5afe6de` (2026-12-16).

Cada item foi conferido contra o código (`spec/`, `compiler/`, `stdlib/modules/`) e contra o
binário: os trechos marcados com ✅ rodaram com `tsv run` nessa base; os marcados com 🆕 são
sintaxe ou API nova que esta proposta introduz.

## 1. O que já existe (e muda o tamanho da proposta)

Boa parte das ideias de JDBC, Kotlin e Go já está na linguagem. A proposta só cobre o que falta.

| Ideia | Já existe | Onde |
|---|---|---|
| `PreparedStatement` | `db.prepare(sql)` → `Statement`, reusável com `st.run/all/one(params)`; parâmetros `?` e `:nome`; tag `` sql`...` `` | `spec/tdbc.md` §1, §10 |
| `query<T>` tipado | `db.query<T>(sql, params)` valida cada linha contra `T` | `spec/tdbc.md` §3 |
| Transações e savepoints | `transaction(fn)`, `transactionOf<R>(fn)`, `beginTransaction/commit/rollBack`; aninhada vira savepoint | `spec/tdbc.md` §1, §8 |
| `Driver` + URL | `TDBC.connect(dsn)` despacha pelo esquema (`sqlite:`); `TDBC.registerDriver` | `spec/tdbc.md` §2 |
| `getGeneratedKeys` | `run()` devolve `{ changes, lastInsertId }` (só SQLite; Postgres pedirá `RETURNING`) | `spec/tdbc.md` §1, §9 |
| Virtual threads | **fibers** com scheduler cooperativo; `await` suspende só a fiber | `spec/concurrency.md` §1-3 |
| Channels e `select` | `new Channel<T>(cap)`, `send/receive/close`, `for await`, `select([ch.recv(), ch.sendCase(v), after(ms)])` com resultado discriminado | `spec/concurrency.md` §14 |
| Concorrência estruturada | `taskGroup(async (g) => { g.spawn((signal) => ...) })`: espera todos, cancela irmãos, relança o primeiro erro | `spec/concurrency.md` §15 |
| Cancelamento | `AbortController`, `AbortSignal.timeout/any`, `sleep(ms, signal)` | `spec/concurrency.md` §13 |
| Liberação garantida | `defer expr` e `defer { await x.close() }` (LIFO, por bloco) | `spec/types.md` §17 |
| Sequências | generators sync e async, `Iterable<T>` por `iterator()` | `spec/concurrency.md` §12, `stdlib/modules/iter.tsv` |

Conferido no binário ✅:

```ts
// concorrência estruturada de hoje: valor por variável capturada, erro cancela o irmão
let u: string | null = null
let p: number | null = null
await taskGroup(async (g) => {
  g.spawn(async (signal) => { u = await user(id, signal) })
  g.spawn(async (signal) => { p = await posts(id, signal) })   // lança: user é cancelado
})

// defer com await, já serve de "using" manual
async function f(): Promise<void> {
  const c = await TDBC.connect("sqlite::memory:")
  defer { await c.close() }
}

// select hoje exige o argumento de tipo em after
const r = await select<number>([ch.recv(), after<number>(5)])   // after(5) é erro de inferência
```

E uma `Seq<T>` preguiçosa já pode ser escrita **como biblioteca**, sem mudar o compilador ✅
(classe `final` com métodos genéricos e generators; `nat()` infinito, só 3 elementos avaliados):

```ts
const t = Seq.from(nat()).where((x) => x % 2 === 0).map((x) => x * 10).take(3).toArray()   // [0, 20, 40]
```

## 2. Lacunas encontradas

| # | Lacuna | Evidência |
|---|---|---|
| L1 | O checker não infere argumento de tipo a partir de arrow `async` | `spec/tdbc.md` §1 (por isso existe `transactionOf<R>`) |
| L2 | `after(ms)` dentro de `select([...])` não infere `T` pelo contexto | ✅ erro `cannot infer type argument "T" of "after"` |
| L3 | Sem extensões genéricas (`extension<T> T[]`) nem traits genéricos | `spec/decisions.md`, "Stages not completed"; ✅ erro de parse |
| L4 | Default de parâmetro só aceita literal (`y = this.y` é erro) | ✅ `a default value must be a literal` |
| L5 | `spawn` não devolve valor; `taskGroup` devolve `void` | `stdlib/modules/flow.tsv:567,611` |
| L6 | Sem `using`; `defer` cobre o caso, mas cada recurso repete `defer { await x.close() }` | `spec/types.md` §17; decisão D-21 recusou `await using` por falta de `Symbol.asyncDispose` |
| L7 | `Map`/`Set` comparam objetos por identidade; `{ ...p, y: 5 }` sobre classe vira objeto anônimo | `spec/types.md` §13; ✅ |
| L8 | TDBC: resultado sempre inteiro na memória; sem isolamento, batch, pool, timeout, metadados, tipo de coluna; erro só com `code` | `spec/tdbc.md` §7, §9 |
| L9 | Etapas 31 (primitivas binárias/TLS) e 32 (Postgres) ainda não começaram | sem `readUInt32BE`, `startTls`, `pbkdf2` em `stdlib/` e `vm/` |
| L10 | `go build -tags nosqlite` quebra: `vm/sqlite/types.go:79: undefined: itoa` | ✅ (fora do escopo; corrigir à parte) |

Conflito de nome: `scope` já é o escopo de DI (`container.scope("request", ...)`). Por isso a
concorrência estruturada continua com o nome `taskGroup`, em vez do `scope(...)` dos esboços.

## 3. Linhas propostas para `docs/roadmap.mdx`

| # | Etapa | Estado |
|---|---|---|
| 40 | Inferência que falta: argumento de tipo a partir de arrow `async` e do contexto de array (`after(ms)` em `select`), extensões genéricas | proposta |
| 41 | `using` e `await using` sobre `Disposable`/`AsyncDisposable`, `DisposableStack`, adoção na stdlib (TDBC, `net`, `fs`) | proposta |
| 42 | Concorrência estruturada completa: `taskGroup` com valor, `g.async<T>` → `Task<T>`, `withTimeout`, supervisão, `using` de tarefas | proposta |
| 43 | Channels estilo CSP: `ChannelReader`/`ChannelWriter`, `Channel.bounded/unbounded/rendezvous`, `produce`, `Mutex`/`Semaphore`, pipelines | proposta |
| 44 | `record`: classes de dados imutáveis com `equals`, `hashCode`, `toString` e `copy(campo: v)`; `Map`/`Set` por valor | proposta |
| 45 | `Seq<T>` e `AsyncSeq<T>` (LINQ): sequências preguiçosas sobre qualquer iterável | proposta |
| 46 | TDBC 2: isolamento e `readOnly` em transações, batch, `RETURNING`/chaves geradas, tipo de coluna, categorias de erro (`SQLSTATE`), `Result`, timeout e `AbortSignal` | proposta |
| 47 | TDBC: cursores e `fetchSize` (`db.stream<T>` → `AsyncSeq<T>`) | proposta |
| 48 | TDBC: pool de conexões na stdlib (`TDBC.pool`) | proposta |
| 49 | TDBC: metadados (`db.meta`: tabelas, colunas, índices, chaves) e base para migrations | proposta |

### Ordem e dependências

```
40 ──► 41 ──► 42 ──► 43
 │      │      │
 │      │      └──────────────► 48 ──► 27 (marco CRUD)
 │      ▼                        ▲
 └────► 45 ──────────► 47 ───────┤
        ▲               ▲        │
 44 ────┘ (distinct/    │        │
          groupBy)      │        │
 31 ──► 32 ──► 46 ──────┴────────┘
                └──► 49
```

- **40 primeiro**: tira o `transactionOf<R>`, deixa `taskGroup` devolver valor (42) e dá
  `extension<T> Iterable<T> { seq() }` para a 45. Sem ela, 42 e 45 funcionam com argumento de tipo
  explícito, só ficam mais verbosas.
- **31 → 32** continuam como estão; 46-49 dependem do Postgres para fazer sentido (SQLite não tem
  rede, isolamento real nem cursor de servidor).
- **27 (CRUD real)** ganha muito com 41 (`using` na conexão), 46 (erros de unique) e 48 (pool).
  Sugestão: rodar 27 depois de 48, ou aceitar que a 27 use uma conexão só.
- **44 × 38**: a etapa 38 (decorators estilo Lombok) se sobrepõe a `record` em `@Value`,
  `@Data` e `@EqualsAndHashCode`. Como decorators só anexam metadados (etapa 18) e não geram
  código, `record` como construção da linguagem é o caminho sólido; a 38 ficaria com o resto
  (`@Builder`, `@Slf4j`...). Decisão do dono.

## 4. Etapas no formato de `spec/decisions.md`

### Stage 40: inferência que falta

| Topic | Scope |
|---|---|
| Arrow `async` | inferir `R` em `f<R>(fn: (...) => Promise<R>)` pelo tipo de retorno da arrow `async`, como já acontece com arrow síncrona. `transactionOf<R>` vira alias de `transaction`, que passa a devolver `Promise<R>` |
| Contexto de array | um elemento genérico sem argumento (`after(ms)`) pega `T` do tipo esperado do array (`Case<T>[]` de `select<T>`) |
| Extensões genéricas | `extension<T> T[] { ... }` e `extension<T> Iterable<T> { ... }`, monomorfizadas como funções genéricas (`ext$...`). Gramática: `extensionDecl = "extension" [ typeParamList ] type "{" { methodDef } "}"` 🆕 |
| Fora | traits genéricos e defaults em classes genéricas (outra etapa) |
| Bytecode | nenhuma mudança |

### Stage 41: `using` e `await using`

```ts
async function handler(id: number): Promise<User | null> {
  await using db = await TDBC.connect(env.DB_URL)          // 🆕
  using st = await db.prepare("select * from users where id = ?")   // erro: Statement é AsyncDisposable
  await using st2 = await db.prepare("select * from users where id = ?")
  return await st2.one<User>([id])
}
```

| Topic | Scope |
|---|---|
| Sintaxe | `using x = e` e `await using x = e` 🆕, forma do TC39 (Stage 3, já no TS 5.2). `using` é **contextual**, como `defer`: só é palavra-chave seguida de identificador e `=` (`const using = 1` continua válido ✅) |
| Protocolo | sem `Symbol`: método **`dispose(): void`** e **`asyncDispose(): Promise<void>`**, reconhecidos estruturalmente como `iterator()` (`spec/types.md` §17). Interfaces `Disposable` e `AsyncDisposable` globais em `tsv:flow` |
| Semântica | açúcar sobre `defer`: `using x = e` vira `const x = e; defer { if (x !== null) { x.dispose() } }`; `await using` faz `defer { await x.asyncDispose() }`. LIFO, por bloco, roda em `return`, `throw`, `break`. `null` é aceito e ignorado (como no TC39) |
| Erros | `using` sobre tipo sem `dispose()` é erro de compilação; `using` de `AsyncDisposable` sem `await` também. Erro no `dispose` durante um `throw`: **pergunta ao dono** (TC39 usa `SuppressedError`; a alternativa é manter o primeiro erro, como o `taskGroup`) |
| `DisposableStack` / `AsyncDisposableStack` | `stack.use(x)`, `stack.defer(fn)`, `stack.move()`, para recursos condicionais ou num laço |
| Adoção | `Connection`, `Statement`, cursor (47), `Pool` e `PooledConnection` (48), `Socket`, `Server`, handles de `fs/promises`, `AbortSignal` derivado de `any` (`detach`), `Task` (42) |
| Bytecode | nenhuma mudança (reusa `finally`) |
| Decisão a registrar | revisa a nota D-21 "not `await using`, which needs `Symbol.asyncDispose`": o método nomeado resolve o problema do `Symbol` |

### Stage 42: concorrência estruturada completa

```ts
const perfil = await taskGroup(async (g) => {        // 🆕 devolve o valor do corpo
  const user  = g.async((signal) => api.user(id, signal))    // 🆕 Task<User>
  const posts = g.async((signal) => api.posts(id, signal))   // Task<Post[]>
  return { user: await user, posts: await posts }
})

const r = await withTimeout(2000, async (signal) => fetchAll(signal))   // 🆕 TimeoutError ao estourar
```

| Topic | Scope |
|---|---|
| `taskGroup<R>` | passa a devolver `Promise<R>`, o valor do corpo, depois de todas as filhas acabarem (precisa da 40; antes dela, `taskGroup<R>` explícito) |
| `g.async<T>(fn)` → `Task<T>` | o `Deferred`/`async` do Kotlin. `Task<T>` é aguardável (`await t`), tem `cancel(reason?)`, `signal`, `done`. Falha cancela o grupo, como `spawn`. `spawn` continua (o `launch` do Kotlin) |
| Aguardar um `Task` | `Task<T>` expõe `promise: Promise<T>` ou o checker aceita `await` sobre ele: **pergunta ao dono** (o segundo exige um protocolo "awaitable"; o primeiro não muda nada no checker) |
| `withTimeout<R>(ms, fn)` | `taskGroup` com `AbortSignal.timeout(ms)`; lança `TimeoutError`. `withTimeoutOrNull` devolve `null` |
| Supervisão | `supervisedGroup` (o `supervisorScope`): falha de uma filha não cancela as outras; erros coletados em `g.errors()` |
| Ligação com 41 | `await using g = taskGroupHandle()` para grupos com vida de objeto (servidor, worker) |
| Fiber context | filhos herdam o contexto (escopo DI), como hoje |
| Deadlock | o relatório (`spec/concurrency.md` §7) passa a nomear o grupo: `fiber #3 in taskGroup at main.tsv:4` |
| Bytecode | nenhuma mudança esperada (tudo em `flow.tsv`) |

### Stage 43: channels estilo CSP

```ts
const jobs = Channel.bounded<Job>(100)                 // 🆕 também new Channel<Job>(100) ✅
const results: ChannelReader<Out> = produce<Out>(async (out) => {   // 🆕
  for await (const j of jobs.reader) { await out.send(await work(j)) }
})
```

| Topic | Scope |
|---|---|
| Direção | `ch.reader: ChannelReader<T>` (`receive`, `tryReceive`, `recv()`, `for await`) e `ch.writer: ChannelWriter<T>` (`send`, `trySend`, `sendCase`, `close`). O tipo impede um consumidor de fechar o canal |
| Construtores | `Channel.bounded<T>(n)`, `Channel.unbounded<T>()`, `Channel.rendezvous<T>()` (= capacidade 0); `new Channel<T>(n)` continua |
| `produce<T>(fn, cap?)` | roda `fn` numa filha do grupo atual e devolve o leitor; fecha o canal ao terminar, propaga o erro ao leitor |
| Pipelines | `fanOut(reader, n, fn)`, `fanIn(readers)`, `ChannelReader<T>.seq(): AsyncSeq<T>` (com a 45) |
| Sincronização | `Mutex` (`lock`/`withLock`, `using` com 41) e `Semaphore(n)` (`acquire`/`release`/`withPermit`); a 48 usa o semáforo |
| `select` | `after(ms)` sem argumento de tipo (40). `select` continua API, não sintaxe (decisão D-21) |
| Receber `null` | `receive()` em `Channel<T \| null>` não distingue `null` do fim: propor `receiveResult(): Promise<IteratorResult<T, null>>` |
| Bytecode | nenhuma mudança |

### Stage 44: `record`

```ts
record Point(x: number, y: number)                      // 🆕
record User(id: number, name: string, email: string | null) {
  label(): string { return `${this.name} <${this.email ?? "-"}>` }
}

const p = new Point(1, 2)          // construtor posicional; Point(1, 2) sem new: pergunta ao dono
const q = p.copy(y: 5)             // 🆕 só os campos nomeados mudam (argumentos nomeados ✅ já existem)
p.equals(new Point(1, 2))          // true
p === new Point(1, 2)              // false: === é sempre identidade (spec/types.md, operadores)
match (p) { when Point { x: 0, y }: y; default: p.x }   // padrão de classe ✅ já existe
```

| Topic | Scope |
|---|---|
| Sintaxe | `record Nome[<T>](campo: Tipo, ...) [implements I] [{ métodos }]` 🆕, no topo do módulo, `export` opcional. Segue a forma das variantes de `enum` (`Circle(r: number)`, etapa 20). `record` é **contextual**: só é palavra-chave seguida de identificador e `(` (há método chamado `record` em `examples/di.tsv`) |
| O que gera | classe `final`, campos `readonly`, construtor posicional (aceita argumentos nomeados), `equals(o: Nome): boolean` (campo a campo, `equals` recursivo em records, `===` no resto), `hashCode(): number`, `toString()`, `copy(...)` |
| `copy` | parâmetros opcionais com o valor atual como padrão. Hoje um padrão só pode ser literal (L4); o compilador preenche os omitidos com `this.campo` só aqui, sem abrir a regra geral |
| Imutabilidade | rasa, como `readonly` (etapa 20). Campo array é `readonly T[]` |
| Herança | record não estende classe nem é estendido; pode `implements` interfaces e traits |
| `Map`/`Set` | **pergunta ao dono**: com `K` record, `Map<K, V>` e `Set<K>` usam `equals`/`hashCode` (resolvido na monomorfização, sem custo para os outros tipos) ou continuam por identidade e ganham `HashMap<K, V>` à parte |
| JSON e TDBC | `JSON.parse<P>` e `query<P>` aceitam um record (hoje classes são recusadas): os campos são conhecidos e o construtor é total |
| `console.log` | `Point { x: 1, y: 2 }` |
| Bytecode | nenhuma mudança esperada (classe comum) |

### Stage 45: `Seq<T>` e `AsyncSeq<T>` (LINQ)

```ts
const top = users.seq()                                  // 🆕 em Array, Map, Set e (com 40) qualquer Iterable
  .where((u) => u.active)
  .orderByDescending((u) => u.score)
  .take(10)
  .map((u) => u.name)
  .toArray()

for await (const row of db.stream<User>("select * from users").where((u) => u.age > 18)) { ... }  // 47
```

| Topic | Scope |
|---|---|
| Forma | `final class Seq<T> implements Iterable<T>` em `tsv:seq` (global como `Map`). Métodos genéricos não virtuais, que a linguagem já aceita; a prova está na seção 1 ✅ |
| Entradas | `Seq.from(iterable)`, `Seq.of(...xs)`, `Seq.range(start, count)`, `Seq.repeat(x, n)`, `Seq.generate(fn)`; `xs.seq()` em `Array`, `Map`, `Set`, `string` |
| Nomes | os do JS (`map`, `filter`, `flatMap`, `reduce`, `some`, `every`, `find`) como nomes principais, para seguir "API igual à do JS". Os do LINQ (`where`, `select`, `selectMany`, `aggregate`, `any`, `all`, `first`) como aliases: **pergunta ao dono** se ficam |
| Preguiçosos | `map`, `filter`, `flatMap`, `take`, `skip`, `takeWhile`, `skipWhile`, `distinct`, `distinctBy`, `concat`, `zip`, `chunk(n)`, `window(n)`, `withIndex` |
| Com buffer | `orderBy`/`orderByDescending`/`thenBy` (sort estável), `groupBy` → `Seq<Grouping<K, T>>`, `join`/`groupJoin`, `reverse` |
| Terminais | `toArray`, `toMap(k, v)`, `toSet`, `first`/`firstOrNull`, `single`, `count`, `sum(sel)`, `average(sel)`, `min/maxBy`, `reduce`, `forEach`, `join(sep)` |
| `sum` sem seletor | `Seq<number>.sum()` exige método só para `T = number`; sem traits genéricos fica `sum((x) => x)`. Com a 40, `extension Seq<number> { sum() }` resolve |
| Igualdade | `distinct`/`groupBy` usam a igualdade de `Map`; com records (44) agrupam por valor |
| `AsyncSeq<T>` | o mesmo sobre `AsyncIterable<T>`, com seletores `async` e `mapConcurrent(n, fn)` (usa 42). Entradas: channels (43), `Body`, `Socket`, cursores (47) |
| Pipe | funciona com o `\|>` existente: `xs \|> Seq.from(%).take(3)` |
| Bytecode | nenhuma mudança; biblioteca em TSV (`AGENTS.md`: o que dá para escrever na linguagem deve ser) |
| Medida | um bench em `bench/` comparando `seq()` com `map/filter` encadeados em arrays |

### Stage 46: TDBC 2

| Topic | Scope |
|---|---|
| Opções de transação | `db.transaction(fn, { isolation: "read committed" \| "repeatable read" \| "serializable", readOnly?: boolean })`; `DriverConnection.begin(options)`. SQLite aceita `serializable` e `readOnly`, e recusa o resto com `TDBC_UNSUPPORTED` |
| Batch | `st.runBatch(rows: Params[]): Promise<number[]>` e `db.batch(sql, rows)`: uma ida ao servidor no Postgres (vários `Bind/Execute` antes de um `Sync`); no SQLite, laço dentro de uma transação |
| Chaves geradas | `db.run(sql, params, { returning: ["id"] })` → `RunResult.generated: Row[]`; no Postgres acrescenta `RETURNING`; `lastInsertId` continua para SQLite |
| Tipo de coluna | `RawResult.columnTypes: ColumnType[]` (`"int" \| "float" \| "numeric" \| "text" \| "bool" \| "bytes" \| "timestamp" \| "json" \| "uuid" \| "unknown"`); `query<T>` usa para recusar `int8` lido como `number` acima de 2^53 |
| Erros | `TdbcError` ganha `kind: DbErrorKind` (`"unique" \| "foreignKey" \| "notNull" \| "check" \| "deadlock" \| "serialization" \| "timeout" \| "connection" \| "syntax" \| "permission" \| "other"`) e `sqlState: string \| null`. `code` continua. Narrowing com `match (e.kind)` ou `e.kind === "unique"` |
| `Result` | `db.tryQuery<T>(...)`, `tryRun`, `tryQueryOne` → `Result<T[], TdbcError>` (módulo `tsv:result`, etapa 20), para usar com `?` e `match` |
| Timeout e cancelamento | `{ signal?: AbortSignal, timeoutMs?: number }` em `query/run/exec/stream`; `ConnectOptions.connectTimeoutMs`, `queryTimeoutMs` padrão. Postgres: `CancelRequest`; SQLite: `sqlite3_interrupt` (já usado no fim do programa) |
| Interface do driver | as mudanças acima alteram `DriverConnection`/`DriverStatement`: métodos novos opcionais com padrão no núcleo (`begin(options)` cai para `begin()` quando o driver só sabe isso), para não quebrar o driver falso de `examples/tdbc/fake.test.tsv` |
| `Date` nativo | o núcleo passa `Date` ao driver quando ele declara `supportsDate`; Postgres liga como `timestamptz` |
| Depende de | 32 (Postgres); 40 para `transaction` devolver valor |

### Stage 47: cursores e `fetchSize`

| Topic | Scope |
|---|---|
| API | `db.stream<T>(sql, params?, { fetchSize: 500, signal? })` → `AsyncSeq<T>` (45); `st.cursor<T>(params)` → `Cursor<T>`, `AsyncIterable<T>` e `AsyncDisposable` (41) |
| Driver | `DriverStatement.open(values, names, fetchSize)` → `DriverCursor { fetch(n): Promise<RawResult>; close() }` |
| Postgres | portal nomeado + `Execute` com limite de linhas, dentro de transação (fora dela, o núcleo abre uma) |
| SQLite | `sqlite3_step` em blocos de `fetchSize`, no goroutine da conexão; a conexão fica ocupada até `close` (documentar) |
| Memória | o orçamento de `maxResultSize` (`spec/tdbc.md` §7) passa a valer por bloco; `iterate` atual vira atalho de `cursor` |
| Fechamento | `for await` que sai cedo chama `close()` (já é assim com iteradores, `spec/types.md` §17); `await using` cobre o uso manual |
| Depende de | 41, 45, 32 |

### Stage 48: pool de conexões

```ts
const pool = TDBC.pool(env.DB_URL, { max: 10, idleTimeoutMs: 30000, acquireTimeoutMs: 5000 })   // 🆕
const users = await pool.query<User>("select * from users")      // pega, usa, devolve
await pool.transaction(async (tx) => { ... })                     // a transação fica presa a uma conexão
{
  await using conn = await pool.acquire()                         // devolvida ao sair do bloco
}
```

| Topic | Scope |
|---|---|
| API | `TDBC.pool(dsn, options)` → `Pool` com a mesma API de leitura e escrita de `Connection` (interface `Queryable` comum), mais `acquire()`, `withConnection(fn)`, `stats()`, `close()` |
| Opções | `min`, `max`, `idleTimeoutMs`, `maxLifetimeMs`, `acquireTimeoutMs`, `validate: "ping" \| "none"` |
| Espera | fila FIFO de fibers sobre `Semaphore` (43); `acquireTimeoutMs` estoura com `TdbcError` `kind: "timeout"`; aceita `signal` |
| Estado | conexão devolvida no meio de transação é revertida (`ROLLBACK`) antes de voltar ao pool; conexão com erro de rede é descartada |
| DI | registro pronto como singleton (`container.register(Pool, ...)`), e uma conexão por requisição com escopo `scoped` (etapa 19) |
| Fim do programa | `Pool` aberto não segura o processo (igual conexões hoje); `process.on("beforeExit")` fecha |
| SQLite | funciona, mas com aviso: várias conexões de escrita no mesmo arquivo disputam `SQLITE_BUSY` |
| Depende de | 41, 43, 46 |

### Stage 49: metadados

| Topic | Scope |
|---|---|
| API | `db.meta.tables()`, `columns(table)`, `primaryKey(table)`, `indexes(table)`, `foreignKeys(table)`, `serverVersion()`; tipos `TableInfo`, `ColumnInfo` (nome, `ColumnType`, `nullable`, `default`) |
| SQLite | `sqlite_schema` e os pragmas já liberados (`table_info`; conferir `index_list` e `foreign_key_list` na allowlist de `vm/sqlite`) |
| Postgres | `information_schema` e `pg_catalog` |
| Uso | base para um `tsv:tdbc/migrate` (tabela de versões, `up` em transação) numa etapa seguinte, e para gerar `interface` a partir do schema (`tsv tdbc types`) |
| Depende de | 46 (tipos de coluna) |

## 5. O que não copiar do JDBC

- índices de coluna começando em 1 e `getInt(i)`: `Row` já lê por nome e `query<T>` já tipa;
- exceções checadas: a linguagem não tem, e `tryQuery` + `Result` cobre o caso;
- `ResultSet` mutável e rolável (`absolute`, `updateRow`): cursor só para frente basta;
- `DriverManager` global com efeitos colaterais de carga de classe: `TDBC.registerDriver` explícito já é melhor.

## 6. Perguntas para o dono

1. **41**: erro no `dispose` durante um `throw` vira `SuppressedError` (TC39) ou fica só o primeiro erro?
2. **42**: `await task` direto sobre `Task<T>` (protocolo "awaitable" no checker) ou `await task.promise`?
3. **44**: `Map`/`Set` com chave record comparam por valor, ou cria-se um `HashMap` à parte? E `Point(1, 2)` sem `new`?
4. **44 × 38**: `record` substitui a parte de dados da etapa 38 (Lombok)?
5. **45**: nomes do LINQ (`where`, `select`...) como aliases ou só os nomes do JS?
6. **Ordem**: 40-45 (linguagem) antes de 31-32 (Postgres), ou em paralelo? A 27 espera a 48?
