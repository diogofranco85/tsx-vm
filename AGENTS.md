# AGENTS.md
 
Guia para agentes de IA (e humanos) que trabalham neste repositório.
 
## Visão geral
Linguagem de programação com **sintaxe o mais parecida possível com TypeScript**, compilada **direto para bytecode próprio** e executada em uma **VM própria** (stack-based, estilo JVM/CLR).
 
- Nome provisório: `TSX-VM`. Fonte: `.tsv`. Bytecode: `.tsvc`.
- **Nunca** transpilar para JavaScript e **nunca** usar um motor JS para executar código do usuário.
- Compilador e VM serão escritos em Go

## Estrutura
```
/compiler   lexer, parser, AST, type checker, codegen
/vm         loader, interpretador, fibers, scheduler, heap/GC, nativos
/stdlib     declarações (.d.tsv) dos nativos + código escrito na própria linguagem
/spec       gramática (EBNF), sistema de tipos, bytecode, modelo de concorrência
/examples   programas .tsv de exemplo
(testes ficam junto de cada pacote)
/cli        comandos: build, run, disasm, fmt
```
 
## Comandos
```
./bin/tsv --version            # versão (arquivo VERSION), commit e data do build
make build                      # compila bin/tsv (compilador + VM); precisa de Go 1.26+, e de cgo e libsqlite3.so.0 só em tempo de execução (ou -tags nosqlite)
make test                       # go test ./...
make check                      # gofmt + go vet + testes
make examples                   # roda todos os programas de examples/
./bin/tsv test [caminhos]       # roda *.test.tsv e os doctests (spec/testing.md)
make bench                      # tempo, CPU e memória de bench/*.tsv no tsv, Node, Python e Go
make docs                       # documentação Mintlify em http://localhost:3000
./bin/tsv build <arquivo.tsv>   # gera .tsvc
./bin/tsv run <arquivo.tsv>     # compila e executa (--verify prova o bytecode antes; um .tsvc é sempre verificado)
./bin/tsv run --gc-stats --max-memory <bytes> <arquivo.tsv>  # estatísticas do GC / limite de memória
./bin/tsv run --env-file=.env --allow-env app.tsv   # carrega um .env antes do programa (repetível; o ambiente do processo vence)
./bin/tsv run --allow-read=./data --allow-write=./out --allow-env=PORT <arquivo.tsv> [args]  # permissões (negadas por padrão); --allow-all libera tudo
./bin/tsv run --permission-profile=prod --allow-import=github.com app.tsv   # perfil do tsv.package.json + permissão de import; as flags vencem o manifesto
./bin/tsv permissions list|show|describe|check <arquivo.tsv>  # perfis, permissões efetivas, o que o programa alcança
./bin/tsv run --allow-sys=hostname,cpus <arquivo.tsv>  # tsv:os: identidade da máquina, usuários, rede, carga, memória; sem valor libera tudo
./bin/tsv run --allow-net=127.0.0.1 examples/cluster.tsv  # tsv:cluster: workers com a mesma imagem e as permissões do primário, porta compartilhada (SO_REUSEPORT)
./bin/tsv run --allow-run=git,ls <arquivo.tsv>  # tsv:child_process: programas que pode iniciar (nome ou caminho absoluto); sem valor libera tudo; NÃO é sandbox (o filho não é limitado)
./bin/tsv run --allow-net=127.0.0.1,api.example.com:443 <arquivo.tsv>  # rede (net, fetch, serve): host ou host:porta; sem valor libera tudo (cobre o UDP do HTTP/3); certificados e serveStatic pedem --allow-read
./bin/tsv run -- args   # sem arquivo: usa o "entrypoint" do tsv.package.json (também build, dev, debug)
./bin/tsv run examples/modules/main.tsv  # o programa é o arquivo de entrada mais o que ele importa
./bin/tsv build --timings <arquivo.tsv>  # tempo de load(parse)/check/codegen/marshal/write em stderr; projeto sintético: go run ./bench/genproject -lines 100000 -out /tmp/proj
./bin/tsv build --release <arquivo.tsv>  # sem colunas nem tabela de locais (o padrão é --debug)
./bin/tsv build --timings [--no-cache] <arquivo.tsv>  # tempo de cada fase; build e run guardam o .tsvc em .tsv-cache/ (o conteúdo de tudo que o build leu é a chave)
./bin/tsv cache dir|clean [arquivo.tsv|pasta]  # onde fica o cache de build do projeto / esvazia (imagens, units/, index/)
./bin/tsv build --no-unit-cache <arquivo.tsv>  # build inteiro, sem as unidades por módulo (TSV_UNIT_CACHE=off); --timings mostra módulos reaproveitados/compilados
./bin/tsv build --lib <entrada.tsv> [-o x.tsvl]  # biblioteca compilada: x.tsvl + x.d.tsv; `import ... from "./x.tsvl"` liga o bytecode no programa
./bin/tsv debug <arquivo.tsv>   # servidor DAP em stdio (VS Code); --port N para TCP; --repl para a linha de comando
./bin/tsv publish [--sign <chave>] [--dry-run] [--tag latest]  # publica a biblioteca no registro OCI de "repository" (ghcr.io); token em GITHUB_TOKEN/TSV_REGISTRY_TOKEN; `tsv add ghcr.io/dono/pacote@0.1.0` baixa (spec/decisions.md)
./bin/tsv disasm <arquivo.tsvc|arquivo.tsvl> # mostra o bytecode legível
./bin/tsv dev [flags] arquivo.tsv   # roda e recarrega a cada mudança (spec/hotreload.md)
./bin/tsv fix [--check] [--bare] [caminho...]  # troca imports node: por tsv: (spec/fix.md)
./bin/tsv fmt [--check] [caminho...] # formata .tsv (regras em spec/format.md; sem opções)
./bin/tsv lsp                   # servidor de linguagem (LSP) em stdio: diagnósticos, hover, definição, completion, signature help, docs `/** */` (spec/lsp.md)
./bin/tsv add [--global] <módulo>[@versão] ...   # pacote remoto no tsv.package.json e tsv.sum, sempre copiado para ./vendor (aliases install, i; sem versão = última tag); --global guarda em ~/.tsv/vendor (TSV_HOME) para todos os projetos; leitura: ./vendor, ~/.tsv/vendor, cache
./bin/tsv install [--frozen]    # baixa o grafo e escreve o tsv.sum sem tocar o manifesto; --frozen falha se o tsv.sum mudaria
./bin/tsv add -D <módulo>[@versão]   # devDependencies (--save-dev, --dev); só tsv test/dev/repl/debug as importam
./bin/tsv add --peer <módulo>[@faixa]  # peerDependencies, faixa semver do npm (--save-peer); install/vendor aceitam --production
./bin/tsv add [--name <n>|--no-name] <módulo|URL>   # dependência com nome ("dono/pacote": { "github.com/dono/pacote": "v1" }): os dois imports valem; o nome vem do `name` do pacote; aceita https://github.com/dono/repo[.git] e git@github.com:dono/repo.git
./bin/tsv add --global [--yes] <módulo|pasta>   # tool ("type": "tool", "bin"): instala o comando em ~/.tsv/bin; remove|update --global
./bin/tsv remove|update|prune|vendor|why|list   # remove (rm), update (up), prune (sincroniza com os imports), vendor, why <módulo>, list (ls); get/tidy/mod foram renomeados (spec/decisions.md)
./bin/tsv repl [--allow-...]    # REPL numa VM persistente; .help, .type <expr>, .exit (spec/repl.md)
```
Rode a suíte com timeout (`go test ./... -timeout 120s`): um laço infinito num teste
esgota a memória e derruba a sessão.
 
## Princípios de design da linguagem
- Sintaxe e API de biblioteca **iguais às do TS/JS** sempre que possível.
- Semântica **estática e sólida** por baixo. Proibido na linguagem: `any`, coerções implícitas, `undefined` (só `null`), `==`/`!=` frouxos (só `===`/`!==`), protótipos, `eval`, `with`, `this` dinâmico, adicionar propriedades a objetos em runtime.
- Tipagem estática com inferência local. Bytecode **tipado** (sem checagem de tipo em runtime).
- Tipos: `number` (float64), `string` (UTF-8, imutável), `boolean`, `bigint`, `null`, `void`, arrays, tuplas, unions, literais, `interface`, `type`, `enum`, generics. Tipos inteiros explícitos (`i32`, `i64`) são extensão opcional e aditiva.
- Se algo for ambíguo entre "igual ao TS" e "semântica sólida", **pare e pergunte**; não decida sozinho.
## Concorrência
- `async/await` + `Promise<T>` na superfície.
- Por baixo: **fibers (green threads)**, scheduler **cooperativo single-thread**.
- Cada fiber tem call stack e operand stack próprias, na heap da VM.
- O interpretador tem **loop não recursivo** (frames na heap, nunca na stack do host). Não introduza recursão do host no loop de execução.
- `await` suspende só o fiber atual. Sem state machines no compilador.
- Erros em um fiber nunca derrubam os outros. Detectar deadlock com erro claro.
- Fora de escopo por enquanto: paralelismo multi-core, GC thread-safe, workers.
## Bytecode
- Fonte da verdade: `/spec/bytecode.md`. **Qualquer mudança em opcodes ou no formato do arquivo exige atualizar a spec, o serializador, o disassembler e os testes no mesmo commit.**
- Header com magic number e versão; constant pool; tabela de funções (params, locals, pilha máxima, código, tabela offset→linha); tabela de tipos/classes; tabela de handlers de exceção.
- Todo programa deve poder ser inspecionado com o `disasm`.
- Todo `.tsvc` carregado de arquivo passa por `vm.Verify` (pilha, tipos declarados, índices) antes de rodar; mudança de opcode ou de declaração de tipo atualiza o verificador e `compiler/codegen_vt.go` junto. O teste `TestEveryCompiledProgramVerifies` verifica tudo que o compilador gera.
- O `.tsvc` termina com um trailer SHA-256 (bytecode v10) verificado no carregamento; detecta corrupção e edições casuais, **não** é autenticação (`spec/bytecode.md`).
## Stdlib
- Mesma API do JS/TS: `console`, `Math`, métodos de `string` e `Array<T>`, `Map`, `Set`, `JSON`, `Date`, `Promise`, `setTimeout`, `process`, `fs`, `path`. Fora da API do JS, `tdbc` (acesso a bancos de dados, driver SQLite nativo).
- Nativos (I/O, fs, rede, math, hashing, operações básicas) ficam no host, registrados por `CALL_NATIVE id`, com assinaturas em `.d.tsv`.
- O que puder ser escrito **na própria linguagem** (`map`, `filter`, `Set` sobre `Map`, `JSON`...) deve ser, para estressar o compilador.
## Convenções de código
- Go idiomático (`gofmt`, `go vet`). **Sem `any`/`interface{}` solto** no código do projeto. Prefira unions discriminadas para tokens, AST e instruções.
- Funções pequenas e tipadas. Sem dependências pesadas; testes com o pacote `testing` do Go.
- Mensagens de erro (sintaxe, tipo, runtime) **sempre com arquivo, linha e coluna**. Erros de runtime incluem stack trace por fiber, usando a tabela de linhas.
- Não deixe código morto, TODOs soltos ou `console.log` de debug commitados.
## Testes
- Todo código novo vem com testes. **Rode a suíte inteira antes de dar uma etapa como concluída.**
- Cada fase do pipeline (lexer, parser, checker, codegen, VM) tem testes unitários próprios, mais testes e2e que executam programas de `/examples` e comparam a saída.
- Testes de concorrência devem ser **determinísticos** (scheduler previsível, timers com relógio virtual).
- Testes de erro: verifique também a mensagem e a posição (linha/coluna) dos diagnósticos.
## Fluxo de trabalho
- Trabalhe **por etapas**, um commit por etapa (mensagens no imperativo, ex.: `Add lexer with position tracking`).
- Antes de cada etapa, descreva em poucas linhas o desenho e aponte decisões ambíguas (generics, `number` vs inteiros, formato de erro etc.).
- Ao final de cada etapa: resuma em poucas linhas o que foi feito e proponha a próxima.
- Não avance para a próxima etapa sem a etapa atual estar com testes passando.
- Atualize `/spec` junto com o código quando o comportamento mudar.
- Sintaxe nova no parser exige atualizar `compiler/format.go` e `spec/format.md`; o teste de round-trip (`TestFormatRoundTripAndIdempotence`) cobre `examples/`, `stdlib/` e `compiler/testdata/fmt/`.
## Roadmap
1. Repo, config e `/spec`.
2. Lexer.
3. Parser + AST.
4. Type checker.
5. Codegen + serializador + disassembler.
6. VM (loop não recursivo, call stack, `console.log`).
7. CLI + exemplos e2e. *(marco 1: roda programas com funções)*
8. Arrays, strings, `Math`, stdlib Fase 1.
9. Classes, interfaces, enums, closures.
10. Exceções.
11. Heap + GC mark-and-sweep. *(concluída: `vm/heap.go`, `tsv run --gc-stats --max-memory`)*
12. Fibers, scheduler, `Promise`, `async/await`, `setTimeout`, event loop. *(concluída: `vm/fiber.go`, `vm/promise.go`, `stdlib/promise.tsv`)*
13. Stdlib Fase 2 (`Map`, `Set`, `JSON`, `Date`, `fs`, `process`) e módulos. *(concluída: `compiler/module.go`, `stdlib/modules/*.tsv`, permissões em `vm/host.go`, bytecode v5)*
11b. Generics por monomorfização. *(feito; os métodos de callback de array vivem em `stdlib/array.tsv`)*
11c. Representação de valores e frames sem alocação. *(feito: `vm/value.go`, `make bench`)*
11d. Arrays de `number` compactos. *(feito: `repr 2`, `vm/array.go`, `bench/numeric.tsv`)*
14. Exemplos maiores e revisão final da spec. *(feito: `examples/interpreter/`, `inventory.tsv`, `jobs.tsv`)*
15. `override` obrigatório e regras de herança. *(feito)*
16. Stdlib nativa (net, http, JSON, URL, fs, path, process, crypto, Date, Buffer, logger) e `.env`. *(16a concluída: `Uint8Array`/`Buffer`, `crypto` com Argon2id, `URL`, logger, dotenv, `--env-file`, sinais; 16b concluída: `net` TCP, `fetch`, `serve`, `Headers`/`Request`/`Response`, `--allow-net`)*
17. Imports de módulos, aliases de path nativos e pacotes remotos (estilo Go). *(concluída: `compiler/project.go`, `compiler/fetch.go`, `compiler/remote.go`, `compiler/pkgcmd.go`, `tsv add`/`install`/`remove`/`update`/`prune`/`vendor`/`why`/`list`, `tsv.sum`)*
18. Decorators nativos. *(concluída: `compiler/check_decorators.go`, `compiler/codegen_decorators.go`, `stdlib/modules/decorators.tsv`, `vm/meta.go`, bytecode v6)*
19. Container de injeção de dependências (estilo Nest/tsyringer, sem AppModule). *(concluída: `compiler/check_di.go`, `stdlib/modules/di.tsv`, `vm/fibercontext.go`, `spec/di.md`, bytecode v7)*
20. Features de tipos e expressividade (`Result` + `?`, `match`, ADTs, `|>`, extension methods, traits...). *(concluída: `compiler/check_match.go`, `check_expr.go`, `check_adt.go`, `check_trait.go`, `check_operator.go`, `check_readonly.go`, `check_args.go`, `stdlib/modules/result.tsv`, sem mudança de bytecode)*
21. Features de fluxo e concorrência (`defer`, generators, structured concurrency, cancelamento, channels). *(concluída: `compiler/check_gen.go`, `stdlib/modules/iter.tsv`, `stdlib/modules/flow.tsv`, `vm/generator.go`, `examples/concurrency.tsv`, bytecode v8)*
22. Test runner embutido (`tsv test`). *(concluída: `cli/test.go`, `stdlib/modules/test.tsv`, `test_http.tsv`, `test_di.tsv`, `vm/testnatives.go`, `spec/testing.md`, sem mudança de bytecode)*
23. Formatter embutido (`tsv fmt`). *(feito)*
24. Debug (tabelas de debug, DAP, REPL de debug). *(concluída: `vm/debug.go`, `vm/debug_inspect.go`, `debugger/`, `compiler/eval.go`, `editors/vscode/`, `spec/debug.md`, bytecode v9)*
25. Hot reload no modo dev (`tsv dev`). *(concluída: `dev/`, `vm/hotreload.go`, `compiler/image.go`, `spec/hotreload.md`, sem mudança de bytecode)*
26. Tooling (LSP, REPL) e permissões estilo Deno. *(concluída: 26a permissões no manifesto, perfis, `--permission-profile`, `import`, `tsv permissions`, `compiler/permissions.go`, `cli/perms.go`, `spec/permissions.md`; 26b `tsv lsp` e `tsv repl`: `lsp/`, `repl/`, `compiler/analysis.go`, `compiler/session.go`, `vm/repl.go`, `spec/lsp.md`, `spec/repl.md`, sem mudança de bytecode)*
27. Marco: API de exemplo real.
28. Prefixo `tsv:` para a stdlib e `tsv fix`, que converte os imports `node:` em `tsv:`. *(concluída: `compiler/fix.go`, `cli/fix.go`, `spec/fix.md`, sem mudança de bytecode)*
29. IDs Snowflake no pacote `crypto`. *(concluída: classe `Snowflake` em `stdlib/modules/crypto.tsv`, `examples/snowflake/`, sem mudança de bytecode)*
30. TDBC (estilo PDO/JDBC) com driver SQLite nativo. *(concluída: `stdlib/modules/tdbc*.tsv`, `vm/db.go`, `vm/sqlite/`, `spec/tdbc.md`, `examples/tdbc/`, sem mudança de bytecode)*
31. Primitivas nativas para drivers escritos em TSV: leitura e escrita binária no `Buffer` (`readInt32BE`, `writeUInt16BE`, `readBigInt64BE`, `readDoubleBE`...), `pbkdf2` no `crypto`, TLS no `net` (`connect({ tls })`, `socket.startTls()`) e um leitor de mensagens com prefixo de tamanho. Permite a etapa 32 sem cgo. *(concluída: leitura e escrita binária do `Buffer` e paridade com a API do Node (`stdlib/modules/bytes.tsv`, `vm/bytes.go`, `examples/buffer.test.tsv`); `pbkdf2`/`pbkdf2Sync` no `crypto` (`vm/crypto.go`, `examples/scram.test.tsv` com o vetor SCRAM-SHA-256 da RFC 7677); TLS no `net` (`connect({ tls })`, `socket.startTls()`, `listen({ tls })`: `vm/net.go`, `vm/net_tls_test.go`); `MessageReader` em `stdlib/modules/net.tsv` (`examples/message_reader.test.tsv`); `docs/stdlib/net.mdx`, `docs/stdlib/crypto.mdx`, `spec/decisions.md`, sem mudança de bytecode)*
32. Driver Postgres para o TDBC escrito em TSV sobre `net` (protocolo estendido, SCRAM-SHA-256, tipos principais, TLS). *(concluída: pacote separado `github.com/diogofranco85/tsv-pg` em `../tsv-pg`, com servidor falso e testes contra Postgres real via `TSV_TEST_DATABASE_URL`)*
33. Operadores `?:`, `??` e `||`/`&&` como no TS: truthiness controlado em `||`, `&&`, `!`, `if`, `while`, `?:` e `||=`/`&&=` (falsos: `null`, `false`, `""`, `0`, `-0`, `NaN`, `0n`; objetos e arrays continuam erro) e ramos de tipos diferentes viram union.
34. Biblioteca de eventos `tsv:events`: `EventEmitter<Events>` tipado por um mapa de eventos (exige `keyof` e tipos indexados `E["k"]` na linguagem), decorators no core (`@OnEvent("nome")` em métodos, inscritos sozinhos ao resolver a classe pelo DI ou com `emitter.subscribe(obj)`) e os eventos `exit`/`beforeExit` da VM em `process.on`. *(concluída: 34a keyof, T[K], parâmetros rest, Parameters<F>; 34b EventEmitter tipado, exit/beforeExit; 34c `@OnEvent` e `subscribe`: `compiler/check_events.go`, `stdlib/modules/events.tsv`, integração em `stdlib/modules/di.tsv`, `spec/types.md` §21, sem mudança de bytecode)*

35. `tsv.autoImport` no manifesto (`include`/`exclude` com globs): arquivos que ninguém importa entram no programa como se o arquivo de entrada os importasse, em ordem alfabética e antes dos imports dele; `exclude` sempre vence e só vale para o autoImport. *(concluída: `compiler/autoimport.go`, dica no erro de DI em `compiler/check_di.go`, reinício no `tsv dev`, `spec/types.md`, sem mudança de bytecode)*
36. Transporte HTTP: HTTP/1.1, HTTP/2, HTTP/3, TLS e arquivos estáticos. *(concluída: `serve({ tls, protocols, h2c })`, `request.httpVersion`, `fetch(url, { tls: { ca } })`, `serveStatic`; `vm/http_transport.go`, `vm/http3.go`, `vm/http_static.go`, `stdlib/modules/http_core.tsv`, dependência quic-go, `docs/stdlib/http.mdx`, sem mudança de bytecode)*
37. Roteador `http` sobre `serve` (`import { http } from "tsv:http"`): métodos (`get`, `post`, `put`, `patch`, `delete`, `query`...), grupos, middleware, `onError`, ciclo de vida (`onRequest`/`onResponse`/`onNotFound`), cookies, `prefix`, `static`, `listen`, `ctx.params` tipado pelo literal da rota e restrições `:id(\d+)` num subconjunto de regex em TSX-VM. *(concluída: `stdlib/modules/http.tsv` (roteador), `http_core.tsv` (transporte, `tsv:http/core`), `regex.tsv` (`tsv:regex`, NFA linear), `compiler/check_route.go` (`$route`, `$cat`, `$params`, `routeParams<R>`), `examples/http_app.tsv`, `examples/http_app.test.tsv`, `docs/stdlib/http.mdx`, sem mudança de bytecode)*
38. (futuro, planejada) Decorators estilo Lombok/Spring (`@Builder`, `@Slf4j`...). A parte de dados (`@Value`/`@Data`/`@EqualsAndHashCode`) virou o `record` da etapa 46.
39. Bibliotecas compiladas (`.tsvl`): distribuir um pacote sem o fonte. 39a verificador de bytecode na VM; 39b formato `.tsvl`, `tsv build --lib`, declarações num `.d.tsv` em texto (como o `.d.ts`, com a documentação `/** */`, conferido contra o bytecode no link) para o LSP (hover, completion, signature help), genéricos numa forma intermediária tipada e link num único `.tsvc`; 39c assinatura ed25519 opcional com chaves confiáveis no manifesto, `tsv add` e `tsv.sum`. Decisões em `spec/decisions.md`. (39a concluída: verificador de bytecode `vm/verify.go`, `verify_flow.go`, `verify_func.go`, `verify_lattice.go`, `vm/vtype.go`, declarações de tipo no bytecode v11, `compiler/codegen_vt.go`, `tsv run --verify`/`TSV_VERIFY=1`, `spec/bytecode.md` "Verification"). Lacunas fechadas em Security P1 (2026-12-14): nativos comparados com a tabela do host (`vm/native_sigs.go`), assinaturas de método e itable amarradas ao chamado, checagem de resultado do chamado em `CALL_CLOSURE`/`INVOKE_*`, `runtime.Error` vira `InternalError`, orçamento de custo na comparação de tipos; ainda aberto: tipos não primitivos dos nativos são a declaração da imagem. **39b concluída**: `tsv build --lib` (`compiler/tsvl.go`, `compiler/library_decl.go`) escreve `x.tsvl` (`vm/library.go`: contêiner com magic `TSVL`, as declarações, o IR dos genéricos e a imagem `.tsvc` embutida, SHA-256 no fim) e `x.d.tsv` (sintaxe da linguagem com `declare`, cada export com o seu `/** */`, lido pelo mesmo parser); o consumidor compila contra o `.d.tsv` e `Program.Link` (`vm/link.go`) liga o bytecode num `.tsvc` só, conferindo cada declaração (erro com arquivo:linha:coluna) e rodando `vm.Verify` sempre; nativos da biblioteca conferidos com a tabela do host; LSP lê hover/completion/signature help do `.d.tsv` e a definição abre o `.d.tsv`; `tsv disasm x.tsvl`; `examples/lib/`; decisões e limites (sem variáveis exportadas, classes genéricas, static, decorators; IR dos genéricos é texto sem comentários e sem nomes locais, não AST tipada) em `spec/decisions.md` "Stage 39b"; sem mudança de bytecode (v11). o IR dos genéricos não leva comentários nem nomes locais (`compiler/library_rename.go`). **39c concluída**: assinatura ed25519 opcional embutida no `.tsvl` (contêiner v2: `vm/library.go`, `compiler/sign.go`), `tsv keygen <nome>`, `tsv build --lib --sign <chave>`, `tsv.trustedKeys`/`tsv.requireSigned` só do manifesto raiz (assinatura desconhecida ou inválida é erro no `import`), `tsv disasm` mostra a chave, `.tsvl` por `tsv add`/`tsv.sum`/`tsv vendor` sem mudança de código (teste em `compiler/sign_test.go`); uma biblioteca ainda não importa outra nem pacotes remotos. Decisões em `spec/decisions.md` "Stage 39c".
40. Compatibilidade com módulos do Node. *(concluída em 2026-12-17; prontos: `tsv:querystring`; paridade do `Buffer` e códigos de erro; `tsv:os` com `--allow-sys`; `tsv:child_process` com `--allow-run`; `tsv:cluster`; `tsv:util` com `promisify`: `stdlib/modules/util.tsv`, `compiler/check_util.go`, `exec$promisified`; `Intl` (ECMA-402) e os `toLocale*`: `stdlib/modules/intl.tsv`, `vm/intl/` (dados CLDR gerados por `vm/intl/gen/gen.js`), `vm/intl.go`, `spec/intl.md`, `docs/stdlib/intl.mdx`; `spec/decisions.md`; acompanhamentos de 2026-12-17: `time/tzdata` embutido, tabelas de ordenação próprias `vm/intl/ucol`, `Array.prototype.toLocaleString`, `Intl.Locale.get*` (`vm/intl/info.go`), `dayPeriod` e nomes de fusos (`names.json.gz`), e `Date.diff/isAfter/isBefore/isFuture/isPast`; sem mudança de bytecode)*
41. Sintaxe do TS: spread em objetos, desestruturação, rest em arrows/tipos de função/construtores. *(concluída: commits 9252cd5, 57e3ea3, 80cf8bc; `compiler/check_objspread.go`, `check_destructure.go`, `parser_pattern.go`, `restfn_test.go`)*
42. Inferência que falta: argumento de tipo a partir de arrow `async` e do contexto de array (`after(ms)` em `select`), extensões genéricas (`extension<T> T[]`). *(concluída: `compiler/generics.go` (async arrow, `unifyExpected`), `compiler/check.go` (`needsContext`, contexto de array), `compiler/parser_trait.go` e `check_trait.go` (extensões genéricas), `transaction<R>` e `taskGroup<R>`, `examples/inference.test.tsv`, `compiler/stage42_test.go`, `spec/decisions.md`, sem mudança de bytecode)*
43. `using` e `await using` sobre `Disposable`/`AsyncDisposable` (métodos `dispose`/`asyncDispose`, açúcar sobre `defer`), `SuppressedError`, `DisposableStack`, adoção na stdlib (TDBC, `net`, `http`, `Channel`). *(concluída: `compiler/parser_using.go`, `compiler/check_using.go`, `stdlib/error.tsv` (`SuppressedError`), `stdlib/modules/flow.tsv` (interfaces e pilhas), `examples/using.test.tsv`, `compiler/stage43_test.go`, `spec/decisions.md`, sem mudança de bytecode)*
44. Concorrência estruturada completa: `g.async<T>` → `Task<T>` (aguardado com `await task.promise`), `withTimeout`/`withTimeoutOrNull`, `supervisedGroup` com `g.errors()`, `taskGroupHandle` para `await using`, grupo nomeado no relatório de deadlock. *(concluída: `stdlib/modules/flow.tsv`, `compiler/parser_class.go` (método chamado `async<T>`), `examples/taskgroup.test.tsv`, `vm/flow_test.go`, `spec/concurrency.md` §15, `spec/decisions.md`, sem mudança de bytecode)*
45. Channels estilo CSP: `ChannelReader`/`ChannelWriter` (`ch.reader`/`ch.writer`), `boundedChannel`/`unboundedChannel`/`rendezvousChannel`, `receiveResult`, `g.produce`/`g.fanOut`/`g.fanIn`, `Mutex`/`Semaphore` (import de `tsv:flow`). *(concluída: `stdlib/modules/flow.tsv`, `compiler/parser_module.go` (globais), `examples/channels.test.tsv`, `compiler/stage45_test.go`, `spec/concurrency.md` §14, `spec/decisions.md`, sem mudança de bytecode)*
46. `record`: classes de dados imutáveis com `equals`, `hashCode`, `toString` e `copy(campo: v)`; `Map`/`Set` por valor quando a chave é record; `JSON.parse<R>` e `query<R>`. Substitui a parte de dados da etapa 38. *(concluída: `compiler/parser_record.go` (a classe é escrita como tokens), `compiler/check_record.go`, `stdlib/modules/record.tsv`, `examples/records.test.tsv`, `spec/types.md` seção 25, `docs/language/records.mdx`, sem mudança de bytecode)*
47. `Seq<T>` e `AsyncSeq<T>` (LINQ) em `tsv:seq`, métodos `static` em classes genéricas e `Channel.bounded<T>`/`unbounded`/`rendezvous`. *(concluída: `stdlib/modules/seq.tsv`, `compiler/generics.go` (`staticHost`), `compiler/check_trait.go` (`AsyncIterable` estrutural), `bench/seq.tsv`, `examples/seq.test.tsv`, `spec/seq.md`, `docs/stdlib/seq.mdx`, sem mudança de bytecode)*
48. TDBC 2: isolamento e `readOnly` em transações, batch, `RETURNING`/chaves geradas, tipo de coluna, categorias de erro (`kind`, `SQLSTATE`), `Result`, timeout e `AbortSignal`. *(concluída: `stdlib/modules/tdbc_core.tsv` (`DriverConnectionBase`/`DriverStatementBase`), `tdbc_sqlite.tsv`, `vm/db.go`, `vm/sqlite/`, `examples/tdbc/tdbc2.test.tsv`, `driver_ext.test.tsv`, `spec/tdbc.md` §12-16, `spec/decisions.md` "Stage 48"; o SQLite recusa com `TDBC_UNSUPPORTED` o que não suporta; sem mudança de bytecode)*
49. TDBC: cursores e `fetchSize`. *(concluída: `db.stream<T>` → `AsyncSeq<T>`, `st.cursor<T>` → `Cursor<T>` (`AsyncIterable` e `AsyncDisposable`), `DriverCursor` via `DriverStatementBase.open`; `Db.cursorOpen`/`cursorFetch`/`cursorClose` em `vm/db.go`, `Stmt.OpenCursor/Fetch/CloseCursor` em `vm/sqlite/`, `examples/tdbc/cursor.test.tsv`, `spec/tdbc.md` §17, `spec/decisions.md` "Stage 49"; sem mudança de bytecode)*
50. TDBC: pool de conexões. *(concluída: `TDBC.pool(dsn, opts)` → `Pool`, `PooledConnection` (`AsyncDisposable`), `acquire(signal)`, `withConnection`, `transaction`, `stream`, `stats`, `close`; em `stdlib/modules/tdbc_core.tsv`, sem timers (idle/lifetime checados ao emprestar), FIFO sobre `Semaphore`; `examples/tdbc/pool.test.tsv`, `cli/tdbc_test.go`, `spec/tdbc.md` §18, `spec/decisions.md` "Stage 50"; sem mudança de bytecode)*
51. TDBC: metadados. *(concluída: `db.meta` (`Meta`: `tables`, `columns`, `primaryKey`, `indexes`, `foreignKeys`, `serverVersion`; também em `Pool` e `PooledConnection`), tipos `TableInfo`/`ColumnInfo`/`IndexInfo`/`ForeignKeyInfo`, gancho `supportsMeta`/`meta*` em `DriverConnectionBase`; SQLite por `sqlite_master` e `pragma_*()` com o nome como parâmetro; `examples/tdbc/meta.test.tsv`, `spec/tdbc.md` §19, `spec/decisions.md` "Stage 51"; sem natives novos nem mudança de bytecode. Próximo passo: `tsv:tdbc/migrate`)*
52. (planejada) Mais módulos do Node: `stream`, `zlib`, `dns`, `readline`, `assert`, `string_decoder`, `timers/promises`, `perf_hooks`.
53. Operadores bit a bit (`&` `|` `^` `~` `<<` `>>` `>>>` e compostos) como no TS, em `number` (int32 do JS), `bigint`, `i32`/`i64`. *(concluída: `vm/bitops.go`, `compiler/parser_expr.go`, `examples/bitwise.test.tsv`, bytecode v12 sem opcodes novos)*
54. Build mais rápido e cache de build do programa inteiro. *(concluída: `bench/genproject`, `tsv build --timings`; front end: GC relaxado só durante a compilação (`cli/gctune.go`), lexer/checker/codegen com menos alocações; cache em `.tsv-cache/` do `.tsvc` final, chaveado pelo toolchain, opções e hash de tudo que o build leu, inclusive sondas negativas (`compiler/buildcache.go`, `cli/cache.go`, `--no-cache`, `tsv cache dir|clean`); 100 mil linhas: frio 2,5-2,9 s → 1,7-2,0 s, quente 0,07 s; decisões em `spec/decisions.md` "Stage 54", sem mudança de bytecode)*
55. Cache por módulo. *(concluída: 55a levantou os limites do `.tsvl` da 39b (`vm/link.go`, `compiler/library_decl.go`, `compiler/tsvl.go`); 55b: cada arquivo vira uma unidade (`.tsvl` v4) em `.tsv-cache/units/`, com índice em `index/`, chaveada pelo hash do fonte e das declarações importadas; `vm.Split`/`vm.LinkUnits` cortam e ligam em **um** `.tsvc`; caminho rápido pelo índice (só os módulos alterados são parseados): `compiler/unitbuild.go`, `unitdecl.go`, `unitcompile.go`, `vm/split.go`, `vm/linkunits.go`, `spec/decisions.md` "Stage 55b"; ligado por padrão para programas com 16 módulos ou mais, desligam `--no-unit-cache` e `TSV_UNIT_CACHE=off` (`--no-cache` desliga todo o cache); DI/eventos/decorators e importadores de `.tsvl` compilam inteiros (55c); sem mudança de versão do bytecode)*

As decisões do dono do projeto para cada etapa estão em `/spec/decisions.md` e são obrigatórias.
Manifesto do projeto: `tsv.package.json`. Configuração do compilador e aliases: `tsv.config.json` (JSONC).
56. (planejada) `tsv:tdbc/migrate` e `tsv:tdbc/seed`: migrações versionadas (`up`/`down`, tabela de controle, trava contra execução concorrente, `tsv migrate up|down|status|new`) e seeds idempotentes por ambiente, sobre o TDBC e o `db.meta` da etapa 51; funcionam com SQLite e com drivers externos (`tsv-pg`).
57. (planejada) Workers isolados `tsv:worker_threads` com a API do Node (`Worker`, `parentPort`, `workerData`, `postMessage`, `MessageChannel`, `isMainThread`): cada worker é uma VM com heap e GC próprios numa thread do host, sem memória compartilhada; mensagens por cópia (structured clone dos valores da linguagem, `record` incluído); o worker herda **no máximo** as permissões do pai. Revê o "fora de escopo" de paralelismo da seção Concorrência só para isolates.
59. (em andamento) Tipo do projeto no `tsv.package.json` (`"type"`: `application` (padrão), `library`, `tool`, `workspace`) e os comandos que cada tipo permite. 59a: `application`/`library`: `tsv build --lib` e `tsv publish` exigem `library`; `tsv build`, `run` e `dev` recusam `library` (`compiler/projecttype.go`); **quebra** repositórios de biblioteca existentes, que precisam de `"type": "library"`. 59b `tool`: `"bin"` no manifesto; `tsv add --global <módulo|pasta>` compila, pede aprovação das permissões do manifesto (`y/N` ou `--yes`) e instala `~/.tsv/bin/<cmd>` (symlink para o `tsv`, que roda `~/.tsv/tools/<cmd>/<cmd>.tsvc` com exatamente as permissões aprovadas; `compiler/tool.go`, `cli/tool.go`); `tsv remove|update --global`. 59c `workspace`: `"members"` (globs), um `tsv.sum` e um `./vendor` na raiz, grafo único (MVS) entre membros, import de um membro por outro pelo `name`, `tsv install`/`tsv test` na raiz (`compiler/workspace.go`, `cli/test.go`). 59d `entrypoint` no manifesto: `tsv build|run|dev|debug` sem arquivo usam ele, argumentos após `--` (`cli/entrypoint.go`). Decisões em `spec/decisions.md` "Stage 59".
58. (planejada) Ecossistema fora do core: pacotes em repositórios próprios como o `tsv-pg`, cada um com roadmap próprio (`spec/ecosystem.md`): validação de entrada, autenticação (JWT, sessões), cliente Redis, fila de jobs, envio de e-mail e logs estruturados. O core só recebe o que esses pacotes provarem faltar.

## Módulos e permissões
- `import`/`export` ES, caminhos sem extensão como no Node (`X.tsv`, `X.tsvl`, `X/index.tsv`; os dois primeiros juntos são ambiguidade), mas a extensão explícita também vale; **não existem** `import * as` nem `export * from` (o `default` de um módulo `tsv:` é o namespace dos exports nomeados); ciclos são erro; `export internal` só é importável no mesmo diretório. O programa vira **um** `.tsvc` (`spec/types.md` §13). Arquivos que ninguém importa entram pelo `tsv.autoImport` (`include`/`exclude`) do `tsv.package.json` raiz; `exclude` vence e só vale para o autoImport.
- Dependências podem ter **nome** (`"dono/pacote": { "github.com/dono/pacote": "v1.0.0" }`, `compiler/depnames.go`): `import x from "dono/pacote"` e `"github.com/dono/pacote"` são o mesmo módulo; ordem: relativo, stdlib, aliases, nome, caminho do módulo; os nomes são por manifesto. O import default de um pacote de dependência sem `export default` é o namespace das exportações (como `tsv:`); arquivos locais seguem o TS.
- `fs`, `process.env`, escrita e rede exigem `--allow-read`, `--allow-write`, `--allow-env`, `--allow-net` (com escopo opcional), `--allow-sys` (`tsv:os`, escopo pelo nome da função do Node), `--allow-run` (`tsv:child_process`, escopo por nome de programa ou caminho absoluto; libera sair da sandbox, o filho não é limitado) ou `--allow-all`. **Todo** native de E/S passa por `Host.CheckPath`/`Host.CheckEnv`/`Host.CheckNet`/`Host.CheckSys` em `vm/host.go` (ou `Host.CheckRun` em `vm/child.go`); não crie outro caminho de acesso à máquina. `tsv:cluster`: `cluster.fork()` não exige permissão; o worker roda a mesma imagem com **exatamente** as permissões efetivas do primário, enviadas pelo canal IPC privado (nunca por argv/ambiente); nunca dê a um worker mais do que o primário tem (`vm/cluster.go`).
- `Uint8Array`/`Buffer` guardam os bytes num `*Bytes` do host (`vm/bytes.go`) rastreado pelo GC; `readFileSync(path)` devolve `Buffer` e `readFileSync(path, enc)` uma `string` (o checker escolhe o irmão `nome$text` pelo número de argumentos). Sinais (`process.on`) entram pela fila de conclusões (`Machine.Signal`); testes injetam sinais, nunca enviam sinais reais, exceto um e2e.
- Imports da stdlib usam o prefixo `tsv:` (`import { readFileSync } from "tsv:fs"`). Toda biblioteca nova da stdlib é importada como `tsv:nome`; `node:` só existe por compatibilidade, para os módulos que o Node tem.
- O `tsv.package.json`/`tsv.config.json` é procurado subindo só até o primeiro `.git` ou `$HOME`; recusa (com erro) o de `/`, do tmp, gravável por todos ou de outro dono. O programa nunca escreve o `tsv.package.json`, `tsv.config.json` e `tsv.sum` do próprio projeto (`Permissions.DenyWrite`); `envFiles` ficam dentro da pasta do manifesto. `tsv debug --port` exige token.
- Módulos da stdlib vivem em `stdlib/modules/*.tsv` e declaram seus natives com `native "Chave" function f(...): T;`.

## O que NÃO fazer
- Não transpilar para JS nem delegar execução a V8/QuickJS.
- Não introduzir `any`, `undefined`, coerções implícitas ou protótipos na linguagem.
- Não acoplar a VM ao compilador (só via formato de bytecode).
- Não adicionar dependências grandes sem alinhar antes. As dependências externas autorizadas são `golang.org/x/crypto` (argon2 e blake2b), que traz `golang.org/x/sys` (só para `cpu`) como dependência indireta, e, por decisão do dono (etapa 36), `github.com/quic-go/quic-go` v0.66.0 (HTTP/3) com o que ela traz (`quic-go/qpack`, `golang.org/x/net`, hoje só nos testes de HTTP/2; o h2c do servidor usa `net/http`, `golang.org/x/text`); o módulo exige Go 1.26 (piso da quic-go, `GOTOOLCHAIN=local`)); `-tags noquic` compila sem ela. Por decisão do dono (etapa 40), `golang.org/x/text` é dependência direta (normalização, regras de plural, tags de idioma, case mapping), só para o `Intl`; o `collate` dela não é mais importado: `vm/intl/ucol` leva o motor com as mesmas tabelas comprimidas (`data.bin.gz`, `vm/intl/gen/collate.go`). Por decisão do dono, a `libsqlite3` do sistema é carregada em tempo de execução via cgo com `dlopen` (`vm/sqlite`, sem módulo Go novo, sem `sqlite3.h` e sem dependência de link; sem a biblioteca, `TDBC.connect` dá erro claro); `-tags nosqlite` ou `CGO_ENABLED=0` compilam sem ela (`spec/tdbc.md`).
- Não mudar a spec do bytecode sem atualizar serializador, disassembler e testes.

Apos cada implementação finalizada se necessario atualize a documentação em ./docs