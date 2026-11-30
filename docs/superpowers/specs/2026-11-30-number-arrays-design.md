# Etapa 11d: arrays de `number` compactos

## Intenção

Um `number[]` de 2 milhões de elementos gasta 29 % do tempo no GC do Go varrendo 32 MB de
slots de 16 bytes atrás de ponteiros que nunca existem, e mais 14 % em `memmove` ao crescer.
Guardar esses arrays como `[]float64` elimina a varredura (o Go ignora fatias sem ponteiros),
corta a memória pela metade e tira o `kindOf` do caminho quente de `ARRAY_GET`. Spike fora do
repositório (2 M elementos, 5 varreduras): `[]Value` 280–480 ms, 173 MB; `[]float64` 98–109 ms,
82 MB.

O dono vai usar a linguagem em aplicações empresariais; código numérico com arrays é comum e o
benchmark `objects` ainda está 1,5× atrás do Node.

## Objetivos

- `number[]` (e tuplas só de `number`) ocupam 8 bytes por elemento e não têm ponteiros.
- Nenhuma mudança observável por programas `.tsv`: mesma saída, mesmos traps, mesma identidade
  (`===`), mesmos resultados de `indexOf`/`includes`/`sort`/`join`/`JSON.stringify`.
- Bytecode antigo (`repr` 0/1) carrega e roda igual.

## Não objetivos

- `boolean[]`, `i32[]`, `i64[]` compactos: quase não aparecem em TS típico; três formas a mais
  por quase nada.
- Strings sem box: o perfil de `strings` mostra o custo em `split`/`makeslice`/formatação de
  número, não no `strBox`. Fica para uma etapa própria, com medição própria.
- Arrays de objetos (`Point[]`) continuam `[]Value`: são ponteiros de verdade.

## Anti-objetivos

- Uma forma compacta que vaze para a linguagem (um tipo `Float64Array` novo). O usuário escreve
  `number[]` e só isso.
- Quebrar `--gc-stats` sem registrar: a contabilidade muda (8 bytes/slot em vez de 16) e isso vai
  para `spec/decisions.md`.

## Restrições

- Sem mudança de opcode. O formato `.tsvc` fica na versão 5; o byte `repr` ganha o valor `2`
  como refinamento compatível (um loader antigo rejeitaria `2`; um loader novo aceita 0/1/2).
- `unsafe` continua só em `vm/value.go`.
- `NativeFunc` mantém a assinatura; a stdlib em `.tsv` não muda (acessa arrays só por opcode).
- Loop não recursivo, frames na pilha da fiber, tudo como está.
- Go 1.21.

## Abordagens consideradas

| | Como | Contra |
|---|---|---|
| A. `repr = 2` no bytecode **(escolhida)** | o compilador marca `number`-only; a VM escolhe a forma na criação | toca spec, verificador, disasm e testes de repr |
| B. Decidir pelo primeiro elemento em runtime | sem mudança de bytecode | `const xs: number[] = []` (o caso principal) nasce boxed e fica boxed |
| C. Converter sob demanda (boxed → compacto no primeiro `push` de número) | sem bytecode novo | duas formas **e** transições; um array mutável compartilhado muda de forma por baixo de outro alias |

A foi escolhida porque o compilador já sabe o tipo do elemento com certeza (tipagem estática,
sem `any`), e porque o byte `repr` já existe no formato "para o coletor" — `2` é só um `0` mais
preciso.

## Desenho

### Compilador

`repr(elem)` em `compiler/codegen.go` é usado por **arrays e por campos de classe**
(`codegen_class.go`). Só o caminho de array muda: uma função nova `arrayRepr(elem)` devolve
`vm.ReprNumber` (2) quando todo membro de `elem` widen para `TypeNumber` e `elem` não é nullable,
e cai em `repr(elem)` nos outros casos. Campos continuam 0/1 (não há campo compacto; o
verificador segue rejeitando 2 em campo). Literais de tupla já passam pela união dos elementos,
então `[number, number]` também vira `2`.

`NEW_ARRAY` com `repr = 2` é **rejeitado pelo loader**: a spec promete elementos `null`, que a
forma compacta não representa; o compilador nunca emite `NEW_ARRAY`; e o significado de um
futuro `new Array<number>(n)` fica para uma decisão explícita, não para um "preenche com 0"
implícito agora.

### Bytecode e loader

- `spec/bytecode.md`: `repr` é `0` value, `1` pointer, `2` number (float64 only, `ARRAY_LIT`
  apenas); `NEW_ARRAY` aceita 0/1; descritores de campo de objeto continuam 0/1. Nota em
  "Changes" (sem bump de versão, como a etapa 13).
- `vm/opcode.go`: `ReprNumber Repr = 2`. `vm/verify.go`: aceita `2` só em `ARRAY_LIT`; rejeita em
  `NEW_ARRAY` (mensagem própria) e em campos. `vm/disasm.go`: imprime `num`.

### VM

```go
type Array struct {
    gcHeader
    Elems []Value   // forma geral
    nums  []float64 // forma compacta; exatamente uma das duas é não-nil (ou ambas nil = vazio geral)
}
```

Um array compacto vazio é `nums = []float64{}` (não-nil), para que a forma sobreviva a `pop`
até zero. Métodos em `vm/value.go`, inline-áveis:

```go
func (a *Array) Len() int
func (a *Array) At(i int) Value          // Num(a.nums[i]) ou a.Elems[i]
func (a *Array) Set(i int, v Value)      // asNum(v) na forma compacta
func (a *Array) Append(v Value)
func (a *Array) Slots() []Value          // cópia boxed da forma compacta; a própria fatia na geral
func (a *Array) compact() bool
```

Caminho quente (`ARRAY_GET/SET/PUSH/LEN` em `exec`): `if a.nums != nil { ... } else { ... }`
direto, sem chamar os métodos, para o compilador Go não introduzir chamada.

`sizeOf`: `arrayBase + 8*len(nums)` na forma compacta. `collect`: a forma compacta é folha
(sem `visit`). `poison`: zera as duas fatias. `track` em `ARRAY_PUSH`: 8 na compacta. A
contabilidade de crescimento em `callNative` (`unshift`) mede `Len()` antes e depois e conta 8
ou 16 bytes conforme a forma; `TestMemoryLimitCountsNativeArrayGrowth` em `cli/gc_test.go` tem
de continuar passando.

Invariante: exatamente uma de `Elems`/`nums` é não-nil (ou ambas nil para um array geral
vazio). Testes que montam arrays à mão (`vm/native_test.go` cíclicos em ~242 e ~408 fazem
`nums(1)` e depois `append(.Elems, Ref(self))`) precisam de um helper boxed (`boxed(...)`) para
não violar o invariante; `nums(...)` passa a criar a forma compacta.

Natives (`vm/array.go`, 34 sites): `pop/shift/unshift/at/reverse/fill/indexOf/lastIndexOf/
includes/sortNumbers` ganham um ramo compacto que opera em `[]float64` direto (`indexOf` com
`==`, `includes` com `==` ou ambos NaN, sort com `sort.Float64s`-like estável e NaN no fim);
`slice`/`concat` preservam a forma do receptor (`concat` de compacto com boxed produz boxed);
`join` e `reduceSeed` usam `At`. `Bytes.toArray`, `numsValue`, `Fs.stat` produzem compacto.
`Bytes.fromArray`/`setArray`/`concat`-de-Bytes leem com `At`. JSON: `build` para schema `a`
com `Elems[0].Kind == "n"` produz compacto; `stringify`/`inspect`/`joinArray` iteram com `Slots()`
(caminho frio; a cópia é aceitável). `stringsOf`, dotenv, url, Headers: `Slots()` ou `At`.

### Testes

- `vm/array_test.go` (novo): para cada native, o mesmo caso na forma compacta e na boxed dá a
  mesma saída (tabela dirigida por `nums(...)` que agora cria compacto e `vals(...)` que cria
  boxed).
- `vm/machine_test.go`: `ARRAY_LIT num, 3` + `GET/SET/PUSH/LEN` em bytecode manual; `ARRAY_SET`
  com índice inválido mantém o trap; `pop` até vazio e `push` de novo mantém a forma.
- Verificador: `repr = 2` aceito em `ARRAY_LIT`, rejeitado em campo; `repr = 3` rejeitado.
- GC stress sobre `examples/` continua idêntico; `cli/gc_test.go` (`peak ≤ 4 MiB`) continua
  passando (o `pad: number[]` fica menor, não maior).
- `make bench`: `objects` deve cair; novo `bench/numeric.tsv` (2 M `push` + 5 somas) com gêmeos
  `.py`/`.go`, meta ≤ 0,5 s (hoje 1,38 s, 117 MB → esperado ~60 MB).

### Spec e docs

`spec/bytecode.md` (repr, Memory: "arrays of `number` are stored unboxed"), `spec/decisions.md`
("Stage 11d", inclusive a mudança de `--gc-stats`), `docs/packages/vm.mdx` (tabela de
representação + Desempenho), `docs/packages/bytecode.mdx` (`num` no disasm), roadmap e AGENTS.md.

## Decisões já tomadas (pelo controlador, em nome do dono)

- Só `number[]`; tuplas de `number` incluídas por consequência.
- `repr = 2` sem bump de versão do `.tsvc`.
- `--gc-stats` passa a contar 8 bytes por slot compacto; registrado como mudança de
  contabilidade, não de semântica.
- Caminho frio (inspect, JSON.stringify, join) pode materializar uma cópia boxed.
- `NEW_ARRAY repr=2` rejeitado no loader (ver "Bytecode e loader"); `repr()` de campos de
  classe não muda.
- Formas mistas não existem para programas compilados: o checker é invariante em `T[]`
  (`number[]` não aceita `(number | null)[]` nem tuplas), e a forma é fixada na criação; só
  bytecode manual ou `.tsvc` antigo (`repr 0` para `number[]`) produz um `number[]` boxed, o que
  custa velocidade, não correção. `concat` de formas diferentes devolve boxed.

## O que fica para quem implementa

- Se `Slots()` deve cachear a cópia (não: arrays são mutáveis; copiar a cada chamada).
- A ordem dos ramos no `exec` e se vale um `//go:nosplit`-like hint (não; medir primeiro).
- Nome exato do mnemônico do disasm (`num`) e do bench (`numeric`).
