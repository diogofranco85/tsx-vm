# Objetivo
Implemente o MVP de uma nova linguagem de programação com sintaxe parecida com TypeScript, que compila **direto para bytecode próprio** e executa em uma **VM própria** (stack-based, estilo JVM/CLR). A linguagem NÃO deve transpilar para JavaScript nem depender de nenhum motor JS para executar o código do usuário.

Nome provisório da linguagem: `TSX-VM` (extensão `.tsv`, bytecode `.tsvc`). Podemos renomear depois.

# Princípios de design
- Sintaxe parecida com TS, mas **semântica estática e sólida**: sem `any`, sem coerção implícita, sem protótipos, sem `undefined`, sem `this` dinâmico, sem `eval`.
- Tipagem estática com inferência local (`let x = 5`). Tipos primitivos separados: `int` (64 bits), `float` (64 bits), `bool`, `string` (UTF-8, imutável) e `void`.
- Bytecode **tipado** (`ADD_INT`, `ADD_FLOAT`, etc.), então a VM não checa tipos em runtime.
- Priorize clareza e testabilidade em vez de performance neste MVP.

# Stack e estrutura
- Compilador e VM em **TypeScript (Node, strict mode)**. A VM deve ficar isolada do compilador e depender só do formato do bytecode, para podermos reescrevê-la em Rust/Go/Zig depois.
- Sem dependências pesadas. Pode usar `vitest` para testes.

```
/compiler   lexer, parser (recursive descent + Pratt), AST, type checker, codegen
/vm         loader, interpretador, call stack, heap
/spec       gramática (EBNF) e formato do bytecode (opcodes, arquivo)
/examples   programas .tsv de exemplo
/tests      testes unitários e e2e
/cli        comandos: build, run, disasm
```

# Escopo do MVP
Linguagem:
- Declarações `let`/`const` com anotação de tipo opcional.
- Operadores aritméticos, comparação e lógicos, com precedência correta.
- `if/else`, `while`, `for` clássico, `break`/`continue`.
- Funções com parâmetros e retorno tipados, recursão e chamadas.
- Função embutida `print(...)`.
- Comentários `//` e `/* */`.

Fora do escopo agora (deixar a arquitetura preparada): classes, closures, arrays, generics, exceções, módulos, GC, async.

# Formato do bytecode
Defina em `/spec/bytecode.md`:
- Header: magic number, versão.
- Constant pool (ints, floats, strings).
- Tabela de funções: nome, número de params, número de locals, tamanho máximo da pilha, código, tabela de linhas (offset → linha do fonte).
- Opcodes mínimos: `PUSH_CONST`, `LOAD_LOCAL`, `STORE_LOCAL`, aritméticos tipados, comparações, `NOT`, `JUMP`, `JUMP_IF_FALSE`, `CALL`, `RET`, `POP`, `PRINT`, `HALT`.
- Serialização binária (`.tsvc`) e um **disassembler** textual legível.

# Entregáveis por etapa (commit separado em cada uma)
1. Estrutura do repo, config TS/vitest e `spec/` (gramática + bytecode).
2. Lexer com testes (posição linha/coluna em cada token).
3. Parser + AST com testes (erros de sintaxe com linha/coluna e mensagem clara).
4. Type checker (escopos, inferência local, erros de tipo legíveis) com testes.
5. Codegen para bytecode + serializador + disassembler com testes.
6. VM (loader, loop de execução, call stack, erros de runtime com stack trace usando a tabela de linhas).
7. CLI (`build`, `run`, `disasm`) + exemplos (`fib`, fatorial, loops, FizzBuzz) com testes e2e comparando a saída esperada.

# Regras de trabalho
- Antes de codar, leia/escreva a spec da etapa e me mostre decisões ambíguas em vez de chutar.
- Código pequeno e tipado, sem `any`, com testes por etapa. Rode os testes antes de dar a etapa como concluída.
- Mensagens de erro sempre com arquivo, linha e coluna.
- Ao final de cada etapa, resuma em poucas linhas o que foi feito e proponha a próxima.

Comece pela etapa 1 e pare para eu revisar antes de seguir para a etapa 2.