# Etapa 11d: arrays de `number` compactos

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Guardar `number[]` (e tuplas só de `number`) como `[]float64` dentro do `*Array`, sem ponteiros para o GC do Go e com 8 bytes por elemento, levando `bench/numeric.tsv` de 1,24 s / 136 MB para ≤ 0,5 s / ~60 MB sem mudar nada que um programa `.tsv` observe.

**Architecture:** O compilador marca o byte `repr` de `ARRAY_LIT` com `2` quando o tipo do elemento é só `number`; a VM escolhe a forma na criação e nunca a troca. `Array` ganha `nums []float64` ao lado de `Elems []Value` (exatamente uma não-nil, ou ambas nil para um array geral vazio); o caminho quente em `exec` testa `a.nums != nil` direto; natives e caminhos frios usam quatro métodos (`Len/At/Set/Append`) e `Slots()` para iterar. `NEW_ARRAY` com `repr 2` é rejeitado pelo loader; campos de classe continuam `repr` 0/1.

**Tech Stack:** Go 1.21 (piso), stdlib apenas. Nenhuma dependência nova.

**Spec:** `docs/superpowers/specs/2026-11-30-number-arrays-design.md` (design aprovado pelo controlador em nome do dono, revisado por um builder check); `spec/bytecode.md` (Arrays, Memory, Verification, "Changes"); `spec/types.md` §2a (arrays são referências, invariantes); `spec/decisions.md` (nova seção "Stage 11d").

## Global Constraints

- Nenhuma mudança de opcode nem de versão do `.tsvc` (continua 5). O byte `repr` ganha o valor `2`; `0` e `1` continuam válidos e um `.tsvc` antigo carrega e roda igual (um `number[]` com `repr 0` fica boxed: custa velocidade, não correção).
- Nenhuma mudança observável por programas `.tsv`: mesma saída de `console.log`, `JSON.stringify`, `join`, `indexOf`/`includes` (inclusive `NaN` e `-0`), `sort()`, mesmos traps e mensagens, mesma identidade (`===`). Saídas de referência medidas em 633a648 para o programa de referência (Task 3, Step 1): `true true -1 1 1-2-NaN NaN` / `[1,2,null] [ 1, 2, NaN ]` / `3 3 [ 2, 3 ] 4` / `[] true -0 null 0` / `[ 1, 2, 3 ] [ 3, 2, 1 ] 2 [ 2, 1 ] [ 7, 7 ]` / `[ 1 ]`.
- `--gc-stats` **muda** só na contabilidade de `number[]`: 8 bytes por slot compacto em vez de 16. Registrado em `spec/decisions.md`. `cli/gc_test.go` (`peak ≤ 4 MiB`, `TestMemoryLimitCountsNativeArrayGrowth`) continua passando sem afrouxar limites.
- Invariante do `Array`: exatamente uma de `Elems`/`nums` é não-nil, ou ambas nil (array geral vazio). Um array compacto vazio é `nums = []float64{}` (não-nil) para a forma sobreviver a `pop` até zero.
- `unsafe` só em `vm/value.go`. `NativeFunc` mantém a assinatura. A stdlib em `.tsv` não muda. Loop não recursivo e frames na pilha da fiber como estão.
- `repr()` em `compiler/codegen.go` continua servindo campos de classe com 0/1; só o caminho de array (`arrayRepr`) devolve 2.
- Pré-existentes, fora de escopo: `cli` TestRunModulesExample, TestRunCryptoExample, TestRunHTTPExample falham em `develop`; `tsv fmt --check` falha em `examples/error.tsv` e `stdlib/modules/*.tsv`. Qualquer outra falha é desta etapa.
- Um commit por tarefa, inglês, imperativo, terminando com `Co-Authored-By: Claude Fable 5.1 <noreply@anthropic.com>`. Sempre `go test ./... -count=1 -timeout 120s` (nunca sem timeout) e `./tsv.sh test` antes de dar uma tarefa como concluída.

## Review Focus

1. `NaN` e `-0` numa forma compacta: `includes(NaN)` é `true`, `indexOf(NaN)` é `-1`, `pop()` devolve `-0` com sinal, `JSON.stringify([NaN])` é `[null]`, `sort()` põe `NaN` no fim. Teste: tabela `TestCompactAndBoxedAgree` (Task 3) e o programa de referência (Task 3, Step 1).
2. Um array compacto que esvazia (`pop` até 0) e volta a crescer continua compacto, e um literal `const xs: number[] = []` nasce compacto. Teste: `TestCompactSurvivesEmpty` (Task 2) e disasm `ARRAY_LIT num, 0` (Task 1).
3. `ARRAY_SET` com índice inválido numa forma compacta mantém o mesmo trap (`index 1.5 is not an integer`, `index 3 is out of range for an array of length 3`). Teste: casos novos na tabela `TestArrayOpcodes` (Task 2).
4. `unshift` num compacto conta o crescimento (`--max-memory 100000` com 20 000 `unshift` ainda dá `out of memory`). Teste: `TestMemoryLimitCountsNativeArrayGrowth` já existente em `cli/gc_test.go`; o plano exige que continue passando (Task 3, Step 6).
5. Um `JSON.parse<number[]>` produz compacto e um `JSON.parse<(number | null)[]>` produz boxed; `JSON.stringify` dos dois é igual ao de hoje. Teste: `TestJSONNumberArraysAreCompact` (Task 3).

---

### Task 1: `repr = 2` no compilador, loader, disasm e spec

**Files:**
- Modify: `vm/opcode.go` (~459: `Repr` consts), `vm/verify.go` (~376: `OpNewArray, OpArrayLit`), `vm/disasm.go` (~370: `reprName`), `compiler/codegen.go` (~960: `repr`; ~985: `arrayLit`), `spec/bytecode.md` (~94-97 descritor de campo; ~585-592 arrays; `## Changes from version 4` ganha uma subseção), `docs/packages/bytecode.mdx` (~125-127)
- Test: `vm/stdlib_ops_test.go` (`TestLoaderRejectsUnknownArrayRepr` ~263), `compiler/codegen_test.go` (`TestBigIntConstantAndArrayRepr` ~554)

**Interfaces:**
- Produces: `vm.ReprNumber Repr = 2`; `compiler.arrayRepr(elem Type) byte`; disasm imprime `num` para `2`; loader aceita `2` só em `ARRAY_LIT`, rejeita em `NEW_ARRAY` com `NEW_ARRAY at offset %d cannot use the number repr: its elements start as null` e em campos com a mensagem atual (`field %q has unknown repr 2`).

- [ ] **Step 1: Testes primeiro**

Em `compiler/codegen_test.go`, estender `TestBigIntConstantAndArrayRepr`: o programa vira `console.log(0xFFn, [1], ["a"], [true]); const e: number[] = []; const t: [number, number] = [1, 2]; console.log(e.length, t.length)` e os `reprs` esperados são `[2, 1, 0, 2, 2]` (`[1]` número → 2; `["a"]` → 1; `[true]` → 0; `[]` tipado `number[]` → 2; tupla `[number, number]` → 2). Em `vm/stdlib_ops_test.go`, acrescentar `TestLoaderAcceptsNumberReprOnlyOnArrayLit`: (a) `asm(OpArrayLit, 2, u32b(0), OpPop, OpRet)` carrega; (b) `asm(pushAll(0), OpNewArray, 2, OpPop, OpRet)` com `num(1)` falha com `cannot use the number repr`; (c) um `TypeInfo` com `Fields: []Field{{Name: "x", Slot: 0, Repr: 2}}` falha com `field "x" has unknown repr 2` (reaproveitar o estilo de `object_test.go:234`). Acrescentar a `TestDisasm*` existente (ou um caso novo em `vm/disasm_test.go` se existir; senão em `stdlib_ops_test.go`) que `ARRAY_LIT` com repr 2 imprime `ARRAY_LIT        num, 0`.

- [ ] **Step 2: Rodar e ver falhar**

Run: `go test ./compiler -run TestBigIntConstantAndArrayRepr -count=1 -timeout 60s; go test ./vm -run 'TestLoaderAcceptsNumberRepr|TestLoaderRejectsUnknownArrayRepr' -count=1 -timeout 60s`
Expected: FAIL (`reprs = [0 1 0 0 0]`; loader rejeita o 2 em `ARRAY_LIT` com "unknown element repr 2").

- [ ] **Step 3: Implementar**

`vm/opcode.go`: `ReprNumber Repr = 2 // number only; ARRAY_LIT builds an unboxed []float64`. `vm/verify.go` em `validateOperands`: `OpArrayLit` aceita 0/1/2; `OpNewArray` aceita 0/1 e, para 2, devolve a mensagem acima; campos (`validateType` ~147) inalterados (já rejeitam ≠ 0/1). `vm/disasm.go` `reprName`: `2 → "num"`. `compiler/codegen.go`: nova `func arrayRepr(elem Type) byte` que devolve `byte(vm.ReprNumber)` quando `!elem.IsNullable() && elem.every(func(p Type) bool { return widen(p) == TypeNumber })`, senão `repr(elem)`; `arrayLit` passa a chamar `arrayRepr(elem)`. `repr()` não muda.

- [ ] **Step 4: Spec e docs**

`spec/bytecode.md`: na tabela de arrays, `repr` de `ARRAY_LIT` vira "`u8` repr (0 value, 1 pointer, 2 number)" e a de `NEW_ARRAY` fica "(0 value, 1 pointer)"; o parágrafo "`repr` is `0` (value) or `1` (pointer)..." passa a dizer que `2` marca um array só de `number`, que a VM guarda sem boxing, que `NEW_ARRAY` não o aceita porque seus elementos nascem `null`, e que o loader rejeita qualquer outro byte; o descritor de campo (~95) ganha "(arrays may also use `2`, see Arrays)". Nova subseção `### Stage 11d: no format change` antes de `## Changes from version 4`, no estilo das 16a/16b: "adds the array repr `2` ... an image still carries bytecode version 5; a `number[]` built with repr `0` by an older compiler stays boxed". `docs/packages/bytecode.mdx` ~125-127: `0` valor, `1` ponteiro, `2` número; disasm mostra `value`, `ptr` ou `num`.

- [ ] **Step 5: Rodar tudo**

Run: `./tsv.sh test && go test ./... -count=1 -timeout 120s`
Expected: verde salvo as 3 falhas pré-existentes do `cli`; `TestSpecMatchesOpcodes` continua passando (nenhuma mnemônica nova).

- [ ] **Step 6: Commit**

```bash
git add vm/opcode.go vm/verify.go vm/disasm.go compiler/codegen.go spec/bytecode.md docs/packages/bytecode.mdx vm/stdlib_ops_test.go compiler/codegen_test.go
git commit -m "Mark number-only array literals with repr 2"
```

---

### Task 2: Forma compacta na VM: `Array`, opcodes, heap

**Files:**
- Modify: `vm/value.go` (~269: `Array`; `inspectArray` ~414; `joinArray` ~346), `vm/machine.go` (~709-757: `OpNewArray`, `OpArrayLit`, `OpArrayGet`, `OpArraySet`, `OpArrayLen`, `OpArrayPush`; ~1146-1169 `callNative` growth), `vm/heap.go` (~72 `sizeOf`; ~271 `collect` visit; ~333 `poison`)
- Test: `vm/stdlib_ops_test.go` (`TestArrayOpcodes` ~192), `vm/machine_test.go` (novo `TestCompactSurvivesEmpty`), `vm/heap_test.go`

**Interfaces:**
- Produces, em `vm/value.go`:

```go
type Array struct {
    gcHeader
    Elems []Value   // general form
    nums  []float64 // compact form: a number[]; exactly one of the two is non-nil
}
func newNumArray(n int) *Array            // nums: make([]float64, n)  (len n, zeros) — used by ARRAY_LIT and natives
func (a *Array) compact() bool            // a.nums != nil
func (a *Array) Len() int
func (a *Array) At(i int) Value           // Num(a.nums[i]) | a.Elems[i]
func (a *Array) Set(i int, v Value)       // a.nums[i] = asNum(v) | a.Elems[i] = v
func (a *Array) Append(v Value)
func (a *Array) Slots() []Value           // boxed copy of nums (fresh slice each call) | a.Elems itself
func (a *Array) slotBytes() int           // 8 | slotSize — what one element costs in --gc-stats
```

- [ ] **Step 1: Testes primeiro**

`vm/stdlib_ops_test.go`, tabela `TestArrayOpcodes`, casos novos (todos com `byte(ReprNumber)`): `{"num literal", consts num(1.5),num(2), asm(pushAll(0,1), OpArrayLit, 2, u32b(2)), "[ 1.5, 2 ]\n"}`; `{"num get", ..., OpArrayGet → "2\n"}`; `{"num set then get", ...}`; `{"num len", ... "2\n"}`; `{"num push returns length", ... "3\n"}`; `{"num empty literal", nil, asm(OpArrayLit, 2, u32b(0)), "[]\n"}`. Na tabela de traps do mesmo arquivo (~104): `{"num get with a fraction", ..., "index 1.5 is not an integer"}` e `{"num set out of range", ..., "index 3 is out of range for an array of length 3"}`. Em `vm/machine_test.go`: `TestCompactSurvivesEmpty`: bytecode manual `ARRAY_LIT 2, 1` → `STORE_LOCAL 0` → chama native `Array.pop` (registrar `Natives: []NativeRef{{Name: "Array.pop", ArgCount: 1}, {Name: "console.log", ArgCount: 1}}`) → `LOAD_LOCAL 0; PUSH_CONST 7; ARRAY_PUSH; POP; LOAD_LOCAL 0; CALL_NATIVE log` imprime `[ 7 ]`, e depois de `Run` o teste lê o array pelo `m.globals`/um `STORE_GLOBAL` e assere `a.compact()` (ou, mais simples, assere pela saída e por um segundo native `Array.includes` com `7` → `true`; o controlador aceita qualquer das duas desde que a forma compacta seja verificada diretamente via `compact()` em pelo menos um teste em `package vm`). Em `vm/heap_test.go`: `TestCompactArrayIsALeafAndAccountedAt8Bytes`: `a := newNumArray(4); m.heap.register(Ref(a)); m.collect()` não visita elementos (não há como visitar; o teste assere `m.Stats().Live == arrayBase + 8*4`), e `poison` zera `nums`.

- [ ] **Step 2: Rodar e ver falhar**

Run: `go test ./vm -run 'TestArrayOpcodes|TestCompactSurvivesEmpty|TestCompactArrayIsALeaf' -count=1 -timeout 60s`
Expected: FAIL (compile: `newNumArray`/`compact` undefined; ou o loader rejeita repr 2 se Task 1 não estiver merged — Task 1 é pré-requisito).

- [ ] **Step 3: `vm/value.go`**

Adicionar o campo, os métodos acima e `newNumArray`. `inspectArray` e `joinArray`: trocar `len(a.Elems)`/`range a.Elems` por `a.Len()` e `a.At(i)` (não `Slots()`: evita a cópia e mantém o laço igual). `sameRef` já compara o `*Array`, nada muda.

- [ ] **Step 4: `vm/machine.go`**

`OpArrayLit`: ler o repr (`r := Repr(code[f.pc])`); se `r == ReprNumber`: `a := newNumArray(n); for i := range a.nums { a.nums[i] = asNum(m.stack[m.sp-n+i]) }`; senão o código atual. `OpNewArray`: inalterado (loader já barra o 2). `OpArrayGet`: `if a.nums != nil { i, err := checkIndex(idx, len(a.nums), "an array"); ...; m.push(Num(a.nums[i])) } else { atual }`. `OpArraySet`: idem com `a.nums[i] = asNum(v)`. `OpArrayLen`: `Num(float64(a.Len()))`. `OpArrayPush`: `if a.nums != nil { a.nums = append(a.nums, asNum(v)); m.heap.track(8) } else { atual }`. `callNative` (~1146-1169): `before = a.Len()` e `grown := a.Len() - before; m.heap.track(a.slotBytes() * grown)`.

- [ ] **Step 5: `vm/heap.go`**

`sizeOf`: `case KindArray: a := asArr(v); if a.nums != nil { return arrayBase + 8*len(a.nums) }; return arrayBase + slotSize*len(a.Elems)`. `collect` worklist: `case KindArray: for _, e := range asArr(v).Elems { visit(e) }` já ignora `nums` (nil-safe) — deixar um comentário "a compact array is a leaf". `poison`: `a.Elems, a.nums = nil, nil`.

- [ ] **Step 6: Rodar tudo e medir**

Run: `./tsv.sh test && go test ./... -count=1 -timeout 120s && ./bin/tsv run --gc-stats examples/collections.tsv`
Expected: verde salvo as 3 pré-existentes; GC stress (`TestExamplesSameOutputCollectingOnEveryAllocation`) passa; `collections.tsv` continua imprimindo a mesma saída (seu `--gc-stats` pode mudar em `peak`/`allocated`; anotar antes/depois no relatório: antes era `peak=517B allocated=517B`).

- [ ] **Step 7: Commit**

```bash
git add vm/value.go vm/machine.go vm/heap.go vm/stdlib_ops_test.go vm/machine_test.go vm/heap_test.go
git commit -m "Store number-only arrays as []float64"
```

---

### Task 3: Natives, JSON e periferia sobre as duas formas

**Files:**
- Modify: `vm/array.go` (todas as 16 natives + `reduceSeed`), `vm/json.go` (`build` ~570 `case "a"`; `buildAny` ~648; `stringifyValue` ~739 e `writeList`; ~785 Buffer; ~802/806 Map/Set), `vm/bytes.go` (280, 317-319, 325, 332, 457), `vm/promise.go` (`numsValue` ~167), `vm/hostnatives.go` (24-26), `vm/http.go` (61-62 `stringsOf`), `vm/object.go` (227-233 Headers inspect), `vm/dotenv.go` (240-308), `vm/url.go` (394), `vm/string.go` (272, 288)
- Create: `vm/array_test.go`
- Modify (tests): `vm/native_test.go` (`nums` ~74 → compacto; novo `boxed(...)`; cíclicos ~242 e ~408 usam `boxed`), `vm/heap_test.go` (~44, 61-62: literais `&Array{Elems: ...}` continuam válidos — são boxed)

**Interfaces:**
- Consumes: `Len/At/Set/Append/Slots/compact/newNumArray/slotBytes` da Task 2.
- Produces: `numsValue` devolve compacto; `Bytes.toArray`, `Fs.stat` (via `hostValue → numsValue`) e `JSON.parse<number[]>` produzem compacto; `slice`/`reverse`/`fill`/`sortNumbers` preservam a forma; `concat` de duas compactas é compacta, de formas diferentes é boxed; `shift`/`unshift`/`pop`/`at`/`indexOf`/`lastIndexOf`/`includes`/`join`/`reduceSeed` funcionam nas duas.

- [ ] **Step 1: Programa de referência e tabela**

Criar `vm/array_test.go` com `TestCompactAndBoxedAgree`: para cada caso `{native, receiver []float64, rest []Value, want string}` roda a native duas vezes, uma com `nums(...)` (compacto) e outra com `boxed(...)` (mesmos números em `Elems`), e exige `show(result)` igual nos dois e igual a `want`. Casos: `pop` de `[1,-0]` → `-0`; `shift` de `[1,2]` → `1` e receptor `[ 2 ]`; `unshift(9)` → `3` e receptor `[ 9, 1, 2 ]`; `at(-1)`; `slice(1)`; `concat(nums(4))` → `[ 1, 2, 4 ]` e `compact()` true; `concat(boxed(4))` → mesmo texto e `compact()` false; `indexOf(NaN)` → `-1`; `includes(NaN)` → `true`; `includes(-0)` com receptor `[0]` → `true`; `lastIndexOf(2)` em `[2,1,2]` → `2`; `join("-")` em `[1,NaN]` → `'1-NaN'`; `reverse`; `fill(7)`; `sortNumbers` em `[3,NaN,1]` → `[ 1, 3, NaN ]`; `reduce` seed de `[5]` → `5`. Em `cli/e2e_test.go` (ou um teste novo `TestNumberArrayReferenceProgram` em `vm/array_test.go` usando `compiler.Build` em `package vm_test` — escolha do implementador; o controlador prefere `vm_test` para não depender do binário): compilar e rodar o programa de referência das Global Constraints e comparar a saída byte a byte com as seis linhas listadas lá. `TestJSONNumberArraysAreCompact` (`vm_test`): `JSON.parse<number[]>("[1,2]")` seguido de `includes(2)`/`stringify` dá `true` e `[1,2]`; e, em `package vm`, `m.build` com schema `{"k":"a","e":[{"k":"n"}]}` devolve `compact()` true, com `{"k":"a","e":[{"k":"u",...}]}` ou `(number|null)` devolve false.

- [ ] **Step 2: Rodar e ver falhar**

Run: `go test ./vm -run 'TestCompactAndBoxedAgree|TestJSONNumberArrays|TestNumberArrayReferenceProgram' -count=1 -timeout 60s`
Expected: FAIL (`boxed` undefined; `nums` ainda cria boxed; natives leem `Elems` e veem 0 elementos num compacto).

- [ ] **Step 3: `vm/array.go`**

Cada native ganha o ramo compacto onde a operação é sobre números, e usa os métodos onde é genérica:
- `pop`: `if a.nums != nil { n := len(a.nums); ...; v := a.nums[n-1]; a.nums = a.nums[:n-1]; return Num(v) }`.
- `shift`/`unshift`/`at`/`reverse`/`fill`: ramo compacto espelhando o boxed sobre `a.nums` (`fill` faz `asNum(rest[0])`).
- `slice`: compacto → `&Array{nums: append([]float64{}, a.nums[from:to]...)}` (vazio → `nums: []float64{}`); boxed como hoje.
- `concat`: `if a.nums != nil && other.nums != nil { nums: append(append(make([]float64,0,...), a.nums...), other.nums...) }`; senão `Elems: append(append(..., a.Slots()...), other.Slots()...)`.
- `indexOf`/`lastIndexOf`: compacto compara `a.nums[i] == asNum(rest[0])` (NaN nunca igual, -0 == 0: igual a `strictEqual`); `includes`: `x == y || (math.IsNaN(x) && math.IsNaN(y))` (= `sameValueZero`).
- `sortNumbers`: compacto → `sort.SliceStable(a.nums, func(i, j int) bool { x, y := a.nums[i], a.nums[j]; return x < y || (!math.IsNaN(x) && math.IsNaN(y)) })`.
- `join`: já via `joinArray` (Task 2). `reduceSeed`: `a.At(0)` / `a.At(a.Len()-1)` e `a.Len() == 0`.
- `arrFn` e `sortStrings` inalterados.

- [ ] **Step 4: Periferia**

`vm/promise.go` `numsValue`: `a := &Array{nums: append([]float64(nil), xs...)}` (cópia; `xs` veio do host). `vm/bytes.go`: 280 e 325/332/457 iteram com `Len()/At()` (`bytesOf(a.At(i))`); 317-319 `Bytes.toArray` → `newNumArray(len(b))` preenchendo `nums`. `vm/json.go`: `build` `case "a"`: `if t.Elems[0].Kind == "n" { a := newNumArray(0); a.nums = make([]float64, 0, len(n.elems)); for ... { a.nums = append(a.nums, e.num) }; m.heap.register(Ref(a)); return Ref(a) }` (o nó já foi validado contra o schema, então `e.kind == 'n'`); `stringifyValue` `KindArray` → `writeList(sb, asArr(v).Slots(), ...)`; 785 Buffer e 802/806 Map/Set/`items` inalterados (criam boxed com `Elems` explícito; os `asArr(...).Elems` ali viram `.Slots()`). `vm/http.go` `stringsOf`, `vm/object.go` Headers, `vm/dotenv.go`, `vm/url.go`, `vm/string.go`, `vm/hostnatives.go`: trocar `range x.Elems`/`len(x.Elems)`/`x.Elems[i]` por `Slots()`/`Len()`/`At(i)` onde o array vem do programa; construções com `Elems: []Value{...}` ficam (são de strings).

- [ ] **Step 5: Testes auxiliares**

`vm/native_test.go`: `nums(xs ...float64) *Array` passa a devolver `&Array{nums: append([]float64{}, xs...)}`; novo `boxed(xs ...float64) *Array` com `Elems` de `Num`; os dois cíclicos (~242, ~408) usam `boxed(1)`. Conferir que nenhum outro teste faz `.Elems = append(nums(...).Elems, ...)` (`grep -n 'nums(' vm/*_test.go`).

- [ ] **Step 6: Rodar tudo**

Run: `./tsv.sh test && go test ./... -count=1 -timeout 120s`
Expected: verde salvo as 3 pré-existentes; em particular `cli/gc_test.go` inteiro (`TestGCCollectsCyclesAndStaysBounded` com `peak ≤ 4 MiB` e `TestMemoryLimitCountsNativeArrayGrowth`), `vm/gcstress_test.go`, `vm/json*_test.go`, `vm/bytes_test.go`, `vm/stdlib2_test.go`.

- [ ] **Step 7: Commit**

```bash
git add vm/array.go vm/json.go vm/bytes.go vm/promise.go vm/hostnatives.go vm/http.go vm/object.go vm/dotenv.go vm/url.go vm/string.go vm/array_test.go vm/native_test.go
git commit -m "Teach the array natives and JSON both array forms"
```

---

### Task 4: Benchmark `numeric`, medição, spec e docs

**Files:**
- Create: `bench/numeric.tsv`, `bench/numeric.py`, `bench/numeric.go` (os três já validados pelo controlador estão em `/tmp/numeric-bench.wxGf/`; copiar de lá se ainda existirem, senão reescrever pelo texto abaixo)
- Modify: `spec/bytecode.md` ("Memory": uma frase), `spec/decisions.md` (nova `## Stage 11d: compact number arrays (taken without consultation)`), `docs/packages/vm.mdx` (tabela de representação ~74; seção "Desempenho" ~181), `docs/roadmap.mdx` (~24: nova linha `11d`), `AGENTS.md` (~98: nova linha `11d.`)

- [ ] **Step 1: Bench**

`bench/numeric.tsv` (header comment em inglês: `// Benchmark: number[] growth and sequential reads (unboxed array path).`): `const xs: number[] = []`; laço `i < 2000000` com `xs.push(i * 0.5)`; depois 5 varreduras `for (let i = 0; i < xs.length; i++) acc += xs[i]`; `console.log(acc)` → `4999997500000`. Gêmeos `.py` (lista + `append`, imprime `int(acc)` quando inteiro) e `.go` (`//go:build ignore`, `[]float64`, `fmt.Println(int64(acc))`). Conferir `./bin/tsv fmt --check bench/`, `gofmt -l bench/`, e que os quatro imprimem `4999997500000`.

- [ ] **Step 2: Medir**

Run: `make bench` ×3; anotar medianas de `numeric` (tsv/node/python/go) e de `objects`. Baseline em 633a648 (medido pelo controlador): numeric tsv 1,24 s / 136 MB; node 0,23 s / 138 MB; python 0,77 s / 88 MB; go 0,44 s / 58 MB.
Expected: `numeric` tsv ≤ 0,5 s e rss ≤ 70 MB; `objects` igual ou melhor; `fib`, `strings`, `async`, `hello` inalterados (±ruído). Se `numeric` não baixar de 0,7 s, perfilar com `TSV_CPUPROFILE` e reportar o topo antes de seguir.

- [ ] **Step 3: Spec, decisões e docs**

`spec/bytecode.md` "Memory": após a frase dos 16 bytes, "An array whose literal carried repr `2` stores its elements as unboxed float64 (8 bytes each, no pointers); every other array stores 16-byte values." `spec/decisions.md`, nova seção com estes bullets (inglês): (1) only `number[]` gets the compact form (tuples of numbers included); `boolean[]`/`i32[]`/`i64[]` stay boxed; (2) the form is fixed at creation from the `ARRAY_LIT` repr; `concat` of mixed forms is boxed; (3) `NEW_ARRAY` rejects repr 2 (elements start as null); (4) `--gc-stats` counts 8 bytes per compact slot: `live`/`peak`/`allocated` of programs with `number[]` are lower than before (give `bench/numeric.tsv` peak before/after); (5) `JSON.parse<number[]>`, `Bytes.toArray`, `Fs.stat` and host `[]float64` results are compact; (6) strings were measured and left for a later stage (split/formatting dominate, not the box); (7) closing measurement with the medians from Step 2. `docs/packages/vm.mdx`: linha `T[]` da tabela vira "`*Array` (`Elems []Value`, ou `nums []float64` para `number[]`), uma referência"; "Desempenho": acrescentar a linha `numeric` à tabela com as medianas e uma frase sobre o que mudou; atualizar o bullet "arrays de `number`..." dos próximos degraus para feito e manter os outros dois. `docs/roadmap.mdx`: `| 11d | Arrays de \`number\` sem boxing (\`[]float64\`), bench \`numeric\` | concluída |` após a 11c. `AGENTS.md`: `11d. Arrays de \`number\` compactos. *(feito: \`repr 2\`, \`vm/array.go\`, \`bench/numeric.tsv\`)*` após a 11c.

- [ ] **Step 4: Suíte final**

Run: `./tsv.sh test && go test ./... -count=1 -timeout 120s && make examples`
Expected: verde salvo os pré-existentes (3 testes `cli`; `make examples` para em `examples/modules`).

- [ ] **Step 5: Commit**

```bash
git add bench/numeric.tsv bench/numeric.py bench/numeric.go spec/bytecode.md spec/decisions.md docs/packages/vm.mdx docs/roadmap.mdx AGENTS.md docs/superpowers/specs/2026-11-30-number-arrays-design.md docs/superpowers/plans/2026-11-30-number-arrays.md
git commit -m "Add the numeric benchmark and record stage 11d"
```
