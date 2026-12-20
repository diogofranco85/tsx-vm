# Language server (stage 26b)

`tsv lsp` is a Language Server Protocol 3.17 server on stdin and stdout, in the
same binary as the compiler. Nothing but protocol messages is written to stdout;
problems go to stderr. The bytecode is unchanged (version 10).

## Transport

JSON-RPC 2.0, each message framed with `Content-Length: N\r\n\r\n` and a UTF-8
body (`lsp/server.go`, `encoding/json` only, params as `json.RawMessage`). A body
over 64 MiB is an error that ends the session. A body that is not JSON is
answered with a parse error (`-32700`) and the stream stays in sync.

Lifecycle: `initialize` (before it, every request is answered `-32002`),
`initialized`, `shutdown`, `exit`. `exit` ends the process with code 0 after a
`shutdown`, else 1. End of input also ends it (code 1). `$/cancelRequest` and
configuration notifications are accepted and ignored: requests are fast and are
answered in order.

## Capabilities

| Capability | Behaviour |
|---|---|
| `textDocumentSync` 1 (full) | `didOpen`, `didChange` (the last change's text replaces the buffer), `didClose` |
| diagnostics | `textDocument/publishDiagnostics`, pushed after every open and change |
| `hoverProvider` | markdown block with the declaration or the type |
| `definitionProvider` | one `Location`, across modules |
| `completionProvider` | trigger `.` |
| `signatureHelpProvider` | triggers `(` and `,` |
| `documentSymbolProvider` | hierarchical `DocumentSymbol[]` |

Positions are LSP's: 0-based lines, characters in **UTF-16 code units**. The
compiler counts columns in characters (code points); `lsp/server.go` converts
both ways, so an emoji in a line does not shift a range.

## Documents and the project

An open document is a buffer. It **shadows the disk**: the program it belongs to
is loaded with a reader that serves open buffers first, so an unsaved edit of an
imported file is what its importers see. Every open document is the entry of its
own analysis (the compiler's `Analyze`): the loader and resolver of stage 17
(`compiler/module.go`, `project.go`) find `tsv.config.json` and `tsv.package.json`
from the document's directory, resolve relative imports, aliases, standard
modules and remote packages exactly as `tsv build` does.

**No network.** Remote packages are read from `vendor/` or the cache and checked
against `tsv.sum`; one that is missing is an ordinary diagnostic at the import
(`... is not in the cache; run tsv install (the language server never downloads)`).
The import permission of the manifest applies (stage 26a).

When a document changes, every other open document that imports it (directly or
not) is analyzed again and its diagnostics republished. Closing a document
publishes an empty list for it and re-checks its importers against the disk.

## Diagnostics

The checker stops at its first error, so a document has at most one diagnostic.
It is a syntax error, a type error, an import error or a permission error, with
the position the compiler reports (`file:line:column`), as an error-severity
range that spans the token at that position. The message is the compiler's
message. An error in another file the program imports is shown at the `import`
statement that leads to it, with that file's `name:line:col:` prefix kept in the
message. A fix publishes an empty `diagnostics` array.

## Hover

On the name of a declaration or on a use of it: the declaration's signature in a
` ```tsv ` block (`function f(a: number): string`, `let n: number`, `const a: A`,
`(parameter) p: T`, `(property) x: T`, `(method) m(): R`, a class with its
public members, an interface, an alias, an enum). On any other expression the
token starts: its static type. A method of a generic instance (`Box<string>.get`) shows the substituted types. Variables the checker did not reach (after the
first error) show the declaration without a type.

## Definition

Resolved through the checker's references, the imports of the module (including
`as` aliases, default imports and namespaces), written types, `new C`, and
members of classes and interfaces. A declaration of the embedded standard library
has no file and gives `null`; the import path of a relative import opens the
module's first line. For a compiled library (`.tsvl`, stage 39b) the module is its
`.d.tsv`, so hover, completion, signature help and the documentation come from the
`/** */` comments of that text, and go to definition opens `x.d.tsv`, the file next to
the `.tsvl` that `tsv build --lib` writes (`lsp/lib_test.go`). The editor never links:
a mismatch between the `.d.tsv` and the bytecode is reported by `tsv build` and `tsv run`.

## Completion

- after `.`: the members of the type to the left. The line is analyzed with the
  member completed to a probe name, so the text being typed need not parse. A
  class lists its non-private fields and methods, an interface or object type its
  members, `string` and arrays their library methods, a namespace import its
  exports.
- when the document does not load (an unresolved import, a syntax error), keywords
  and the library globals are still offered.
- elsewhere: the names declared in the document and visible at the cursor (a
  parameter or a local is offered only inside its block), imports, the names the
  standard library makes global, `console`, `Math` and the like, and the keywords.
- a prefix filters. The items carry a kind and, for declarations, the signature.

## Documentation comments

A `/** ... */` comment that precedes a declaration documents it (rules in `spec/decisions.md`,
"LSP doc comments"): functions, classes, interfaces, aliases, enums and their members, class
members, interface members, top-level `const`/`let` and `native` declarations. It is parsed into a
summary and tags (TSDoc, below; others verbatim) with the ` * ` gutter removed, and rendered as markdown.

- **Hover**: the signature block, a rule, then the rendered documentation.
- **Completion**: each item has `detail` (the signature) and `documentation` (markdown); a
  `@deprecated` item has `tags: [1]`. Members after `.` and the symbols of the standard library
  carry them too.
- **Inheritance**: a member without its own comment shows the one it overrides or implements.
- **Deprecation**: a use of a `@deprecated` symbol is a diagnostic of severity 4 (Hint) with tag 2
  (Deprecated). It is never an error.

### TSDoc

The comments follow TSDoc (tsdoc.org); the JSDoc spellings stay valid (`@param {t} a text`, `@return`).

- **Block tags**: `@param name - text` (the hyphen is optional), `@typeParam`, `@returns`, `@remarks`,
  `@example` (several; no fence means a `tsv` block), `@throws`, `@see`, `@deprecated`, `@defaultValue`,
  `@privateRemarks` (parsed, never shown). Other tags are kept verbatim.
- **Modifier tags**: `@public @internal @alpha @beta @experimental @readonly @override @sealed @virtual
  @eventProperty` are shown as labels on one line after the summary; they change nothing else.
  `@packageDocumentation` makes the comment the module's: it is attached to no declaration.
- **Inline tags**: `{@link Name}`, `{@link Name | text}`, `{@link Class.member}`, `{@link ns.name}`,
  `{@link https://url | text}`, `{@inheritDoc Name}` (fills what the comment lacks from the target's doc;
  depth-limited, so cycles end) and `{@label}` (dropped). A `{@link}` to a name with a file is rendered as
  `[text](file:///path#Lline)`, resolved like go-to-definition; otherwise as code. Code spans and fences are
  not scanned.
- **Order**: deprecation, summary, modifiers, remarks, type parameters, parameters, returns, throws,
  default value, examples, see, other tags.
- **Modules**: hover on an import path or a default-import name shows the `@packageDocumentation` and the
  exports with their signatures (at most 40, then `… e mais N`). `ns.` completion lists the exports with docs.
- **Diagnostics** (severity 4, Hint, no tag; never an error, invisible to build and run): `@param` or
  `@typeParam` naming something the declaration lacks (only for functions, methods, constructors, classes,
  interfaces and aliases), unknown block tag (with the closest known one), malformed inline tag (no target,
  unclosed, invalid name) and an unresolved `{@link Name}`.
- **Libraries**: the `.d.tsv` keeps the comment text, so a `.tsvl` hovers with TSDoc.

## Signature help

`textDocument/signatureHelp` answers for the innermost call whose argument list holds the cursor
(function, method, `new`): one signature, its parameters with their `@param` text, and
`activeParameter` from the commas before the cursor. A call being typed need not parse. It works
across modules, aliases, remote packages and the standard library. Anything that is not a call
answers `null`.

## Outline

`documentSymbol`: functions, classes (with constructor, fields and methods),
interfaces, enums (with members), type aliases and top-level variables, from the
syntax tree alone (it works while the document has a type error).

## Robustness

Every message is handled under a `recover`: a panic answers `-32603` for a
request, is dropped for a notification and never ends the server. An analysis
that panics yields a diagnostic `internal error: ...`. Requests on a document
that is not open are `-32602`; on a position outside the text, `null`.

## Implementation

`compiler/analysis.go` reads the AST and `Info` the checker already produces
(`Refs`, `Types`, `Sigs`, `FuncOf`, the class tables); there is **no hook in the
checker's hot path**, so `tsv build` and `tsv run` pay nothing (spec/decisions.md,
stage 26b). The one addition to the compiler is `checkAll`, which `checkModules`
calls with zero options and which also returns the `Info` built before an error.

## Limits

- Full document sync only; each change re-checks the whole program (the
  compiler is not incremental). Fine for the sizes of `examples/`.
- One diagnostic per document, because the checker stops at its first error.
- Types in a hover after the first error are those the checker had reached.
- No references, rename, signature help, formatting or code actions.
- Workspace folders are not indexed; only open documents and what they import
  are known.
