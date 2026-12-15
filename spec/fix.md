# `tsv fix` (stage 28)

`tsv fix [--check] [--bare] [paths...]` rewrites standard-module specifiers to
the canonical `tsv:` form.

- Default path `.`; walks `*.tsv` like `tsv fmt` (hidden directories and
  `.d.tsv` skipped) and also skips `vendor/`.
- The edits come from the parser's import nodes (`import ... from`, side-effect
  `import`, `export ... from`, `export * from`). Only the specifier text
  changes (`node:` becomes `tsv:`); the quote style and the rest of the file
  are untouched. Strings and comments that merely contain `"node:x"` are never
  edited. The language has no dynamic `import()`.
- `--bare` also rewrites a bare standard name (`"fs"` to `"tsv:fs"`). Off by
  default: the owner's decision covers only `node:`.
- Changed files are printed. `--check` writes nothing and exits 1 when any file
  would change. A file that fails to parse is reported on stderr, skipped (never
  written) and does not change the exit code (examples/error.tsv is broken on purpose).
- Writes are atomic (temp file in the same directory plus rename) and keep the
  file mode. The command is idempotent.
- `node:` specifiers of unknown or TSX-VM-only modules (`node:tdbc`) are
  rewritten too, so that the result compiles.
