# TSX-VM for VS Code

Highlighting, snippets and a debugger for `.tsv` programs. It is not published:
build a `.vsix` and install it from the file.

## Build and install

```sh
cd editors/vscode
npx @vscode/vsce package          # writes tsx-vm-0.1.0.vsix
code --install-extension tsx-vm-0.1.0.vsix
```

`vsce` asks for a repository and a license; `package.json` is `private`, so it
is never uploaded anywhere. There is no build step: the extension is a
`package.json`, a TextMate grammar, a snippets file and a 20-line `adapter.js`.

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
