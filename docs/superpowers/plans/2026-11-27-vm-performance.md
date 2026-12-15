# Etapa 11c: desempenho da VM (representação de valores e frames)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Tirar a alocação por operação da VM (`Value any`) e a alocação por chamada (`make([]Value, LocalCount)`), levando `bench/fib.tsv` de ~1,2 s para ≤ 0,3 s sem mudar o bytecode, a semântica da linguagem nem a API dos nativos.

**Architecture:** `Value` vira uma struct de 16 bytes `{bits uint64; p unsafe.Pointer}`: escalares (`number`, `boolean`, `i32`, `i64`, `null`) ficam em `bits` com `p` apontando para uma sentinela estática por tipo; valores da heap continuam ponteiros Go rastreados pelo GC do Go, com o tipo lido do primeiro byte do `gcHeader` que todos já embutem. Os locais de um frame passam a ser uma janela da pilha de operandos da fiber (os argumentos já estão em ordem de slot), e os nativos recebem `args` como fatia da própria pilha. Todo `unsafe` fica confinado a `vm/value.go`.

**Tech Stack:** Go 1.21 (piso do `go.mod`), stdlib apenas, GNU `time` no `make bench`.

**Spec:** `spec/bytecode.md` ("Execution model", "Memory"), `spec/concurrency.md` §2, `spec/decisions.md` (etapa 11, "strings stay Go strings"). Este plano não altera opcodes nem o formato `.tsvc`; as decisões novas entram em `spec/decisions.md` como "Stage 11c: taken without consultation".

## Global Constraints

- Nenhuma mudança em opcodes, no formato `.tsvc` (versão 5) nem na saída do `disasm`; `TestSpecMatchesOpcodes` continua passando sem tocar a tabela de opcodes.
- Nenhuma mudança observável por programas `.tsv`: mesma saída, mesmos traps, mesmas mensagens, mesmo `--gc-stats` (`collections`, `freed`, `live`, `peak`, `allocated` com a mesma contabilidade aproximada).
- `NativeFunc func(m *Machine, args []Value) (Value, error)` mantém a assinatura.
- O loop do interpretador continua **não recursivo**; frames continuam na heap da VM (agora dentro da pilha da fiber); `MaxFrames = 10000` e `StepBudget = 10000` inalterados.
- `unsafe` só em `vm/value.go`. Sem dependências novas. Sem `any` novo no código do projeto; o único `any` existente que fica é `literalValue(v any)` em `vm/json.go`, e `type Value any` desaparece na Tarefa 3.
- Antes de começar: `go test ./... -count=1 -timeout 120s` verde no `develop` (a etapa 17 precisa estar fechada; hoje três testes do `cli` falham por trabalho não commitado dela).
- Um commit por tarefa, em inglês, no imperativo, terminando com `Co-Authored-By: Claude Fable 5.1 <noreply@anthropic.com>`.
- Rode sempre `go test ./... -count=1 -timeout 120s` (nunca sem timeout) e `./tsv.sh test` (gofmt + vet + testes) antes de dar uma tarefa como concluída.

## Review Focus

Entradas que a spec implica e que um usuário vai bater, com o teste que as fixa:

1. `-0`, `NaN`, `Infinity` e o maior `i64` sobrevivem ao empacotamento em `bits` e imprimem igual a hoje (`-0`, `NaN`, `Infinity`, `9007199254740993`). Teste em `vm/value_test.go` (Tarefa 3).
2. O `Value` zero é `null`: `NEW` deixa campos `null` (spec: "campos começam `null`"), `JSON.parse<T>` com campo opcional ausente continua devolvendo `null`, e `make([]Value, n)` nunca vira `0`. Teste `TestZeroValueIsNull` (Tarefa 3) e `examples/inventory.tsv` no GC stress.
3. Slots de locais reusados de um frame anterior começam `null`, não com lixo: bytecode manual que faz `LOAD_LOCAL 1` sem `STORE_LOCAL` depois de outra chamada ter usado a mesma faixa da pilha imprime `null`. Teste `TestFreshLocalsStartNull` (Tarefa 4).
4. `CALL_CLOSURE` descarta o slot da closure ao retornar: 100 000 chamadas de closure em laço não crescem a pilha. Teste `TestCallClosureRestoresStackDepth` (Tarefa 4).
5. Um nativo que coleta no meio (`new Uint8Array(n)` com `--max-memory`, `fitsErr`) mantém o receptor vivo: hoje `args` é uma cópia fora da pilha; depois da Tarefa 4 é raiz. O GC stress sobre `examples/crypto.tsv` cobre; `TestNativeArgsAreRootsDuringCollection` (Tarefa 4) fixa.

---

### Task 1: Suíte de benchmarks com quatro cargas

**Files:**
- Create: `bench/strings.tsv`, `bench/strings.py`, `bench/strings.go`, `bench/objects.tsv`, `bench/objects.py`, `bench/objects.go`, `bench/async.tsv`, `bench/async.py`, `bench/async.go`
- Modify: `Makefile` (alvo `bench`), `docs/packages/vm.mdx` (nova seção "Desempenho")

**Interfaces:**
- Produces: `make bench` imprime, por programa, uma linha `tsv`, `node`, `python`, `go` com `wall`, `user`, `sys` e `rss`. As tarefas 3, 4, 5 e 6 citam esses números.

- [ ] **Step 1: Escrever os três programas `.tsv`**

`bench/strings.tsv` (20 000 iterações: template string, `split("-")`, `indexOf`, `length`, `startsWith`, `String(i)`; imprime `463335`). `bench/objects.tsv` (classe `Point { x; y; constructor(x, y) { this.x = x; this.y = y } add(o): Point }`, 100 000 `push(new Point(i, i + 1))`, `for...of` somando com `add`, `Map<number, number>` com 100 000 `set(i % 1000, i)`; imprime `4999950000 5000050000 1000`). `bench/async.tsv` (`async step(n)` retorna `n + 1`; `run()` faz 50 000 `await step(n)`; `main` dispara dois `run()` e imprime a soma `100000`). Sem *parameter properties* (`constructor(public x)`): o Node em modo strip-only as recusa. Cada arquivo começa com um comentário de uma linha dizendo o que mede.

- [ ] **Step 2: Rodar `./bin/tsv fmt --check bench/` e `./bin/tsv run` em cada um**

Esperado: `fmt` sem saída (código 0); as saídas `463335`, `4999950000 5000050000 1000`, `100000`.

- [ ] **Step 3: Escrever os gêmeos `.py` e `.go`**

Python: mesmas contas; `objects.py` usa `__slots__`; `async.py` usa `asyncio.ensure_future` para dois `run()`. Go: `//go:build ignore` no topo, `package main`, mesmas contas; `async.go` chama `step` direto (comentário: Go não tem `await`; mede só o laço). Cada um imprime exatamente o mesmo texto que o `.tsv`.

- [ ] **Step 4: Trocar o strip de tipos por `sed` por uma cópia `.ts`**

No alvo `bench` do `Makefile`: `cp $$f $$b.ts; $(TIME) node $$b.ts ...; rm -f $$b.ts`. O Node 24 remove tipos nativamente por extensão. Apagar o `ponytail:` sobre o `sed`. `make clean` apaga `bench/*.ts` além de `bench/*.tsvc`. Adicionar `bench/*.ts` ao `.gitignore`.

- [ ] **Step 5: Rodar `make bench` e `gofmt -l bench/`**

Esperado: 5 blocos (`fib`, `hello`, `strings`, `objects`, `async`), cada um com 4 linhas; `gofmt -l` vazio; `python3 bench/X.py` e `go run bench/X.go` imprimem o mesmo que o `.tsv`.

- [ ] **Step 6: Registrar a linha de base em `docs/packages/vm.mdx`**

Nova seção `## Desempenho` ao final: uma frase sobre `make bench` e uma tabela `programa | tsv | node | python | go` com os tempos `wall` medidos agora (referência de hoje: fib 1,2 s / 0,13 / 0,35 / 0,28; hello 0,00 / 0,10 / 0,05 / 0,25; strings 0,13 / 0,27 / 0,10; objects 0,75 / 0,29 / 0,26; async 0,19 / 0,29 / 0,36). Nota: Go inclui a compilação do `go run`.

- [ ] **Step 7: Commit**

```bash
git add bench Makefile .gitignore docs/packages/vm.mdx
git commit -m "Add string, object and async benchmarks and record the baseline"
```

---

### Task 2: API de construção e leitura de `Value` (refatoração mecânica, `Value` ainda é `any`)

Esta tarefa não muda a representação. Ela troca toda asserção de tipo, todo `nil` e todo *type switch* sobre `Value` por funções de `vm/value.go`, para que a Tarefa 3 troque a representação mexendo em um arquivo. O gate é a suíte inteira verde com comportamento idêntico.

**Files:**
- Modify: `vm/value.go` (API nova), `vm/machine.go`, `vm/heap.go`, `vm/object.go`, `vm/array.go`, `vm/string.go`, `vm/number.go`, `vm/math.go`, `vm/native.go`, `vm/native_async.go`, `vm/hostnatives.go`, `vm/bytes.go`, `vm/json.go`, `vm/hash.go`, `vm/http.go`, `vm/net.go`, `vm/crypto.go`, `vm/url.go`, `vm/dotenv.go`, `vm/signal.go`, `vm/fiber.go`, `vm/promise.go`, `vm/exception.go`, `vm/host.go`
- Modify (testes): `vm/native_test.go`, `vm/stdlib_test.go`, `vm/heap_test.go`, `vm/sched_test.go`

**Interfaces:**
- Produces, em `vm/value.go` (assinaturas finais; a Tarefa 3 só troca os corpos):

```go
type Kind uint8
const (
    KindNull Kind = iota; KindNumber; KindBool; KindI32; KindI64; KindTDZ
    KindString; KindBigint; KindArray; KindObject; KindClosure; KindCell; KindPromise; KindBytes
)
var Null Value            // o Value zero
var tdz Value             // marca "declaração ainda não rodou" (globais e cells)
func Num(f float64) Value; func Str(s string) Value; func Bool(b bool) Value
func I32(v int32) Value;   func I64(v int64) Value;   func Big(b *big.Int) Value
type heapPtr interface{ *Array | *Object | *Closure | *Cell | *Promise | *Bytes }
func Ref[T heapPtr](p T) Value          // p == nil devolve Null
func kindOf(v Value) Kind
func isNull(v Value) bool; func isTDZ(v Value) bool
func sameRef(a, b Value) bool           // identidade (EQ_REF): mesma referência, ou ambos null
// Leitura sem checagem de kind falha com panic, como a asserção falhava.
func asNum(v Value) float64; func asStr(v Value) string; func asBool(v Value) bool
func asI32(v Value) int32;   func asI64(v Value) int64;   func asBig(v Value) *big.Int
func asArr(v Value) *Array;  func asObj(v Value) *Object; func asClosure(v Value) *Closure
func asCell(v Value) *Cell;  func asPromise(v Value) *Promise; func asBytes(v Value) *Bytes
// Leitura checada, no lugar de `x, ok := v.(T)`.
func tryNum(v Value) (float64, bool); func tryStr(v Value) (string, bool)
func tryObj(v Value) (*Object, bool); func tryArr(v Value) (*Array, bool)
func tryClosure(v Value) (*Closure, bool); func tryBytes(v Value) (*Bytes, bool)
```

- `hostValue(v Value) Value` (que hoje recebe fatias Go escondidas no `any`) é substituída por três construtores tipados, sem `any`: `func (m *Machine) strsValue(xs []string) Value`, `numsValue(xs []float64) Value` e `bytesValue(b []byte) Value`, cada um registrando o valor na heap. `resolved(v Value) *Promise` mantém a assinatura; os chamadores passam `m.strsValue(...)`, `m.bytesValue(...)` ou `Null`.

- [ ] **Step 1: Escrever `vm/value_test.go` com `TestValueAPIRoundTrips`**

Asserções: `asNum(Num(-0.0))` mantém o sinal (`math.Signbit`); `asNum(Num(math.NaN()))` é NaN; `asI64(I64(math.MaxInt64)) == math.MaxInt64`; `asStr(Str("é😀")) == "é😀"`; `kindOf(Null) == KindNull`; `isNull(Ref((*Object)(nil)))`; `kindOf(Ref(&Array{})) == KindArray`; `isTDZ(tdz) && !isTDZ(Null)`; `sameRef(Null, Null)`; `a := &Array{}; sameRef(Ref(a), Ref(a)) && !sameRef(Ref(a), Ref(&Array{}))`; `strictEqual(Str("a"), Str("a"))`; `!strictEqual(Num(math.NaN()), Num(math.NaN()))`; `sameValueZero(Num(math.NaN()), Num(math.NaN()))`; `strictEqual(Big(big.NewInt(5)), Big(big.NewInt(5)))`.

- [ ] **Step 2: Rodar `go test ./vm -run TestValueAPIRoundTrips`**

Esperado: FAIL de compilação (`undefined: Num`).

- [ ] **Step 3: Adicionar a API em `vm/value.go` sobre `type Value any`**

Corpos triviais: `Num(f) = f`, `Ref(p) = p` (ou `Null` se `p == nil`), `kindOf` por *type switch* (inclui `uninitialized` → `KindTDZ`), `asX(v) = v.(X)`, `tryX` idem com `ok`, `isNull(v) = v == nil`, `sameRef(a, b) = a == b`. Mover `type uninitialized struct{}` de `machine.go` para `value.go` e definir `tdz = uninitialized{}`. Reescrever `Format`, `Inspect`, `inspectNested`, `typeofKind`, `strictEqual`, `sameValueZero`, `joinArray` para `switch kindOf(v)` + `asX`.

- [ ] **Step 4: Converter o resto do pacote, arquivo a arquivo, com estas regras**

| Hoje | Depois |
|---|---|
| `x.(float64)`, `.(string)`, `.(bool)`, `.(int32)`, `.(int64)`, `.(*big.Int)`, `.(*Array)`, `.(*Object)`, `.(*Closure)`, `.(*Cell)`, `.(*Promise)`, `.(*Bytes)` | `asNum(x)`, `asStr`, `asBool`, `asI32`, `asI64`, `asBig`, `asArr`, `asObj`, `asClosure`, `asCell`, `asPromise`, `asBytes` |
| `o, ok := v.(*Object)` e afins | `o, ok := tryObj(v)` (`tryStr`, `tryArr`, `tryNum`, `tryBytes`, `tryClosure`) |
| `_, dead := v.(uninitialized)`; `uninitialized{}` | `isTDZ(v)`; `tdz` |
| `v == nil` / `v != nil` com `v` Value; `return nil, nil` em nativo; `nil` como Value (`m.push(nil)`, `Elems[i] = nil`, `ret(nil, false)`) | `isNull(v)`; `return Null, nil`; `Null` |
| `m.push(a + b)` com float; `return f(x), nil` com string; `a.Elems[i] = s`; `return true, nil` | `m.push(Num(a + b))`; `return Str(...), nil`; `Str(s)`; `Bool(true)` |
| `m.push(c)` / `return a, nil` com `*Array`, `*Object`, `*Closure`, `*Cell`, `*Promise`, `*Bytes` | `Ref(c)` |
| `*big.Int` empilhado ou devolvido | `Big(b)` |
| `a == b` entre Values (`EQ_REF`, `NE_REF`, `p == Value(a)` nos caminhos de ciclo, `p == v` em `stringifyValue`) | `sameRef(a, b)` |
| `switch x := v.(type)` sobre um Value (`heap.go`: `header`, `sizeOf`, `poison`, `collect`; `hash.go`: `hashCode`; `json.go`: `stringifyValue`, indent de `Json.stringify`; `machine.go`: `binaryInt`, `BIT_NOT`, `toBig`; `dotenv.go`, `hostnatives.go`) | `switch kindOf(v)` com `asX` |
| `hostValue(v)` com `[]string`, `[]float64`, `[]byte`; `resolved([]byte{})`, `resolved(nil)` | `m.strsValue`, `m.numsValue`, `m.bytesValue`; `m.resolved(m.bytesValue(nil))`, `m.resolved(Null)` |
| `popNum() float64 { return m.pop().(float64) }` e irmãos | `asNum(m.pop())` etc. |

Ordem sugerida: `machine.go`, `heap.go`, `exception.go`, `fiber.go`, `promise.go`, `object.go`, depois os nativos. `vm/program.go`, `verify.go`, `disasm.go`, `opcode.go` não têm Values.

- [ ] **Step 5: Converter os testes**

`vm/native_test.go`: adicionar `func vals(xs ...any) []Value` (mapeia `float64`, `string`, `bool`, `int32`, `int64`, `nil`, `*Array`, `*big.Int`) e trocar cada `[]Value{...}` por `vals(...)`; `strs`/`nums` usam `Str`/`Num`; `show` usa `tryStr`. `stdlib_test.go`: idem. `heap_test.go`: `Elems: []Value{Ref(b)}`, `I32(1)`, `m.globals = []Value{Ref(keep)}`. `sched_test.go`: `value: Num(1)`, `Str("s")`.

- [ ] **Step 6: Verificar que não sobrou nada**

Run: `grep -nE '\.\((float64|string|bool|int32|int64|\*big\.Int|\*Array|\*Object|\*Closure|\*Cell|\*Promise|\*Bytes|type|uninitialized)\)' vm/*.go | grep -v '^vm/value.go'`
Esperado: vazio (os únicos restantes são em `value.go`, e `switch e := err.(type)` sobre `error` em `exception.go`/`fiber.go`, que não são Values).

- [ ] **Step 7: Rodar a suíte inteira e o bench**

Run: `./tsv.sh test && go test ./... -count=1 -timeout 120s && make bench`
Esperado: tudo verde; `fib` dentro de ±10% da linha de base (é só refatoração).

- [ ] **Step 8: Commit**

```bash
git add vm
git commit -m "Route every Value construction and read through vm/value.go"
```

---

### Task 3: `Value` de 16 bytes sem alocação para escalares

**Files:**
- Modify: `vm/value.go` (representação), `vm/heap.go` (`gcHeader`, registro unificado, sem `bigs`), `vm/machine.go` (`consts []Value` pré-empacotados no lugar de `bigConsts`; `PUSH_CONST` vira um `push`), `vm/value_test.go`
- Modify (docs): `spec/bytecode.md` ("Memory"), `spec/decisions.md` (nova seção "Stage 11c"), `docs/packages/vm.mdx` (tabela de representação)

**Interfaces:**
- Consumes: toda a API da Tarefa 2 (mesmas assinaturas).
- Produces:

```go
type Value struct { bits uint64; p unsafe.Pointer }   // unsafe.Sizeof == 16
type gcHeader struct { kind Kind; marked, reg bool; id uint32 }  // kind no byte 0; 8 bytes
type strBox struct { gcHeader; s string }   // imutável; NÃO entra no registro da heap (mesma semântica de hoje)
type bigBox struct { gcHeader; v *big.Int } // entra no registro; substitui os mapas bigs/bigMarked
// (nomes em minúsculo para não colidir com as funções Str e Big da Tarefa 2)
```

Codificação: `p == nil` é `null`; `number`, `boolean`, `i32`, `i64` e `tdz` têm `p` apontando para uma sentinela estática `gcHeader{kind: K}` por tipo e o payload em `bits` (`math.Float64bits`, 0/1, `uint64(int32)`, `uint64(int64)`); os demais têm `p` apontando para o objeto, cujo primeiro campo é `gcHeader`. `kindOf(v)`: `p == nil → KindNull`, senão `(*gcHeader)(v.p).kind`. `Ref(p)` grava `kind` no header do objeto (idempotente), então nenhum literal `&Array{...}` muda. `asNum` checa `v.p == unsafe.Pointer(&numTag)` e faz panic com `"vm: Num read on <kind>"` quando falha; os outros `asX` checam `kindOf`.

- [ ] **Step 1: Acrescentar a `vm/value_test.go` os testes da representação**

`TestValueIs16Bytes`: `unsafe.Sizeof(Value{}) == 16`. `TestZeroValueIsNull`: `isNull(Value{})`, `kindOf(make([]Value, 3)[1]) == KindNull`, `Inspect(Value{}) == "null"`. `TestScalarsDoNotAllocate`: `testing.AllocsPerRun(1000, func(){ sink = Num(1.5); sink = Bool(true); sink = I64(7) }) == 0`. `TestNumberKeepsEveryBit`: para `-0`, `NaN` com payload (`math.Float64frombits(0x7ff8000000000001)`), `math.Inf(1)`, `math.SmallestNonzeroFloat64`: `math.Float64bits(asNum(Num(x))) == math.Float64bits(x)`. `TestWrongKindReadPanics`: `asNum(Str("x"))` faz panic.

- [ ] **Step 2: Rodar `go test ./vm -run 'TestValueIs16Bytes|TestZeroValueIsNull|TestScalarsDoNotAllocate'`**

Esperado: FAIL (`Sizeof` é 16 por coincidência de `any`, mas `TestScalarsDoNotAllocate` falha com alocações > 0 e `kindOf(Value{})` não compila contra `any`; ao menos um falha).

- [ ] **Step 3: Trocar a representação em `vm/value.go`**

Implementar os tipos e a codificação acima. `Str("")` devolve um `*strBox` estático compartilhado. `strictEqual`: mesmo `kindOf` nos dois lados, depois `Number` por `==` em float, `String` por conteúdo, `Bigint` por `Cmp`, escalares por `bits`, demais por `a == b` (struct). `sameRef(a, b) = a == b`. `Format`/`Inspect`/`typeofKind`/`hashCode` já fazem `switch kindOf`. `Str()` e `Big()` constroem o `Value` direto a partir do `*strBox`/`*bigBox`; `heapPtr` não muda.

- [ ] **Step 4: Mover `gcHeader` e atualizar `vm/heap.go`**

`gcHeader` fica em `value.go` com `kind` como primeiro campo. `header(v)` devolve `(*gcHeader)(v.p)` para `KindArray|Object|Closure|Cell|Promise|Bytes|Bigint`, `nil` para os demais (inclusive `KindString`). `sizeOf`: `KindBigint → bigBase + 8*len(asBig(v).Bits())`, `KindString → 0`. `poison`: `KindBigint` não faz nada (constantes compartilham o `*big.Int`; mesma regra de hoje). Apagar `bigs`, `bigMarked`, o laço de bigints em `sweep` e o caso `*big.Int` em `add` (um `Big` entra em `objs` como os outros). `visit` trata `KindBigint` como folha (`mark()` sem `work`). Atualizar o comentário `ponytail:` do `Heap` ("handles are Go pointers... Move to an arena... when a benchmark asks") para dizer que escalares não alocam e que o próximo degrau é um arena de índices.

- [ ] **Step 5: Pré-empacotar as constantes em `vm/machine.go`**

Trocar `bigConsts []*big.Int` por `consts []Value`, preenchido em `New` para todo `Constant` (`Num`, `I32`, `I64`, `Str`, `Big` após `parseBigConst`); um `bigBox` de constante nasce com `reg = true` para nunca entrar no registro. `OpPushConst` vira `m.push(m.consts[idx])`. Apagar o comentário `ponytail:` sobre o boxing em `Value`.

- [ ] **Step 6: Rodar a suíte, o GC stress e o bench**

Run: `./tsv.sh test && go test ./... -count=1 -timeout 120s && make bench`
Esperado: tudo verde (o GC stress, `TestExamplesSameOutputCollectingOnEveryAllocation`, é o guarda de raízes esquecidas); `fib` ≤ 0,5 s; `objects` ≤ 0,5 s; `hello` continua `0.00s`; `rss` do `fib` não sobe. Se `fib` não baixar de 0,6 s, faça um perfil antes de seguir: crie um módulo Go temporário fora do repositório (`go.mod` com `replace github.com/diogofranco85/tsx-vm => <caminho do repo>`) cujo `main` lê `bench/fib.tsv`, chama `compiler.Build`, `pprof.StartCPUProfile`, `vm.New` + `m.Run()`, e rode `go tool pprof -top -nodecount=25`. Na linha de base, `runtime.mallocgc` e `runtime.convT64` somam ~40% do tempo; depois desta tarefa os dois devem sumir do topo. Se não sumirem, procure o `Num(...)`/`Bool(...)` que ainda escapa para a heap (`go build -gcflags=-m ./vm 2>&1 | grep value.go`).

- [ ] **Step 7: Atualizar spec e docs**

`spec/bytecode.md`, "Memory": trocar "strings stay Go strings (immutable, no identity)" por "strings are immutable host values outside the registry (no identity)"; acrescentar uma frase: "A value is 16 bytes; scalars carry their payload inline and never allocate." `spec/decisions.md`: seção `## Stage 11c: value representation (taken without consultation)` com cinco bullets: (1) `Value` struct 16 bytes com `unsafe.Pointer`, `unsafe` confinado a `value.go`; (2) escalares por sentinela, `null` é o zero; (3) strings continuam fora do registro, embrulhadas em `*strBox`, ponytail para codificação ponteiro-de-dados sem alocação; (4) bigints entram no registro via `*bigBox`, constantes nunca são poisoned; (5) leitura com kind errado faz panic, como a asserção. `docs/packages/vm.mdx`: tabela "Representação dos valores" passa a dizer `Value` de 16 bytes, `number` inline, etc., e a seção "Desempenho" ganha a coluna "após 11c (valores)".

- [ ] **Step 8: Commit**

```bash
git add vm spec docs/packages/vm.mdx
git commit -m "Store scalars inline in a 16-byte Value instead of boxing them"
```

---

### Task 4: Locais como janela da pilha e `args` sem cópia

**Files:**
- Modify: `vm/machine.go` (`frame`, `call`, `callClosure`, `ret`, `callNative`, `closure`, `Run`, `LOAD_LOCAL`/`STORE_LOCAL`/`NEW_CELL`), `vm/fiber.go` (`startFiber`, `suspend`), `vm/exception.go` (`unwind`), `vm/heap.go` (`collect`: scan), `vm/machine_test.go`, `vm/heap_test.go`
- Modify (docs): `spec/bytecode.md` ("Execution model"), `spec/concurrency.md` §2 (uma frase), `spec/decisions.md`, `docs/packages/vm.mdx`

**Interfaces:**
- Produces:

```go
type frame struct {
    fn      *Function
    up      []Value
    pc      int
    lbase   int // primeiro slot de local na pilha da fiber
    base    int // primeiro slot de operando = lbase + int(fn.LocalCount)
    ret     int // onde sp volta quando o frame sai: lbase, ou lbase-1 depois de CALL_CLOSURE
    promise *Promise
}
```

`locals` deixa de existir: o local `i` é `m.stack[f.lbase+i]`. `NativeFunc` ganha no doc: "`args` aliases the operand stack: it is valid only during the call, and a native must neither retain it nor append to it."

- [ ] **Step 1: Escrever os testes**

Em `vm/machine_test.go`:
- `TestFreshLocalsStartNull`: função `leak` (`LocalCount 2`, `ParamCount 0`) faz `PUSH_CONST 7; STORE_LOCAL 1; RET`; função `read` (`LocalCount 2`, `ParamCount 0`) faz `LOAD_LOCAL 1; RET_VAL`; o módulo chama `leak`, depois `read`, e imprime o resultado. Esperado `"null\n"`.
- `TestCallClosureRestoresStackDepth`: módulo faz `MAKE_CLOSURE id; PUSH_CONST 1; CALL_CLOSURE 1; POP` 1000 vezes em laço de bytecode manual (ou desenrolado 50 vezes), depois `PUSH_CONST 9; CALL_NATIVE log; RET`; após `Run`, `len(m.stack) <= 64`.
- `TestNativeArgsAreRootsDuringCollection` em `vm/heap_test.go`: com `SetGCThreshold(1)`, programa que faz `ARRAY_LIT 3` de três arrays novos e chama `Array.concat` sobre dois deles seguido de `console.log`; a saída deve ser a dos elementos, não `[]` (poisoned).

- [ ] **Step 2: Rodar `go test ./vm -run 'TestFreshLocalsStartNull|TestCallClosureRestoresStackDepth|TestNativeArgsAreRootsDuringCollection'`**

Esperado: `TestFreshLocalsStartNull` já passa hoje (locais são alocados zerados); os outros dois falham ou não compilam. Anote qual; os três devem passar ao fim.

- [ ] **Step 3: Reescrever `call`, `callClosure`, `ret` e os acessos a locais em `vm/machine.go`**

`call(fn, argc)`: `lbase := m.sp - argc`; `need := lbase + int(fn.LocalCount) + int(fn.MaxStack)`; se `need > len(m.stack)`, `m.stack = append(m.stack, make([]Value, need-len(m.stack))...)`; `clear(m.stack[m.sp : lbase+int(fn.LocalCount)])`; `m.sp = lbase + int(fn.LocalCount)`; frame `{fn, lbase, base: m.sp, ret: lbase}` (promise como hoje). `callClosure`: após `call`, `top.ret = top.lbase - 1` e `top.up = c.Up` (o slot da closure fica abaixo dos locais até o retorno). `ret`: `m.sp = f.ret`. `LOAD_LOCAL`/`STORE_LOCAL`/`NEW_CELL`: `m.stack[f.lbase+int(slot)]`. `closure()`: `m.stack[f.lbase+int(u.Index)]`. `Run`: `f.stack = make([]Value, entry.LocalCount, int(entry.LocalCount)+int(entry.MaxStack))`, `f.sp = int(entry.LocalCount)`, frame `{fn: entry, lbase: 0, base: f.sp, ret: 0}`. `push` mantém o `append` de segurança (um `MaxStack` errado em bytecode manual só custa um realloc).

- [ ] **Step 4: `callNative` sem cópia**

`args := m.stack[m.sp-argc : m.sp : m.sp]` (cap limitada: um `append` dentro do nativo não escreve na pilha); chamar o nativo; fazer a contabilidade de `unshift` lendo `args[0]` ainda válido; só então `m.sp -= argc` e empilhar o resultado.

- [ ] **Step 5: `startFiber`, `suspend` e `unwind`**

`startFiber`: `f.stack = make([]Value, LocalCount, LocalCount+MaxStack)`; `copy(f.stack, args)`; `f.sp = LocalCount`; frame `{fn, lbase: 0, base: LocalCount, ret: 0, up: c.Up, promise: p}`. `suspend` (split): `nf.stack = append([]Value(nil), m.stack[fr.lbase:m.sp]...)`; `fr.base -= fr.lbase; fr.lbase = 0; fr.ret = 0`; `m.sp = m.calls[top].ret` (era `.base`). `unwind`: o ramo que rejeita a promise de um frame async e o remove usa `m.sp = f.ret` (era `f.base`); o ramo que acha handler continua `m.sp = f.base`.

- [ ] **Step 6: `collect` em `vm/heap.go`**

Remover o laço `for _, v := range f.locals` de `scan` (a pilha `[:sp]` já contém os locais); manter `up` e `promise`. Atualizar o comentário `ponytail:` sobre liveness de slots: continua verdadeiro ("every local slot is a root until reused or the frame returns").

- [ ] **Step 7: Rodar a suíte, o GC stress, os exemplos e o bench**

Run: `./tsv.sh test && go test ./... -count=1 -timeout 120s && make examples && make bench`
Esperado: tudo verde, inclusive `TestDeepRecursionDoesNotUseTheHostStack`, `TestRuntimeErrorHasStackTrace` (`call stack overflow`) e `vm/async_test.go`; `fib` ≤ 0,3 s; `objects` ≤ 0,4 s; `strings` e `async` não pioram.

- [ ] **Step 8: Spec, decisões e docs**

`spec/bytecode.md`, "Execution model": no parágrafo "Each frame holds", acrescentar "The `localCount` slots and the operand stack are one contiguous window of the fiber's operand stack: parameters are already in slot order when `CALL` runs, so a call allocates nothing; `maxStack` is what the VM reserves above the locals." `spec/concurrency.md` §2: na tabela, `frames` → "its own call stack, on the heap; each frame is a window of `stack`". `spec/decisions.md`, seção 11c: dois bullets: (6) locais na pilha da fiber, `ret` guarda onde `sp` volta; (7) `args` de nativo é fatia da pilha, válida só durante a chamada; os argumentos passam a ser raízes do coletor durante um nativo. `docs/packages/vm.mdx`: parágrafo "Interpretador" ganha a frase sobre a janela; "Desempenho" ganha a coluna "após 11c (frames)".

- [ ] **Step 9: Commit**

```bash
git add vm spec docs/packages/vm.mdx
git commit -m "Keep frame locals on the fiber stack and pass native args without copying"
```

---

### Task 5: Laço do interpretador sem recarga de frame por instrução

**Files:**
- Modify: `vm/machine.go` (`exec`)

**Interfaces:**
- Consumes: `frame` da Tarefa 4.
- Produces: nada novo; `exec` mantém `f *frame` e `code []byte` em variáveis locais e os recarrega só depois de `OpCall`, `OpCallClosure`, `OpInvokeVirtual`, `OpInvokeInterface`, `OpRet`, `OpRetVal` e `OpAwait` (quando `suspend` separa o frame).

- [ ] **Step 1: Medir antes**

Run: `make bench 2>&1 | grep -A1 'fib\|objects' | grep tsv` três vezes; anotar a mediana.

- [ ] **Step 2: Hoistar `f` e `code`**

No topo de `exec`, antes do `for`: `f := &m.calls[len(m.calls)-1]; code := f.fn.Code`. Dentro do laço, remover as duas atribuições por iteração. Após cada um dos sete opcodes listados (quando não retornam de `exec`), fazer `f = &m.calls[len(m.calls)-1]; code = f.fn.Code`. `m.calls` só é anexada em `call` e encolhida em `ret`, `unwind` (que sai de `exec`) e `suspend` (split), então a lista é completa; deixe um comentário dizendo isso ao lado da primeira recarga.

- [ ] **Step 3: Rodar a suíte e medir**

Run: `./tsv.sh test && go test ./... -count=1 -timeout 120s && make bench`
Esperado: verde; `fib` e `objects` iguais ou melhores. Se o ganho mediano for < 3% nos dois, reverter o passo 2 (`git checkout vm/machine.go`) e pular para a Tarefa 6: a mudança não paga sua complexidade.

- [ ] **Step 4: Commit (só se manteve)**

```bash
git add vm/machine.go
git commit -m "Cache the running frame and its code across instructions"
```

---

### Task 6: Profile-guided optimization (opcional, só se medir ≥ 5%)

**Files:**
- Create: `cli/default.pgo` (perfil binário; o `go build` o usa sozinho com `-pgo=auto`)
- Modify: `cli/main.go` (`cmdRun` lê `TSV_CPUPROFILE`), `Makefile` (alvo `pgo`), `docs/packages/cli.mdx` (uma linha)

- [ ] **Step 1: Variável de ambiente para perfil**

Em `cmdRun`, antes de `vm.RunWith`: se `os.Getenv("TSV_CPUPROFILE") != ""`, abrir o arquivo, `pprof.StartCPUProfile`, e `defer pprof.StopCPUProfile()`. Sem flag nova na CLI; documentar numa linha em `docs/packages/cli.mdx` como recurso de desenvolvimento.

- [ ] **Step 2: Alvo `pgo` no `Makefile`**

`pgo: build` roda cada `bench/*.tsv` compilado com `TSV_CPUPROFILE=bench/<nome>.prof`, funde com `go tool pprof -proto bench/*.prof > cli/default.pgo`, apaga os `.prof`. `make clean` apaga `bench/*.prof`. Adicionar `bench/*.prof` ao `.gitignore`.

- [ ] **Step 3: Medir**

Run: `make pgo && make build && make bench` (três vezes), comparar com a mediana da Tarefa 5.
Esperado: se `fib` ou `objects` melhorarem ≥ 5%, manter `cli/default.pgo` versionado; senão, apagar o arquivo e o alvo, manter só a variável de ambiente (10 linhas, útil para o próximo profile) e registrar o resultado em `spec/decisions.md`.

- [ ] **Step 4: Commit**

```bash
git add cli Makefile .gitignore docs/packages/cli.mdx
git commit -m "Add a CPU profile hook and profile-guided optimization for the toolchain"
```

---

### Task 7: Fechamento: roadmap, AGENTS.md e tabela final

**Files:**
- Modify: `docs/roadmap.mdx` (linha `11c`), `AGENTS.md` (roadmap, linha `11c.`), `docs/packages/vm.mdx` ("Desempenho" com a coluna final e os próximos degraus), `spec/decisions.md` (fechar a seção 11c com os números)

- [ ] **Step 1: Rodar `make bench` três vezes e tomar a mediana por programa**

- [ ] **Step 2: Escrever a tabela final e os próximos degraus**

Em `docs/packages/vm.mdx`, "Desempenho": tabela `programa | antes | depois | node | python`; abaixo, três bullets "Próximos degraus, quando um benchmark pedir": (1) arrays de `number` guardados como `[]float64` usando o byte `repr` de `NEW_ARRAY`; (2) *quickening* interno do bytecode em closures Go (sem mudar o `.tsvc`); (3) strings sem alocação (ponteiro de dados + tamanho em `bits`). `docs/roadmap.mdx`: linha `| 11c | Valores de 16 bytes sem boxing, locais na pilha da fiber, suíte de benchmarks | concluída |` após a linha 11. `AGENTS.md`: `11c. Representação de valores e frames sem alocação. *(feito: vm/value.go, make bench)*` após a linha `11b.`.

- [ ] **Step 3: Suíte final**

Run: `./tsv.sh test && go test ./... -count=1 -timeout 120s && make examples`
Esperado: tudo verde.

- [ ] **Step 4: Commit**

```bash
git add docs AGENTS.md spec/decisions.md
git commit -m "Record stage 11c results in the roadmap and docs"
```
