# Proposta de etapas 59 a 67: interpretador mais rápido, tier intermediário e JIT interno

Estado: **proposta**, para o dono decidir. Nada aqui foi implementado.
Base: `develop` em `9d49c66` (2026-12-21), bytecode v12.

O pedido: um JIT **dentro da VM**, em Go, sem LLVM nem Cranelift, rodando em Linux e macOS, em
x86-64 e arm64 (Apple silicon incluído). As melhorias do relatório de performance de 2026-12-21
([TSV-VM: ideias para acelerar a VM](https://claude.ai/artifact/RrNrKwqvzkXYQXqJ7quGmN)) entram
como etapas **anteriores** ao JIT: quase todas também aceleram o código que o JIT ainda não
compila, e algumas são pré-requisito dele.

Os trechos marcados com ✅ foram conferidos no código ou no binário da `develop`. Os números de
ganho marcados com 🔮 são **estimativas**, não medições.

## 1. Onde estamos (medido de novo na `develop`)

Tempo de parede em segundos, mediana de 3 execuções do `.tsvc` já compilado, no mesmo container
de 4 núcleos do relatório. Os números da `develop` batem com os da `main` usados no relatório,
então as conclusões dele continuam valendo ✅.

| Benchmark | O que exercita | `main` (relatório) | `develop` | Java 21 | Go |
|---|---|---|---|---|---|
| `loop` | 50M iterações com `%` | 7,495 | 7,248 | 0,204 | 0,043 |
| `loop2` | 50M iterações com `*` | 2,238 | 2,237 | 0,159 | 0,040 |
| `fib` | `fib(30)` recursivo | 0,133 | 0,145 | 0,045 | 0,006 |
| `calls` | interface, closures | 0,418 | 0,437 | 0,062 | 0,012 |
| `numeric` | `number[]`, push e leitura | 0,794 | 0,726 | 0,140 | 0,149 |
| `objects` | classes, métodos, `Map` | 0,153 | 0,177 | 0,076 | 0,020 |
| `strcat` | concatenação, `join` | 0,172 | 0,214 | 0,114 | 0,066 |

Achados do relatório conferidos na `develop` ✅:

- `REM_NUM` ainda chama `math.Mod` (`vm/machine.go:544`).
- `push` ainda testa `append` a cada valor, e `m.steps++` roda a cada instrução (`vm/machine.go:479`).
- `let` de topo ainda vira global com teste de TDZ a cada leitura (`LOAD_GLOBAL`, `vm/machine.go:997`).
- O laço de `loop2` gera **14 instruções por iteração** (disasm abaixo), ~44,7 ns por iteração,
  ~3,2 ns por instrução. O Node faz a iteração inteira em ~1,5 ns.

```
0018  LOAD_LOCAL 0 ; PUSH_CONST #1 ; LT_NUM ; JUMP_IF_FALSE 0069
0032  LOAD_GLOBAL 0 ; LOAD_LOCAL 0 ; PUSH_CONST #2 ; MUL_NUM ; ADD_NUM ; STORE_GLOBAL 0
0052  LOAD_LOCAL 0 ; PUSH_CONST #3 ; ADD_NUM ; STORE_LOCAL 0 ; JUMP 0018
```

## 2. O que a VM já tem e muda o desenho do JIT

Um JIT de JavaScript (V8, JSC) gasta a maior parte do esforço descobrindo tipos e formatos de
objetos. O TSX-VM já resolve boa parte disso antes de rodar, o que deixa o JIT bem menor.

| Já existe | Consequência para o JIT | Onde |
|---|---|---|
| Bytecode **tipado** (`ADD_NUM`, `ADD_I32`, `EQ_STR`...) | o JIT não precisa de guard de tipo em aritmética; o feedback de tipo serve para outras coisas (inteiro dentro de `number`, alvo de chamada) | `vm/opcode.go` |
| Verificador com tipo de cada slot em cada `pc` | o JIT sabe, sem profiling, se um slot guarda número, string ou objeto, e onde há ponteiro | `vm/verify*.go`, `vm/vtype.go` |
| Formato do objeto fixo no `NEW` (`Shape`, `Fields []Value`), sem propriedade em runtime | não precisa de *hidden classes*: o `Shape` já é a chave do cache inline; `GET_FIELD` é índice direto | `vm/object.go` |
| Interfaces por itable (`itableFor`) | `INVOKE_INTERFACE` e `GET_PROP` são o único ponto polimórfico de verdade, e é ali que o cache inline rende | `vm/object.go` |
| `Function.expect`, preenchido pelo verificador e não serializado | precedente para guardar dados por instrução fora do `.tsvc` (feedback, caches, código quickened) | `vm/program.go:166` |
| `BREAK` existe só na cópia privada do debugger | precedente para **opcodes internos** que nunca vão para o arquivo | `vm/machine.go`, `spec/debug.md` |
| Frames e pilha de operandos na heap (`frame`, `Fiber.stack`), loop não recursivo | um JIT **compatível com o frame** troca de modo em qualquer instrução, então deopt e OSR do baseline ficam triviais | `vm/machine.go:52`, `vm/fiber.go` |
| `await` move o frame para outra fiber (`suspend`) | o código JIT sai para o interpretador em `AWAIT`/`YIELD`; não precisa saber suspender | `vm/fiber.go:247` |
| Registro de todos os objetos da heap (`Heap.objs`) mantém cada objeto vivo para o GC do Go | é o que permite ao código JIT gravar ponteiros sem a barreira de escrita do Go (seção 5, D1) | `vm/heap.go` |
| Arrays de `number` compactos (`repr 2`) | `ARRAY_GET`/`ARRAY_SET` em `number[]` viram load/store de `float64` com bounds check | `vm/array.go` |

## 3. Linhas propostas para `docs/roadmap.mdx` e `AGENTS.md`

A `develop` vai até a etapa 58. A numeração continua daí.

| # | Etapa | Estado |
|---|---|---|
| 59 | Benchmarks de performance: `loop`, `loop2`, `calls`, `strcat` em `bench/` com gêmeos em Go e Python, `make bench` sem `/usr/bin/time`, comparação contra uma linha de base | proposta |
| 60 | Interpretador mais rápido, sem mudar o bytecode: `REM_NUM` inteiro, registradores locais no `exec`, `push` sem `append`, contagem de passos só em saltos para trás, `let` de topo como local, ajuste do GC do Go, frame e `NEW` com menos alocação, `ARRAY_PUSH`, PGO | proposta |
| 61 | Strings sem caixa (`{ponteiro, tamanho}`) e papel do coletor da VM | proposta, depende de D1 |
| 62 | Tier intermediário: quickening para opcodes internos (superinstruções), caches inline em chamadas de interface, virtuais e closures | proposta |
| 63 | Profiling e feedback de tipos: contadores por função e por laço, vetor de feedback por instrução, `--jit-stats` | proposta |
| 64 | Infraestrutura do JIT: assemblers arm64 e x86-64 em Go, memória executável W^X (Linux e macOS), trampolim em assembly Go, protocolo de saída | proposta |
| 65 | JIT baseline compatível com o frame, arm64 e x86-64 | proposta |
| 66 | Guards, deopt e OSR: especulação de inteiro, cache inline compilado, entrada em laço quente | proposta |
| 67 | Tier otimizante: IR SSA, inlining, números sem caixa em registradores, alocação de registradores, deopt com reconstrução de frames | proposta (mais adiante) |

### Ordem e dependências

```
59 ──► 60 ──► 62 ──► 63 ──► 65 ──► 66 ──► 67
        │             ▲      ▲
        └──► 61       │      │
              (D1)    64 ────┘   (64 pode começar em paralelo com 60-63)
```

- **59 primeiro**: sem os benchmarks em `bench/` não dá para provar ganho nem pegar regressão.
- **60 antes de tudo**: é o melhor ganho por esforço, não muda formato nem decisão registrada, e
  o JIT continua dependendo do interpretador para todo código frio e para cada saída.
- **62 e 63 antes do baseline**: o baseline lê os caches inline e o feedback que eles criam.
  Sem eles, o baseline só remove o custo de dispatch.
- **64 pode começar cedo**, em paralelo, porque é infraestrutura isolada em `vm/jit/` e começa por
  um *spike* que valida as perguntas de risco (seção 5) antes de qualquer investimento grande.
- **67 é opcional**: o baseline com guards (65 e 66) já deve deixar os laços na faixa do Java.

## 4. Etapas no formato de `spec/decisions.md`

### Stage 59: benchmarks de performance

| Topic | Scope |
|---|---|
| Benchmarks | `bench/loop.tsv`, `loop2.tsv`, `calls.tsv`, `strcat.tsv` (os de `perf-bench/`), cada um com `.go` e `.py` |
| `make bench` | medir com `time` do shell ou um pequeno medidor em Go (`bench/run`) em vez de `/usr/bin/time`, que falta em alguns ambientes; mediana de N execuções |
| Linha de base | `bench/baseline.json` com os tempos da `develop`; `make bench-compare` mostra a variação por benchmark e falha acima de um limiar (ex.: +10%) |
| PGO | `make pgo` passa a incluir os benchmarks novos |
| Bytecode | nenhuma mudança |

### Stage 60: interpretador mais rápido (itens 1, 2, 3, 4a, 7a e 8 do relatório)

| Topic | Scope |
|---|---|
| `REM_NUM` | caminho rápido quando `a` e `b` são inteiros exatos (\|x\| < 2^53, `b ≠ 0`): `int64(a) % int64(b)`, com `-0` para dividendo negativo e resto zero; o resto cai em `math.Mod`. Medido no relatório: `loop` 7,37 s → 3,37 s |
| Registradores no `exec` | `pc`, `sp`, `stack`, `code`, `lbase` em variáveis locais; gravados de volta antes de `call`, `ret`, nativos, traps, `await`, `yield` e alocações que podem coletar. 🔮 1,3x a 1,8x em todo código |
| `push` | capacidade `MaxStack` garantida também no frame de entrada e nas fibers; `push` vira `stack[sp] = v; sp++` |
| Passos | `m.steps` só em saltos para trás e chamadas, onde o orçamento do `YIELD` é consultado de fato |
| `let` de topo | local do `<module>` quando nenhuma função o lê; quando lido, o compilador prova a inicialização e omite o teste de TDZ. Só codegen, opcodes existentes |
| GC do Go | `debug.SetGCPercent(200..400)` no `cli` quando não há `--max-memory` (o `cli/gctune.go` da etapa 54 já faz isso durante a compilação). Medido: `numeric` 0,85 → 0,69 s com `GOGC=400` |
| `NEW` | `Object` e `Fields` numa alocação só para objetos pequenos |
| Chamadas | reaproveitar o slot de `m.calls` em vez de copiar 80 bytes por `append` |
| `ARRAY_PUSH` | crescer em dobro até um teto em `number[]` grande (`memmove` é 18% de `numeric`) |
| PGO | regenerar `cli/default.pgo` no fim da etapa |
| Bytecode | nenhuma mudança |

### Stage 61: strings sem caixa e papel do coletor da VM (itens 4b e 7b do relatório)

| Topic | Scope |
|---|---|
| Strings | `Value` de string passa a ser `{ponteiro para os bytes, tamanho}` sem `strBox` (o `ponytail:` de `vm/value.go`); o cache de índices UTF-16 vai para uma tabela lateral só para strings longas não ASCII |
| Coletor da VM | **depende de D1.** Se o JIT seguir a opção A (recomendada), o registro `Heap.objs` **não** pode ser desligado: ele é o que mantém vivo o que o JIT grava sem barreira. Nesse caso o item 4b do relatório é recusado e a etapa só reduz o custo do registro (por exemplo, registrar em blocos) |
| Decisão alterada | Stage 11c (strings em `strBox`) |
| Bytecode | nenhuma mudança |

### Stage 62: tier intermediário (quickening e caches inline)

O que o relatório chamava de superinstruções (item 5) entra aqui **sem mudar o `.tsvc`**: a VM
reescreve o código verificado numa cópia interna, como o debugger já faz com `BREAK`.

| Topic | Scope |
|---|---|
| Onde fica | `Function.qcode []byte`, cópia de `Code` criada quando a função passa de um limiar de execuções (ex.: 2 chamadas ou 1 laço). `Code` continua sendo o bytecode verificado e o que o `disasm`, o debugger e o hot reload veem. Nunca serializado |
| Opcodes internos | faixa reservada no fim de `Opcode` (como `OpBreak`), rejeitada pelo loader e pelo verificador num `.tsvc`. Mesmo tamanho ou menor que a sequência original, com `NOP` de preenchimento, para que os `pc` (tabela de linhas, handlers, alvos de salto) não mudem |
| Superinstruções | `INC_LOCAL_NUM x, c` (`i++`), `JUMP_IF_NOT_LT_LOCAL_CONST x, c, t` (teste do `for`), `GET_THIS_FIELD s` (`this.x`), `<op>_NUM_LOCALS a, b`, `REM_NUM_INT` quando o feedback viu só inteiros. Escolhidas pelas sequências mais frequentes do disasm de `bench/` e `stdlib/` |
| Caches inline | um slot por ponto de chamada, ao lado de `Function.expect`: `INVOKE_INTERFACE`, `GET_PROP`/`SET_PROP` em interface guardam o último `Shape` e a itable (monomórfico), até 4 (polimórfico), depois megamórfico (caminho atual). `INVOKE_VIRTUAL` guarda `Shape` → `*Function`. `CALL_CLOSURE` guarda o último `*Function` e o resultado de `expectResult` |
| Shapes | sem *hidden classes*: o `*Shape` do objeto já é a chave do cache, e objetos literais já têm shape por local de criação |
| Invalidação | hot reload (`vm/hotreload.go`) descarta `qcode` e caches das funções trocadas; o debugger usa o `Code` original |
| Debug | `tsv disasm --quickened` (ou `TSV_TRACE_QUICKEN=1`) mostra a cópia interna |
| Bytecode | nenhuma mudança de formato; opcodes internos documentados em `spec/bytecode.md` numa seção "Internal opcodes" |

🔮 `loop2` de 14 para ~6 instruções por iteração; `calls` 20% a 35% mais rápido.

### Stage 63: profiling e feedback de tipos

| Topic | Scope |
|---|---|
| Contadores | por função: chamadas; por salto para trás: iterações (o mesmo ponto onde a etapa 60 conta passos). Disparam quickening (62), baseline (65) e otimizante (67) |
| Vetor de feedback | `Function.feedback`, um slot por instrução que interessa, não serializado: |
| ↳ aritmética `number` | "só vi inteiros int32" em `ADD/SUB/MUL/REM/DIV_NUM` e em índices de array |
| ↳ chamadas | shapes vistos em `INVOKE_INTERFACE`/`INVOKE_VIRTUAL`/`GET_PROP`, funções vistas em `CALL_CLOSURE` (é o estado do cache inline da 62) |
| ↳ arrays | representação vista em `ARRAY_GET/SET` (`number[]` compacto ou genérico) |
| ↳ desvios | contagem de cada lado de `JUMP_IF_*` e de `JUMP_IF_NULL` (para o otimizante dispor blocos frios fora do caminho) |
| Custo | o interpretador só grava feedback no `qcode` (funções já quentes); o código frio não paga nada |
| Observabilidade | `tsv run --jit-stats`: funções por tier, deopts por motivo, tempo de compilação; `TSV_JIT_TRACE=1` lista cada compilação e cada deopt com arquivo:linha |
| Bytecode | nenhuma mudança |

### Stage 64: infraestrutura do JIT

Começa por um **spike de 1 a 2 semanas** que responde às perguntas de risco da seção 5 num
programa mínimo (somar `number` num laço) em Linux x86-64, Linux arm64 e macOS arm64.

| Topic | Scope |
|---|---|
| Pacote | `vm/jit/` com `asm/amd64` e `asm/arm64`: assemblers próprios em Go (só as instruções usadas, com rótulos e *patching*), sem dependência nova. Testados contra encodings conhecidos |
| Memória executável | `mmap` RW, escrever, `mprotect` para RX (W^X: nunca escrita e execução ao mesmo tempo). Em arm64, `mmap` RWX falha e é preciso invalidar o cache de instruções (`DC CVAU`/`IC IVAU`/`DSB`/`ISB` em assembly no Linux; `sys_icache_invalidate` no macOS). Patching de caches inline em código já executável: volta a RW, escreve, RX, invalida |
| macOS | binário do `go build` não usa Hardened Runtime, então o `mprotect` basta. Para distribuição assinada e notarizada com Hardened Runtime: `mmap` com `MAP_JIT`, entitlement `com.apple.security.cs.allow-jit` e `pthread_jit_write_protect_np` (ou `pthread_jit_write_with_callback_np` com allowlist), chamados por `//go:cgo_import_dynamic` + trampolim em assembly, sem cgo, como o `golang.org/x/sys/unix` faz no darwin (D3) |
| Trampolim | `jit_amd64.s` e `jit_arm64.s`: `enter(code, ctx *jitCtx) exitCode`, salva os registradores que o Go espera preservados, **preserva o registrador `g`** (R14 em amd64, R28 em arm64), aponta um registrador fixo para `jitCtx` (pilha da fiber, `lbase`, constantes, globais, tags de escalares) |
| Pilha nativa | o código JIT não chama funções Go e usa só um quadro fixo reservado pelo trampolim; chamadas entre funções passam pelos frames da VM (`m.calls`), mantendo a regra do AGENTS.md de não usar a pilha do host para recursão |
| Protocolo de saída | o código JIT nunca chama o Go diretamente: ele **retorna** ao trampolim com um código (`exitReturn`, `exitCall`, `exitHelper n`, `exitDeopt pc`, `exitSafepoint`, `exitTrap`), o Go faz o trabalho e reentra. É o desenho do wazero (JIT de WebAssembly em Go puro), e evita o *unwinder* do Go atravessar quadros desconhecidos |
| Preempção e GC | o Go não preempta código sem *safepoint*; um laço JIT longo travaria o *stop-the-world* do GC e as goroutines do host (HTTP, timers). Cada salto para trás decrementa um contador em `jitCtx` e sai com `exitSafepoint` a cada ~10 µs, que é também onde o `YIELD` do scheduler entra |
| Plataformas | `GOARCH` amd64 e arm64 em Linux e macOS; outros alvos e `-tags nojit` compilam um stub e rodam só o interpretador |
| Bytecode | nenhuma mudança |

### Stage 65: JIT baseline compatível com o frame

| Topic | Scope |
|---|---|
| Modelo | um *template JIT* por instrução sobre o **mesmo frame do interpretador**: locais e operandos continuam em `Fiber.stack[lbase:]`, então trocar de modo em qualquer `pc` é só gravar o `pc` (como o Sparkplug do V8) |
| Cache do topo | dentro de um bloco básico, os operandos ficam em registradores (`float64` em registradores de ponto flutuante) e só vão para a pilha da VM no fim do bloco ou numa saída. Elimina quase todo `push`/`pop` |
| Escalares | `ADD_NUM` vira load dos bits, `fadd`, store dos bits e do ponteiro da tag estática `numTag`. `i32`, `i64`, `bool` iguais. Comparação + `JUMP_IF_*` viram compare-and-branch |
| Ponteiros | regra de D1: com a opção A, `LOAD/STORE_LOCAL`, `GET_FIELD`/`SET_FIELD` e `ARRAY_GET/SET` de referência gravam direto, porque todo ponteiro de heap está no registro da VM; strings entram no registro enquanto houver código JIT (ou depois da 61) |
| Compilado nativamente | locais, constantes, globais (sem TDZ quando a 60 provou), aritmética e comparação `number`/`i32`/`i64`, desvios, `GET_FIELD`/`SET_FIELD`, `ARRAY_GET/SET/LEN` em `number[]` compacto, `INVOKE_*` com o cache inline da 62 |
| Saída para o Go | alocação (`NEW`, arrays, closures, strings), `CALL_NATIVE`, `bigint`, exceções (`THROW` e traps saem com `exitTrap` e o `unwind` existente trata), `AWAIT`/`YIELD`/`GEN_*` (saem para o interpretador no mesmo `pc`) |
| Chamadas | `CALL` de função já compilada empilha o frame da VM e salta direto; sem código, sai com `exitCall` e o interpretador entra |
| Quando compila | função com N execuções ou laço com M iterações (63); compilação síncrona, rápida (linear no bytecode) |
| Fora | debugger (`tsv debug` e REPL desligam o JIT), funções geradoras (ficam no interpretador na primeira versão) |
| Stack traces | tabela `pc nativo → pc do bytecode` por função; erros continuam com arquivo, linha e coluna |
| Bytecode | nenhuma mudança |

🔮 `loop2` ~0,25 a 0,4 s; `fib` ~0,05 s; `calls` ~0,15 s.

### Stage 66: guards, deopt e OSR

| Topic | Scope |
|---|---|
| Deopt do baseline | trivial pelo frame compatível: grava os registradores do topo na pilha da VM, grava o `pc`, sai com `exitDeopt`, o interpretador continua |
| Guards | especulação por feedback: `number` como int32 (converte, compara, segue em inteiro; falha → deopt), shape no cache inline compilado, alvo do `CALL_CLOSURE`, `number[]` compacto |
| Política | cada guard que falha conta; acima de K falhas a função é recompilada sem aquela especulação (sem loop deopt/recompila) |
| OSR | quando um laço do interpretador passa do limiar e a função já tem código, entra no código no cabeçalho do laço (o frame é o mesmo, então não há transferência de estado). Resolve o caso de `<module>` com laço no topo, que só roda uma vez |
| `-0` e `NaN` | nenhuma especulação pode ser visível: `-0`, `NaN` e overflow de int32 saem do caminho inteiro por guard |
| Teste | `TSV_JIT=always` (limiar 0) e `TSV_JIT_STRESS=1` (todo guard falha uma vez) rodam a suíte inteira e os exemplos com saída idêntica à do interpretador |
| Bytecode | nenhuma mudança |

🔮 `loop` ~0,3 s (o `%` vira divisão inteira).

### Stage 67: tier otimizante (mais adiante)

| Topic | Scope |
|---|---|
| IR | SSA construída do bytecode verificado + feedback, com os tipos do verificador; blocos frios (desvios nunca tomados) viram deopt |
| Otimizações | inlining de chamadas monomórficas (função, virtual e interface pelo cache inline, closure pelo feedback), números sem caixa em registradores, int32 especulado, eliminação de bounds check em laços com índice provado, LICM, CSE de `GET_FIELD`, eliminação de alocação de objetos pequenos que não escapam |
| Registradores | alocação por *linear scan* |
| Deopt | cada guard leva um mapa de estado: quais valores vão para quais slots de **quantos frames da VM** (inlining cria frames na volta). O interpretador recebe frames normais |
| Compilação em segundo plano | a VM é single-thread, mas compilar é trabalho puro sobre bytecode e uma cópia do feedback: uma goroutine compila e o código é instalado num safepoint |
| Workers (etapa 57) | cada VM tem seu cache de código; compartilhar código entre workers fica para depois |
| Bytecode | nenhuma mudança |

🔮 laços numéricos na faixa de 1x a 2x do Java; `fib` ~0,02 s.

## 5. Riscos

| # | Risco | Mitigação |
|---|---|---|
| R1 | **Barreira de escrita do GC do Go.** Código gerado grava `Value` com ponteiro na memória do Go sem a barreira de escrita que o compilador do Go emitiria. Durante a marcação concorrente, o GC pode liberar um objeto ainda em uso | D1, opção A: tudo que o JIT pode gravar está no registro `Heap.objs`, que o mantém vivo; o coletor da VM, que só roda em safepoints onde o JIT já gravou todo o estado, decide quando soltar. Validar no spike com `GODEBUG=gccheckmark=1` e os testes de GC sob estresse rodando com `TSV_JIT=always` |
| R2 | **Internos do runtime do Go** (registrador `g`, ABI, sinais, preempção assíncrona, `SIGPROF` com PC desconhecido no `TSV_CPUPROFILE`) mudam entre versões | código JIT sem chamadas ao Go (protocolo de saída), trampolim pequeno em `.s`, CI em cada versão do Go suportada, `-tags nojit` como saída de emergência |
| R3 | **macOS** com Hardened Runtime ou mudanças de política (há relatos de mudança de comportamento do `allow-jit` no macOS 26) | caminho `mprotect` para o binário comum; caminho `MAP_JIT` testado à parte (D3); fallback automático para o interpretador se `mmap`/`mprotect` falhar |
| R4 | **Cache de instruções em arm64** não coerente: código velho executado depois de um patch | invalidação explícita depois de toda escrita; teste que patcha e executa em laço |
| R5 | **Segurança**: um bug no JIT vira corrupção de memória, não um erro de runtime | o JIT só compila bytecode verificado; teste diferencial interpretador × JIT em toda a suíte e nos exemplos; fuzzing de programas gerados; W^X sempre |
| R6 | **Custo de manutenção**: dois backends, cada opcode novo exige caso no JIT | opcodes sem caso no JIT saem para o interpretador automaticamente; regra no AGENTS.md: opcode novo atualiza o JIT **ou** a lista de opcodes que saem |
| R7 | **CI em arm64** | GitHub Actions tem runners `ubuntu-24.04-arm` e `macos-14` (arm64) |
| R8 | **Ganho menor que o estimado** em código que aloca (`strcat`, `numeric`, `objects`): o tempo ali é alocação e GC, não dispatch | as etapas 60 e 61 atacam isso; o JIT não promete ganho nesses benchmarks |

## 6. Ganho estimado por etapa 🔮

Segundos, a partir da `develop`. Estimativas por analogia com interpretadores e JITs baseline
comparáveis; cada etapa mede de verdade com a 59 antes de seguir.

| Benchmark | hoje | após 60 | após 62-63 | após 65-66 | após 67 | Java 21 |
|---|---|---|---|---|---|---|
| `loop` | 7,25 | 2,0 a 2,5 | 1,2 a 1,6 | 0,2 a 0,4 | 0,05 a 0,1 | 0,20 |
| `loop2` | 2,24 | 1,3 a 1,6 | 0,7 a 1,0 | 0,25 a 0,4 | 0,05 a 0,1 | 0,16 |
| `fib` | 0,145 | 0,10 a 0,12 | 0,09 a 0,11 | 0,04 a 0,06 | 0,015 a 0,03 | 0,045 |
| `calls` | 0,437 | 0,30 a 0,35 | 0,20 a 0,25 | 0,10 a 0,15 | 0,04 a 0,07 | 0,062 |
| `numeric` | 0,726 | 0,45 a 0,55 | 0,40 a 0,50 | 0,30 a 0,40 | 0,20 a 0,30 | 0,140 |
| `objects` | 0,177 | 0,12 a 0,14 | 0,10 a 0,12 | 0,08 a 0,10 | 0,06 a 0,08 | 0,076 |
| `strcat` | 0,214 | 0,15 a 0,18 | ~igual | ~igual | ~igual | 0,114 |

Esforço relativo: 59 e 60 são dias a poucas semanas; 61 a 63 algumas semanas cada; 64 a 66 são
o grosso do trabalho (meses, dois backends); 67 é um projeto do tamanho do compilador atual.

## 7. Mudanças em regras do `AGENTS.md`

- **`unsafe` e assembly**: a decisão 11c confina `unsafe` a `vm/value.go`. O JIT precisa de
  `unsafe` e de arquivos `.s` em `vm/jit/`. Proposta: permitir os dois **só** em `vm/jit/`, com
  revisão de segurança por etapa (D6).
- **Loop não recursivo**: continua valendo. O baseline usa os frames da VM; o otimizante
  materializa frames da VM no deopt.
- **Opcodes**: "qualquer mudança em opcodes exige atualizar spec, serializador, disassembler e
  testes" ganha "e o JIT, ou a lista de opcodes que saem para o interpretador".
- **Testes**: a suíte roda também com `TSV_JIT=always` e `TSV_JIT_STRESS=1`.

## 8. Perguntas para o dono

1. **D1, memória do JIT**: (A) o registro da VM mantém vivo tudo que o JIT grava, strings incluídas,
   e o item 4b do relatório (desligar o registro) é recusado *(recomendado)*; (B) toda gravação de
   ponteiro sai para um helper em Go, mais simples e bem mais lento em código OO; ou (C) heap
   própria em arena, com `Value` de 8 bytes (NaN-boxing), maior ganho e uma reescrita da heap?
2. **D2, superinstruções**: como opcodes internos por quickening, sem mudar o `.tsvc`
   *(recomendado)*, ou como opcodes novos no bytecode v13, como o relatório propôs?
3. **D3, macOS**: basta o binário comum (`mprotect`, sem Hardened Runtime), ou a distribuição
   precisa ser assinada e notarizada, o que exige `MAP_JIT` e o entitlement `allow-jit`?
4. **D4, plataformas**: Linux e macOS em amd64 e arm64 bastam? Windows entra (`VirtualAlloc`/`VirtualProtect`)?
5. **D5, padrão**: o JIT fica ligado por padrão depois da etapa 66, com `--jit=off|baseline|opt`,
   ou começa desligado (`--jit`) até a 67?
6. **D6, regras**: aprova `unsafe` e assembly Go restritos a `vm/jit/`?
7. **Ordem**: 59 e 60 antes das etapas planejadas 52, 56 e 57, ou em paralelo? A 57 (workers)
   deve esperar o JIT ou o JIT se adapta a ela (cache de código por VM)?

## Referências

- Relatório de performance: https://claude.ai/artifact/RrNrKwqvzkXYQXqJ7quGmN
- Apple, *Porting just-in-time compilers to Apple silicon*: https://developer.apple.com/documentation/apple-silicon/porting-just-in-time-compilers-to-apple-silicon
- wazero (JIT de WebAssembly em Go puro, memória executável e protocolo de saída): https://github.com/tetratelabs/wazero
- Fórum da Apple sobre `allow-jit` no macOS 26: https://developer.apple.com/forums/thread/821584
