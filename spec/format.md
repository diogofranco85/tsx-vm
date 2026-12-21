# Formatter (`tsv fmt`)

`tsv fmt` rewrites source files into one canonical layout. It has **no
options**: the same program always formats to the same text, and formatting
formatted text changes nothing (idempotence). It never changes the meaning of
a program: parsing the output gives the same AST as parsing the input.

The formatter is token based. It keeps every token and every comment, and
decides only whitespace, so it cannot lose code. A file with a syntax error is
refused with the compiler's diagnostic (`file:line:col: message`) and left
untouched.

## Rules

| Topic | Rule |
|---|---|
| Line endings | `\n`; one final newline; no trailing whitespace |
| Indentation | 2 spaces per level, never tabs |
| Indent level | one level per open `{`, `(`, `[` or `${` whose opener ends its line; a line that starts with a closer sits at the opener's level |
| Continuation | a line that starts with a binary operator, `.`, `?.`, `?` or `:` of a conditional, or follows one, or follows `else`, `do` or the `)` of an `if`/`for`/`while` header (when no `{` follows), gets one extra level |
| `switch` | `case` and `default` sit at the level of the body; their statements get one extra level |
| Line breaks | **kept as written**; the formatter never joins or splits lines (no line width) |
| Blank lines | runs collapse to one; none right after an opener or right before a closer; none at the start of the file |
| Semicolons | a `;` that ends a statement or member is **removed** when a line break, `}` or the end of file follows, unless the next line starts with a token that could continue the expression (`(`, `[`, a template, `+`, `-`, ...). `for (;;)` headers, and `;` between things on one line, stay |
| Shifts | `<<`, `>>`, `>>>` and their `=` forms are written without spaces inside (the source has two or three adjacent `<`/`>` tokens; the formatter keeps them joined); `~` is unary. Golden: `compiler/testdata/fmt/bitwise.tsv` |
| Strings | double quotes; `\'` becomes `'`, `"` becomes `\"`; no other escape changes |
| Numbers, bigints, templates | kept exactly as written; a tag stays attached to its template (`` sql`...` ``) |
| `keyof`, `T[K]`, rest | `keyof T` has one space; `T[K]` and `E["k"]` none inside the brackets; a rest parameter is `...name: T` (no space after `...`). Golden: `compiler/testdata/fmt/keyof.tsv` |
| Patterns | `[a, , b = 1, ...rest]` formats `[a, , b = 1, ...rest]`; `const { x, y: yy = 3 } = o` has one space inside `{ }` and around `:` after the key and `=`; a hole is `[, b]`. Same rules as array and object literals, so there is no token of its own. Golden: `compiler/testdata/fmt/destructuring.tsv` |
| Spaces | one around binary operators, `=`, `=>`, `?`/`:` of a conditional and `\|` in types; one after `,`, `;` and a type or property `:`; none before them; none inside `()` and `[]`; one inside `{ }` (none in `{}`); `if (`, `for (`, `while (`, `switch (`, `catch (`, `function (`; none after a unary operator or a spread `...` or before a call's `(`; none in `Array<T>` |
| Commas | trailing commas and `,` or `;` separators are kept as written |
| Getters and setters | `get` and `set` are contextual modifiers, spaced like `static` or `override` (`static get x(): T { ... }`); in interfaces `get x(): T` and `set x(v: T)` follow the property rules. Golden: `compiler/testdata/fmt/accessors.tsv` |
| `.d.tsv` | the declaration file of a compiled library (stage 39b) formats like any file: `declare` is an ordinary word and a body-less method ends in `;`. Golden: `compiler/testdata/fmt/declarations.d.tsv` |
| Comments | every comment is kept, in order. A comment that follows code on its line stays on that line, one space after it; a comment on its own line takes the indentation of the next token (the inner level before a closer); a block comment whose lines all start with `*` is re-aligned; any other multi-line block comment is kept verbatim |

## Command line

```
tsv fmt [--check] [path...]   files or directories (default "."); directories
                              are searched for *.tsv, skipping *.d.tsv and
                              hidden directories
tsv fmt -                     standard input to standard output
```

Without `--check`, each file that changes is rewritten and its path printed.
With `--check`, nothing is written; the paths that would change are printed and
the exit code is 1. Files with errors print their diagnostics to stderr and
make the exit code 1 in both modes.

## Guarantees checked by the tests

- parse, format, parse gives the same AST (positions aside) for every example,
  the stdlib sources (`stdlib/*.tsv` and `stdlib/modules/*.tsv`) and the
  fixtures under `compiler/testdata/fmt`; files under a `stdlib/` directory are
  parsed with the standard-library syntax (`native` declarations, rest
  parameters), both by the tests and by `tsv fmt`;
- `extension<T> T[] { ... }` (generic extension, stage 42) prints the type parameters glued to `extension`, then the target;
- `record Name<T>(a: A, b: B) implements I { ... }` (stage 46) needs no rule: the tokens space like a class header with a parameter list; decorators before `record` and before a component (`@d record R(@f a: A)`) space like those of a class and a parameter, with no rule of their own (case `recorddecorators`);
- `using x = e` and `await using x = e` (stage 43) need no rule: the tokens space like `const`;
- `Format(Format(x)) == Format(x)`;
- the same fixtures compare against their golden output.
