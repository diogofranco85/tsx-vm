# TSX-VM for VS Code

Highlighting, snippets, a language server and a debugger for `.tsv` programs. It is not published:
build a `.vsix` and install it from the file.

Setup guide (install, `tsv.path`, snippets table, debugging, troubleshooting, other editors): [docs/tooling/editor.mdx](../../docs/tooling/editor.mdx). `node editors/vscode/snippets.test.js` compiles every snippet.

## Build and install

```sh
cd editors/vscode
npx @vscode/vsce package          # writes tsx-vm-0.1.0.vsix
code --install-extension tsx-vm-0.1.0.vsix
```

`vsce` asks for a repository and a license; `package.json` is `private`, so it
is never uploaded anywhere. There is no build step: the extension is a
`package.json`, a TextMate grammar, a snippets file, the 20-line `adapter.js` (debugger) and
`extension.js` with `lspclient.js` (language server). The extension has **no npm
dependency**: `lspclient.js` is a small hand-written JSON-RPC client over stdio,
so `vscode-languageclient` is not needed.

## Language server

The extension starts `tsv lsp` when a `.tsv` file opens (activation `onLanguage:tsv`) and
connects its answers to VS Code: diagnostics (syntax and type errors with their exact
range), hover (types and signatures), go to definition (across modules, aliases and
remote packages already in the cache or `vendor/`), completion (names in scope, members
after `.`, keywords), signature help (`(` and `,`, with the active parameter) and the outline.
Documentation comments (`/** ... */`, with `@param`, `@returns`, `@example`, `@deprecated`)
show in hover, completion and signature help; a deprecated symbol is struck through in
completion and a use of it is crossed out in the editor. Unsaved buffers are what is checked; nothing is
downloaded. The binary is found as for the debugger, or with the `tsv.path` setting (machine scoped: only your user settings count, a workspace's `.vscode/settings.json` cannot choose the program).

If `tsv` cannot be started, a warning says so and highlighting, snippets and the
debugger keep working: `adapter.js` does not depend on `extension.js`.

`node editors/vscode/test.js [path/to/tsv]` drives `lspclient.js` against a real
`tsv lsp` (no VS Code needed).

## Debug

The debugger is inside the `tsv` binary (`tsv debug`, a Debug Adapter Protocol
server on stdio). Put `tsv` on `PATH` (`make build`, then copy `bin/tsv`), or
start VS Code with `TSV_PATH=/path/to/tsv`. Node must be installed, which VS
Code already needs for extensions' `"runtime": "node"` adapters.

`.vscode/launch.json` of your project:

```json
{
  "version": "0.2.0",
  "configurations": [
    {
      "type": "tsv",
      "request": "launch",
      "name": "Debug this file",
      "program": "${file}",
      "stopOnEntry": false,
      "allow": ["--allow-read"],
      "virtualClock": false
    }
  ]
}
```

The Run and Debug panel lists each fiber as a thread, shows locals, `this`,
fields, closure variables, `Map` and `Set` entries, evaluates expressions in
the Debug Console and the Watch panel, and pauses on thrown errors (all, or
only uncaught).
