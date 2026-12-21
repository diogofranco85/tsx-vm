# TSX-VM type system

TSX-VM takes TypeScript's syntax and gives it a sound static semantics. The
guiding rule: **if the checker accepts a program, the VM never needs to look at
a runtime type**. Everything below exists to keep that true.

Diagnostics are always `file:line:column: message`, in English.

## 1. Types

| Type       | Representation          | Notes |
|------------|-------------------------|-------|
| `number`   | IEEE-754 float64        | Same as TypeScript's `number`. |
| `i32`      | 32-bit two's complement | Opt-in. Wraps on overflow. |
| `i64`      | 64-bit two's complement | Opt-in. Wraps on overflow. |
| `bigint`   | arbitrary precision     | Literals end in `n`. |
| `string`   | immutable UTF-8         | `.length`, indices and ordering count UTF-16 code units, like JS; `s[i]` is a one-unit `string`. |
| `boolean`  | `true` / `false`        | The only type a condition accepts. |
| `null`     | the single empty value  | There is no `undefined`. |
| `void`     | absence of a value      | Only valid as a return type. |
| `never`    | the empty type          | Result of exhaustive narrowing; no value has it. |
| `T[]`      | heap array of `T`       | Also spelled `Array<T>`. A reference type; invariant (§9). |
| `[A, B]`   | tuple                   | Fixed length, positional types. |
| `"a"`, `1`, `true` | literal type    | Its base type at runtime (§4). |
| `A \| B`   | union                   | Untagged: each member keeps its own representation (§4). |
| `interface`| structural object type  | Fixed shape; no runtime property addition. |
| `class`    | nominal object type     | Identity by declaration, not by shape. |
| `enum`     | named constants         | Backed by `number` or `string`, as in TS (§4). |
| `(A) => B` | function type           | Closures capture by upvalue (§7). |
| `Promise<T>`| pending or settled value| See spec/concurrency.md. |

### Why both `number` and `i32`/`i64`

`number` is float64 so that TypeScript code means what it says: `7 / 2` is
`3.5`, not `3`. Integers are available when they are what you actually want:
array indices, bit manipulation, counters that must not lose precision past
2^53.

The compiler may emit integer instructions for a `number` when it can prove the
value is always integral, but this is an optimization, not a semantic
difference. The opcodes (`ADD_I32`, `ADD_I64`) are in the bytecode from the
start; the range analysis that selects them is deliberately **not** part of the
MVP, because a wrong proof is a correctness bug rather than a slow program.

## 2. No implicit conversions

Every operator requires operands of the same type. There is no numeric
promotion, no string coercion, no truthiness.

```ts
1 + 1.5          // ok: both number
"n = " + 1       // error: operator '+' cannot be applied to string and number
1 + 1n           // error: cannot mix number and bigint
if (xs.length)   // error: 'if' condition must be boolean, found number
```

Conversions are explicit function calls, and the lossy ones say so. Each
compiles to the opcodes or native listed (*implemented in stage 8*):

| Call | From | Emits |
|------|------|-------|
| `Number(x)` | `number` | nothing |
| | `i32` / `i64` | `I32_TO_NUM` / `I64_TO_NUM` (may lose precision above 2^53) |
| | `bigint` | `Number.fromBigInt` (nearest float64) |
| | `string` | `Number.fromString` (JS rules; invalid gives `NaN`) |
| `String(x)`, `x.toString()` | any primitive, nullable included | `TO_STR` (nothing for `string`) |
| `BigInt(x)` | `number` / `i32` / `i64` | `TO_BIG`, **traps** on a non-integral number |
| | `string` | `BigInt.fromString`, **traps** on invalid input |
| `i32(x)` | `number` | `NUM_TO_I32`, **traps** if not integral or out of range |
| | `i64` | `I64_TO_I32`, traps when out of range |
| | `bigint` | `BIG_TO_I64` `I64_TO_I32`, traps when out of range |
| `i64(x)` | `number` / `i32` / `bigint` | `NUM_TO_I64` / `I32_TO_I64` / `BIG_TO_I64` |
| `x.toFixed(d?)` | `number` | `Number.toFixed` |
| `Math.trunc(x)` | `number` | `number`, integral |

Every other pairing is an error (`cannot convert boolean to number with
Number()`). Except for `String`, the argument may not be nullable. Arrays
have no `String(x)`; `xs.toString()` and `xs.join(sep?)` are explicit.

`parseInt`, `parseFloat`, `isNaN` and `isFinite` exist as globals and as
`Number.*`, but take the declared type only: `isNaN("x")` is an error, not a
coercion. `encodeURIComponent`, `encodeURI`, `decodeURIComponent` and
`decodeURI` are globals with JS semantics (`URIError` on malformed input), and
`String.fromCharCode` / `String.fromCodePoint` are static (`...xs` only as the
sole `number[]` argument).

**Template strings are the one exception.** A `${x}` substitution accepts any
primitive (`string`, `number`, `i32`, `i64`, `bigint`, `boolean`, `null`, and
their nullable forms) and converts it with `TO_STR`, printing like JS
`String(x)` (a bigint without its `n`). `void` and arrays are rejected; the
message suggests `.join(",")`.

`i32(x)` traps instead of truncating silently: a silent truncation is the class
of bug this language exists to prevent.

### Ordering and bigint

`<`, `<=`, `>`, `>=` apply to `number`, `i32`, `i64`, `bigint` and `string`,
with both sides of the same type. Strings compare by UTF-16 code units, like
JavaScript (not by UTF-8 bytes), through `LT_STR`; `>` is `SWAP LT_STR` and
`>=` is `LT_STR NOT`, exact because strings have no NaN. `bigint` has every
arithmetic operator including `**`, no unary `+` (as in JS, where `+1n`
throws), and never mixes with `number`. Division truncates toward zero and
`/ 0n` traps.

### Bitwise operators

`&`, `|`, `^`, `<<`, `>>`, `>>>` and `~` (and `&=`, `|=`, `^=`, `<<=`, `>>=`,
`>>>=`) work as in JavaScript on `number`, `bigint`, `i32` and `i64`; both
operands have the same type and the result has it too. On `number` the
operands go through ToInt32 (NaN, the infinities and -0 give 0), a shift
count uses its low 5 bits, `>>>` yields an unsigned value, and the result is
a float64. On `bigint` they are arbitrary precision in two's complement; a
negative count shifts the other way; `>>>` is a compile error ("BigInts have
no unsigned right shift, use >> instead"). On `i32`/`i64` they wrap at the
width and the count is masked to 5 or 6 bits. Precedence: `|` < `^` < `&`
sit between `&&` and `===`; the shifts between `+` and `<`. No truthiness:
`if (a & b)` still needs a boolean. The lexer yields `<` and `>` singly and
the parser joins adjacent ones into a shift, so `Array<Array<number>>` is
unchanged.

## 2a. Arrays

*Implemented in stage 8.*

- `T[]` and `Array<T>` are the same type, nest (`number[][]`), and combine
  with `null` both ways: `(string | null)[]` holds nullable elements,
  `number[] | null` is a nullable array.
- Arrays are references. `===` and `!==` compare identity (`EQ_REF`), and an
  array may be compared with `null` directly.
- Element types are **invariant**: `string[]` is not assignable to
  `(string | null)[]`, since writing a null through the second alias would
  break the first.
- A literal infers its type from its elements, which must share one type;
  a `null` element makes it `(T | null)[]` (`[1, null]` is
  `(number | null)[]`). An empty literal needs a context:
  `const xs = []` is an error, `let xs: number[] = []` is fine. A context
  also lets `[1, 2]` initialize a `(number | null)[]`.
- `a[i]` takes a `number` index. A fractional or out-of-range index
  **traps**; there is no `undefined`. `.length` is a `number`.
- Narrowing applies to variables, never to elements: after
  `if (xs[0] !== null)`, `xs[0]` is still `T | null`, because another
  reference to the same array may have written it. Copy the element into a
  `const` to narrow it.
- `a[i] op= v`, `a[i]++` and `++a[i]` evaluate `a` and `i` once.
- `for (const x of xs)` walks the array by index and re-reads `.length` on
  every iteration.
- Methods follow JS, with the return types made honest: `pop`, `shift` and
  `at` return `T | null`; `push`/`unshift` return the new length; `slice`,
  `concat`, `reverse`, `fill`, `indexOf`, `lastIndexOf`, `includes`,
  `join(sep?)`. `sort()` without a comparator works on `number[]` (numeric
  order) and `string[]` (UTF-16 order). `map`, `filter`, `reduce`,
  `forEach`, `find`, `findIndex`, `some`, `every`, `sort(cmp)` and the other
  callback methods are in §7.

String methods: `at` and `codePointAt` return `T | null`; `charAt`,
`charCodeAt`, `indexOf`, `lastIndexOf`, `includes`, `startsWith`,
`endsWith`, `slice`, `substring`, `toUpperCase`, `toLowerCase`, `trim`,
`trimStart`, `trimEnd`, `repeat`, `padStart`, `padEnd`, `split` (returns
`string[]`), `replace` and `replaceAll` (string patterns only) keep their JS
signatures. Optional parameters are omitted arguments, never `undefined`.

## 2b. Tuples

*Implemented in stage 10.*

- `[number, string]` is a tuple: a fixed length and a type per position.
  Labels document the positions and are ignored: `[x: number, y: string]`.
  Optional and rest elements are not supported yet (a tuple *rest parameter*, §19, is a different thing).
- At runtime a tuple is an array (`ARRAY_LIT`), so `===` is identity.
- `t[0]` with a constant index has that position's type; an index out of
  range is a compile error (`index 2 is out of range for the tuple [number,
  string] of length 2`). A computed index gives the union of the element
  types, and a fractional or out-of-range one traps like any array index.
  Writing needs a constant index, which says whose type applies.
- `t.length` has the literal type of the length (`2`).
- `for (const e of t)` binds `e` to the union of the element types.
- A tuple literal needs its type from the context:
  `const p: [number, string] = [1, "a"]`. Without one, `[1, "a"]` is still an
  error, because array elements must share one type.
- **Assignability is invariant, like arrays.** `[A, B]` is assignable only
  to the same tuple (elements equivalent position by position), never to
  `(A | B)[]` nor to `[A, B | null]`: a tuple is mutable, and writing a
  `B` into position 0 through the array alias would break the tuple. A
  readonly tuple would make the widening sound; it comes with `readonly`
  arrays.
- No array methods are available on a tuple yet; only indexing, `.length`
  and for-of.

## 3. `null`, and nothing else

*Implemented in stage 4:* `T | null` for every primitive `T`, `type` aliases,
narrowing by `=== null` / `!== null` (also through `!`, `&&`, `||` and early
exits), `??` and `??=`. General unions and literal types are in §4.
A narrowing is dropped when the variable is assigned, at the head of a loop
whose body assigns it, and, for mutable globals, at every call to a user
function, since the callee may assign it.

*Optional chaining (stage 9a):* `a?.b`, `a?.m(x)`, `a?.[i]` and `f?.(x)`
need a nullable receiver (on any other type `?.` is an error that says so).
A null short-circuits the whole chain, as in TS: `a?.b.c` reads `.c` only
when `a` is not null. The chain's type is `T | null`, or `T` when `T` is
already nullable; a chain ending in a void call is a statement-only `void`.

There is no `undefined`. A type is nullable only if it says so:

```ts
let a: string = null          // error: cannot assign null to string
let b: string | null = null   // ok
b.length                      // error: 'b' is possibly null
b?.length                     // ok: number | null  (null short-circuits)
(b ?? "").length              // ok: string
if (b !== null) { b.length }  // ok: narrowed to string inside the branch
```

Consequences of having no `undefined`:

- Every binding has an initializer, or a type and a definite assignment before
  first use.
- An optional property `p?: T` has type `T | null`, not `T | undefined`.
- An out-of-range array read **traps** rather than producing `undefined`. This
  is the single largest behavioural difference from JavaScript, and it is
  intentional: `undefined` leaking out of an array read is how most JS type
  errors begin.
- A missing `Map` key returns `T | null`, so the check is forced.

## 3b. Object spread

`{ a: 1, ...o, b }` builds a new object; entries apply left to right, each operand evaluated
once, and a later entry overrides an earlier one (the field type is the later one). It lowers to
`NEW` plus one read and one `SET_FIELD` per field: no new opcode.

- The source contributes **only the fields of its static type** (a subtype's extra fields are
  not copied, unlike JS). A class instance contributes its public instance fields: no methods,
  getters/setters, `private`/`protected` or static members. Interface method members are not
  copied; a property of function type is.
- The result is a plain, mutable (`readonly` is dropped) anonymous object type; with an expected
  object type it has exactly that type's members (extra spread fields are dropped, missing
  required ones are an error, each field must be assignable). Written properties are checked for
  excess against the expected type; spread ones are not.
- `T | null` is accepted: `null` copies nothing and the fields from it become optional (`F |
  null`) unless a later entry sets them. An optional source field overrides only when it is not
  `null`; over an earlier field of type `E` the result is `E | F` (not optional if `E` was not).
- Errors (file:line:col of the operand): non-object operands (numbers, strings, arrays,
  tuples, enums, functions), unions of object types (narrow first), library classes such as
  `Map`/`Set`; a written property that a later spread always overrides is an error, as in TS.
  `as const` on a literal with a spread is an error. A generic `T` is checked at each
  instantiation (monomorphization), so it is accepted when `T` is an object type there.

## 3c. Destructuring

`const [a, b] = v`, `const { x, y: yy } = v`, in `let` and `const`, in the parameters of
functions, arrows and methods (`({ x, y }: Point) => ...`, the type is written on the whole
pattern), in `for (const [k, v] of xs)` and in assignment expressions (`[a, b] = [b, a]`,
`({ x } = p)`, targets may be properties and elements). Patterns nest, arrays have holes
(`[, b]`) and rest (`[a, ...rest]`, `{ a, ...rest }`), and any element may have a default. There
is no new opcode, opcode operand or file format: the parser lowers a pattern to a hidden
`const` that holds the source, evaluated once, plus one declaration (or assignment) per name,
in source order. Each reads its part through a `PatGet` node that the checker types from the
source's type and rewrites to existing expressions (`Info.Desugar`): an index, a `.length`
test, a field read, `??`, `slice` or an object spread.

- **Tuples** keep each element's type; the arity is checked at compile time: a binding past the
  end is an error (`the tuple [number, number] has no element at index 2`), fewer bindings than
  elements are fine, and `...rest` is the tuple of the remaining elements. A default on a tuple
  element is an error (it is always present). A literal that is the source of an array pattern
  is typed as a tuple (`const [a, b] = [1, "x"]`, `[a, b] = [b, a]`).
- **Arrays** `T[]`: each binding is `T | null` and a missing element is `null`, not a
  `RangeError` (`i < xs.length ? xs[i] : null`). With a default (`[a = 0] = xs`) the binding is
  `T` and the default runs only when the element is missing; an element that is present and
  `null` stays `null`. `...rest` is `T[]` and may be empty. Nesting needs a default
  (`[[a, b] = [0, 0]] = xs`), since the element may be null.
- **Objects**: only the declared fields of the source type are read; an unknown key is an error.
  Methods of a class are read as bound closures, as in `const f = obj.m`; `private` and
  `protected` follow the usual access rules. A required field binds its type. An **optional**
  field binds `T | null`; a default gives `T` and runs when the field is absent (`null` at
  runtime, as optional fields read `null` everywhere): `{ y = 3 } = p`. A default on a field
  that is not optional is an error, also when its type is `T | null`, because `null` is a value
  there, not "absent" (there is no `undefined`). `{ a, ...rest }` copies the remaining fields
  of the static type like an object spread (§3b: class instances give their public fields,
  optional fields stay optional, library classes and non-objects are errors).
- **The source** may not be `null`, nullable or a union (narrow it first), and an array pattern
  needs an array or tuple (iterables such as `Map` and `Set` are read with `for...of`, not
  with `[a, b] = set`). Errors point at the pattern, the element or the default, with
  file:line:col.
- **Order**: the source is evaluated once; names are bound left to right, a default sees the
  names bound before it, and is evaluated only when needed. In `for...of` the names are
  declared in the body's scope, fresh at each iteration (closures capture per iteration), and a
  body that redeclares one of them is an error. `let` makes every name assignable, `const`
  none. In an assignment expression the value of the whole is the right-hand side.
- **Limits**: a parameter pattern has no default of its own (`({ x }: P = {...})`), cannot be
  optional, a rest parameter, a constructor property or part of a function type; a pattern in
  `catch (...)` and in the initializer of a classic `for` is refused with a dedicated message;
  `export const [a, b] = v` exports each name; a compiled library cannot hold destructuring in
  a generic function (its source text is renamed name by name).
- **Tooling**: the hidden variables (names starting with `%`) are not in the locals table, the
  outline or hover; the names of a pattern are ordinary locals for the debugger and the
  language server, and a destructured parameter is written as the pattern in signatures.

## 4. Unions and narrowing

*Implemented in stage 9c.*

**Literal types.** `"a"`, `-1`, `2.5`, `true` and `false` are types, usually
in a union: `type State = "idle" | "running" | "done"`. A literal type is
assignable to its base (`"a"` to `string`), never the reverse: assigning a
`string` to a `"a" | "b"` is an error. A literal expression takes its
literal type only where the context lists it (an annotation, a parameter,
a return type, a `case`, the other side of `===`); otherwise it is its base,
so `const x = 5` is `number`. An operator sees a literal type as its base:
`k + "!"` is a string, and `x++` on a `0 | 1` is refused, since it could
leave the type.

**Unions.** `A | B` may combine any types but `void`: primitives, literals,
arrays, functions, object types and classes, plus `null`. A union is
flattened, deduplicated and printed in a fixed order; a literal next to its
base is absorbed (`"a" | string` is `string`). A union may not mix `number`
with `i32` or `i64`: typeof calls all three "number", so nothing could
narrow them (`union type 'number | i32' is not supported`). A union value
carries no tag: each member keeps its own runtime representation, which
already tells the members apart (spec/bytecode.md, "Execution model").

A union has no operators and no members until narrowed: `x + 1` on a
`number | string` is `operator '+' cannot be applied to the union number |
string; narrow it first`. The exceptions are `===`/`!==` between members
of one primitive base (a literal union with a literal, say), identity
between references, printing (`console.log`, and `${x}` or `String(x)` on
a union of primitives), and reading a property every member of a union of
objects has, typed as the union of the members' property types.

**Narrowing** is flow-sensitive, of plain variables only, and happens in
these positions:

| Form | Narrows |
|------|---------|
| `x !== null`, `x === null` | removes or selects `null` |
| `typeof x === "string"` (and `!==`) | the members typeof gives that kind: `"string"`, `"number"`, `"bigint"`, `"boolean"`, `"object"` (arrays, objects and `null`), `"function"` |
| `x === "a"` where `x: "a" \| "b"` | literal types, enum members |
| `x instanceof C` | class types, also inside a mixed union |
| `d.kind === "circle"` | the variable `d`, to the members whose literal-typed `kind` may equal it |
| `switch (x)`, `switch (d.kind)` | each clause, as `===` would |
| `if (...) return;` | the code after it |

`!`, `&&`, `||` and `?:` compose them. A narrowing is dropped when the
variable is assigned, at the head of a loop whose body assigns it, and,
for mutable globals, at every call. A discriminant narrows the *variable*
`d`, which is sound; `d.kind` itself, a property, is never narrowed.

**`switch`** works on a number, string, boolean, enum or literal union (or
`d.kind`), with `case` fallthrough, `break` and `default` as in JS. A
`default` must be the last clause. Each clause is narrowed to the values
that select it; a clause reached by falling through gets the union of the
narrowings of the clauses that fall into it, unless one of their bodies may
assign the variable, or one of their cases is not a constant. A case that
can never match (`case "c"` on `"a" | "b"`, or a duplicate) is an error.

**Exhaustiveness.** A switch over a finite type (a literal union, an enum,
a boolean, or a discriminated union whose discriminants are literals)
whose cases cover every member is exhaustive: it needs no `default`, code
after it whose every clause returns is `unreachable code`, and a function
ending in it returns on every path. A missing case is an error only when
the code relies on exhaustiveness: a non-void function falling off the end
(`switch is not exhaustive: missing "square"`), or a `never` check.

**`never`** is the empty type, assignable to everything. A variable has it
where it can have no value left: in the `default` of an exhaustive switch,
or after a switch whose clauses all return. The classic check
`const _exhaustive: never = s` compiles exactly when nothing is left; if a
switch missed members it says which (`switch is not exhaustive: missing
"square", "tri"`). A function returning `never` needs `throw` (stage 10).

**`enum`.** `enum E { A, B = 5, C }` counts from 0 or from the member
before; `enum C { R = "r" }` has string values, and a member after a string
one needs its own initializer. Initializers are literals. `const enum` is
the same. `E.A` is a constant whose type is that member; the enum's type is
the union of its members, nominal per enum (`0` is not an `E`, and another
enum's members are not either). At runtime a member is its value, a
`number` or a `string`, and console.log prints that value, as in TS.
`let d = E.A` infers `E`. There is no reverse mapping: `E[0]` is an error,
and `E` is not a value.

## 5. Inference

Inference is **local**: within one function body, never across function
boundaries.

```ts
const x = 5             // number   (not the literal type 5)
const s = "hi"          // string
const xs = [1, 2, 3]    // number[]
const t = [1, "a"]      // error: elements must share one type; annotate (number | string)[]
const e = []            // error: cannot infer the element type of an empty array
const m = [1, null]     // (number | null)[]
let n = null            // error: cannot infer a type from null alone
```

What is **always** annotated, by design:

- the parameters and return type of a `function` declaration or expression;
- class fields without an initializer.

Inferring return types requires analysing a whole function before checking its
callers, which breaks mutual recursion and makes error messages point at the
wrong place. Writing the return type is cheap and documents intent.

**Arrow functions** are the exception, because they are checked where they
are written (*stage 9a*):

- An arrow's parameter types come from the function type the context expects
  (*contextual typing*): `xs.map(x => x * 2)`,
  `const f: (n: number) => number = n => n + 1`. An annotation wins over the
  context. With no context, every parameter must be annotated:
  `parameter "x" needs a type annotation; nothing gives it one here`.
- An arrow's return type is inferred from its body, unless annotated
  (`(x: number): string => ...`). An expression body gives the expression's
  type. A block body gives the common type of its `return`s (they must
  agree, except that a `null` makes the result `T | null`), or `void` if it
  has none; a disagreement is an error asking for an annotation. When the
  context expects `R` and the inferred type is assignable to `R`, the arrow
  has type `... => R`, so `x => x` serves where `(x: number) => number | null`
  is expected. Where the context expects `void`, an expression body's value is
  discarded: `xs.forEach(x => out.push(x))`.
- An unannotated arrow passed where the context is a union takes its parameter types from the
  union's only function type (`exec(cmd, options | callback)`); with two function types it is
  an error, as before.
- A callback may declare fewer parameters than the caller passes, as in JS
  (`xs.map(x => ...)` ignores the index and the array). This is a property of
  the callback methods, not general assignability, which stays exact (§7).

Literal types arise only from a context that lists them (§4), so a plain
`const` stays widened and assignable; an enum member widens to its enum.

## 6. Generics: monomorphization

Each distinct instantiation of a generic produces its own specialized code and
its own entry in the function table. `identity<number>` and `identity<string>`
are two functions in the bytecode.

**Narrowing in generic bodies.** An instance's body is checked with concrete
types, so inside any instantiation the "always true/false" comparison
diagnostics are off (the test still compiles), and an `if`/`else` branch whose
condition narrows a variable to `never` is dropped unchecked and uncompiled.
Non-generic code keeps the diagnostics (spec/decisions.md).

**Why not erasure.** Erasure needs one uniform representation for `T`, so every
`T` becomes a boxed pointer. That would box every element of `Array<number>`
and force the VM to inspect types at runtime, contradicting the core premise of
a typed bytecode.

**What it costs.** Code size grows with the number of instantiations, and
separate compilation becomes impossible. The second cost is already paid:
`import`/`export` are resolved at compile time (stage 13, section 13), so the compiler
always sees the whole program.

**Rules.**

- Instantiation is driven by call sites and by type annotations; a generic that
  is never instantiated emits no code.
- Constraints (`<T extends Shape>`) are checked against each instantiation: a
  type argument must be assignable to its constraint, or the instantiation is
  an error at the use that asked for it.
- Recursive instantiation (`f<T>` calling `f<T[]>`) is a compile error with the
  cycle printed, rather than an infinite expansion.
- Monomorphization keys on the *types*: the same type arguments are one
  instance, wherever they are written.

**What can be generic** (*stage 11b*).

| Declaration | Form | Instance name |
|---|---|---|
| function (top level only) | `function id<T>(x: T): T` | `id<number>` |
| top-level arrow | `const id = <T>(x: T): T => x` | `id<number>` |
| class | `class Box<T> { ... }` | `Box<number>` |
| interface | `interface Pair<A, B> { ... }` | `Pair<string, number>` |
| type alias | `type List<T> = T[]` | (the alias is expanded) |
| method | `map<U>(f: (v: T) => U): Box<U>` | `Box<number>.map<string>` |

A type parameter list is `<T extends Bound = Default, U>`: the bound is
optional, a default is optional, and a parameter without a default cannot
follow one with a default.

**Type arguments.** A type reference writes them (`Box<number>`), a call
writes them before the parentheses (`id<number>(1)`, `new Box<number>(1)`).
Omitted arguments come from, in order: explicit arguments (a prefix of the
list), inference, then the parameter's default. A generic type written
without any arguments needs every parameter to have a default.

**Inference.** For a call, an argument's type is matched against its
parameter's written type: `T` takes the argument's type (widened, so a
literal gives its base), `T[]` takes the element type of an array, a function
type matches its parameters and result, an object type matches member by
member, and `Box<T>` matches an argument that is an instance of `Box`. An
arrow function with unannotated parameters is checked last, with the
parameter types the arguments already fixed (*contextual typing*, §5); its
result type then fixes the rest (`map<T, U>(xs: T[], f: (x: T) => U)`).
`new Box(1)` infers the class's parameters the same way from the constructor
arguments. The return type never drives inference. When a parameter is left
without a type the call is an error asking for explicit arguments.

**Limits.**

- A generic body is checked at each instantiation, with the type parameters
  bound to the concrete types, not once in the abstract: an error inside a
  generic reports where the body is written, at the first instantiation that
  triggers it, and a generic that is never instantiated is not checked past
  its syntax.
- A generic function cannot be used as a value (`const f = id`); call it.
- A generic arrow must be a top-level `const` with a return type, and a generic
  `function` must be declared at top level, not inside another function
  (`a generic function must be declared at top level`).
- A generic method is not virtual: it cannot be `abstract`, appear in an
  interface or object type, or be overridden. A generic class may declare
  `static` methods (stage 47): the class's type parameters are not in scope
  there (`type parameter "T" of class "Box" is not in scope in a static
  method`), so a static that needs a type declares its own,
  `static of<U>(x: U): Box<U>`, and is called `Box.of(1)` or `Box.of<number>(1)`.
  Static fields and accessors stay refused (`a generic class cannot declare
  static fields`): there is no one `Box` to hold them.
- `instanceof` needs a non-generic class.
- Function types do not take type parameters.

**Callback array methods.** `map`, `filter`, `reduce`, `sort` and the others
are written in TSX-VM in `stdlib/array.tsv` as generic functions
(`Array$map<T, U, F>(...)`, F being the callback type) and instantiated per element type and callback type
like any generic. Two rules exist only for that code. A parameter of function
type may be matched by a callback taking fewer parameters (a prefix, as in JS:
`xs.map(x => ...)`); the instance's parameter then has the callback's own
type and, since a call in that code passes every argument the method has, a
call through such a value drops the arguments the callback does not take. The
instance is named `<Array.map:(number) => number>` and has no line table.

## 7. Functions and closures

A function value is a pair of (code pointer, captured environment).
*Implemented in stage 9a*, except `this`.

- Function types are written `(a: number, b: string) => boolean`; the names
  are documentation. They nest, combine with `null` (`((x: number) => number)
  | null`) and form arrays (`((x: number) => number)[]`), which needs the
  parentheses. The return type extends as far as a type can, as in TS:
  `() => number | null` returns a nullable number.
- Function values are arrow functions, `function` expressions (a named one
  sees its own name), nested `function` declarations and top-level functions
  named as values (`xs.map(double)`). A nested declaration is hoisted to the
  start of its block, so siblings can call each other.
- Captured variables become **upvalues**. A `let` or parameter that is
  captured and assigned anywhere (inside or outside a closure) lives in a heap
  cell shared by the frame and every closure over it; a `const`, or a `let`
  that is never assigned, is copied by value. A hoisted function, and a
  function literal that calls itself through the name being declared, also
  captures through a cell, since the closure exists before the variable holds
  its value.
- A `for (let ...)` loop gives each iteration a fresh binding, as in JS: a
  closure made in one iteration keeps that iteration's value. The same holds
  for `for...of` and for every block.
- A direct call of a top-level function compiles to `CALL`; any other call of
  a function-typed value (a variable, an element, a call result) to
  `CALL_CLOSURE`. The argument count and types are checked against the
  function type. `f?.(x)` calls a nullable function.
- `===` and `!==` compare function values by identity. A function value is not
  printable by `${}`, `String()` or `toString()`; `console.log` shows it as
  Node does, `[Function: name]` or `[Function (anonymous)]`.
- Narrowing and closures: a refinement made outside a closure holds inside it
  only for a variable nothing ever assigns, since the closure may run after any
  assignment; inside a hoisted function no outside refinement holds. A call to
  a closure, like a call to any user function, drops the refinements of every
  variable some closure assigns and of every mutable global.
- `map`, `filter`, `forEach`, `find`, `findIndex`, `findLast`,
  `findLastIndex`, `some`, `every`, `reduce`, `reduceRight`, `flatMap` and
  `sort(cmp)` take callbacks of `(value)`, `(value, index)` or
  `(value, index, array)` (`(acc, value, index, array)` for the reduces,
  `(a, b)` returning `number` for sort). `find` and `findLast` return
  `T | null`; the predicates must return `boolean`, since there is no
  truthiness. `reduce` without an initial value traps on an empty array
  (`reduce of an empty array with no initial value`); its accumulator type is
  the initial value's type, or the element type. `sort(cmp)` is in place,
  stable and O(n log n). Like JavaScript, the loops never visit indices
  appended during the call.
- Arrow functions and `function` expressions differ only in syntax. There is no
  dynamic `this`: inside a method `this` is a typed, immutable parameter, so
  `self = this` and `.bind()` have no reason to exist.
- Overloading is not supported. Use a union parameter or distinct names.
- Parameter and return types are invariant; a function type is assignable only
  when the signatures match exactly. *(Contravariant parameters are sound and
  can be relaxed later; starting strict means relaxing never breaks a program.)*

## 8. Classes and interfaces

*Implemented in stage 9b*; getters and setters are described below.

- `class` is **nominal**: two classes with identical fields are different
  types. `interface`, an object type literal `{ x: number; m(): void }` and
  `type P = { ... }` are **structural**: anything with the right members
  conforms (§9).
- Single inheritance, multiple interface implementation. `implements I` is
  checked structurally against the class's public members. An interface may
  `extend` interfaces.
- An object's shape is fixed at `new` or at the literal. There is no property
  addition or deletion, which is what lets a field access compile to a
  constant offset (`GET_FIELD`) instead of a hash lookup. Through a
  structural type the access goes through a per-(shape, view) table resolved
  when the program loads, still constant time (spec/bytecode.md, "Why
  views").
- **Object literals.** `{ x: 1, y }` (shorthand included) infers an anonymous
  object type from its entries, or is checked against the type the context
  expects. Against an expected type an unknown property is an error (`object
  literal may only specify known properties`), and so is a missing required
  one, as in TS. An optional property `p?: T` has type `T | null` and may be
  omitted, which stores `null`. A method member of an interface is given in
  a literal as a property holding a function (`{ greet: n => "hi " + n }`);
  method syntax inside a literal is refused. A literal never has a class
  type: classes are nominal, so use `new`.
- **Members.** `o.x` reads, `o.x = v`, `o.x op= v` and `o.x++` write, with
  `o` evaluated once. `?.` works on nullable objects. A property is never
  narrowed: after `if (o.x !== null)`, `o.x` is still `T | null`, since an
  alias may write it; copy it into a `const`. A union of classes has no
  members until narrowed with `instanceof`.
- **Fields** have a type, an initializer or both. An unannotated field takes
  its type from a literal or a non-generic `new C(...)` initializer; anything else needs
  the annotation. `field?: T` is `T | null` and starts as null. Parameter
  properties (`constructor(private x: number)`) are fields. Field
  initializers see `this` and the module scope, not the constructor's
  parameters, and run right after `super(...)`, in field order.
- **Constructors.** A derived class's constructor must start with
  `super(...)`; a missing constructor is synthesized, passing its arguments
  to the base constructor. `new C(args)` checks the arguments against the
  constructor.
- **Definite assignment.** A field without an initializer must be assigned
  by a top-level `this.x = v` statement of the constructor before `this` is
  used and before any `return`: reading it first is
  `field 'x' is read before it is assigned`, and finishing without it is
  `field 'x' has no initializer and is not definitely assigned in the
  constructor`. Until every field is assigned, `this` may only appear as
  `this.x` on an assigned field; using it any other way (a method call, a
  closure, passing it along) is an error. It is also an error once a
  subclass adds fields of its own, since those are assigned only after this
  constructor returns. This is stricter than TS, which lets `this` escape.
- **`this`** is a typed, immutable parameter of every method and of the
  constructor; it does not exist outside a class or in a static method.
  `super.m()` calls the base class's method directly; `super.x` is an
  error (use `this.x`).
- **Methods as values.** `obj.m` used as a value is a closure bound to
  `obj`, evaluated once: `xs.map(p.format)` works and keeps `this`. There is
  no dynamic `this`, ever, so `.bind()` has no reason to exist.
- `private` and `protected` are enforced by the checker and have no runtime
  representation. A `protected` member is reachable only through an
  instance of the accessing class or a subclass of it, as in TS. A
  `private constructor` allows `new C()` only inside `C`'s declaration, a
  `protected constructor` inside it and its subclasses (also `super(...)`
  from a subclass for `protected`); a `static` factory may call it.
- `readonly` is enforced at every assignment site; the declaring class's
  constructor may assign it through `this`.
- **Statics.** `static x = v` is a module global named `C.x`, initialized
  where the class is declared; `static m()` is a function. Both are reached
  as `C.x` and `C.m()`. A static field needs an initializer.
- **Overriding** (stage 15). A method that replaces a base method, abstract
  or not, must be written `override`; `override` with nothing to replace is an
  error, and so is `override` on a method that only satisfies an
  `interface`. A `private` base method is not overridable. The override may
  take wider parameters (contravariant) and return a subtype (covariant), and
  may widen visibility (`protected` to public) but never narrow it; this
  variance holds for method overrides only, plain function types stay exact.
  `final` on a method forbids overriding it; `final class` forbids extending
  it. Methods are dispatched through a vtable (`INVOKE_VIRTUAL`); a `final`
  method (or a method of a `final class`), or one no subclass in the complete
  program overrides, is devirtualized to a direct `CALL`. The decision is made
  after every module and generic instance is checked, so a subclass declared
  later still receives the calls. A compiled library keeps its calls of
  non-final methods virtual (the consumer may subclass), and a consumer keeps
  its calls of a linked library class's methods virtual (the library's
  private subclasses are not in its declarations).
- **Getters and setters.** `get x(): T { ... }` and `set x(v: T) { ... }`,
  also `static`, `private`, `protected`, `override`, `final`, and
  `abstract get x(): T;` in an abstract class. They compile to hidden methods
  `get$x` and `set$x` of the class (no new opcode, no change to the type table
  format): `o.x` is a call of `get$x`, `o.x = v` a call of `set$x`, devirtualized
  to a direct `CALL` exactly like a method that no subclass overrides, else
  `INVOKE_VIRTUAL`. A static accessor is a plain function. `o.x op= v`, `o.x++`
  and `??=` call the getter then the setter with `o` evaluated once. The
  getter's return type is required, as for a method; a setter takes exactly
  one plain parameter and returns `void` (written or not). Rules:
  getter-only is read-only (`cannot assign to 'x': it has a getter but no
  setter`), setter-only is write-only (`cannot read 'x': it has a setter but no
  getter`); with both, the types must be **equivalent** (TS 5.1 allows
  unrelated types; this language does not) and the visibility the same. An
  accessor cannot share a name with a field or method, in its class or across
  a base class. Overriding needs `override` and follows the method rules
  (variance, visibility, `final`, `private` not overridable), per half: a
  subclass that overrides only the getter inherits the base setter, as in TS.
  An accessor is never narrowed: `if (o.x !== null) o.x.length` is an error,
  since a getter may return another value each time; reading one counts as
  running user code, so it also drops the narrowing of mutable globals. Using
  an overridable accessor through `this` in a constructor is an error, like
  a method. An accessor is not a field: it is not in the object layout, not
  printed, not in `JSON.stringify` (unlike JS), not part of the structural
  type of its class, and `metadataOf`, DI and the debugger's variable view do
  not see it (inspection never runs user code). A class with an accessor does
  **not** satisfy an `interface` or object type that declares that property
  (`class A does not implement I: ... is a getter or setter`): interface
  properties are read by slot, so a getter has no sound path there; use a field or
  a method. Interfaces and object types may spell a property `get x(): T`
  (readonly) and `set x(v: T)`; with both it is a plain mutable property.
  Decorators on accessors are refused, and accessors are not supported by
  `async`, generators or type parameters.
- **Initialization order.** In a constructor, calling through `this` a method
  that a subclass could override is an error, because the subclass's fields
  are not assigned yet. `final` and `private` methods, and any method of a
  `final` class, are allowed. (A field initializer cannot use `this` at all.)
- An `abstract` class cannot be instantiated, and a concrete subclass must
  implement every abstract method.
- **`instanceof C`** tests the class chain (`IS_TYPE`) and narrows the
  variable on its left: to `C`, or to the members of a class union that are
  `C` or extend it; the false branch removes them from a union. Like every
  narrowing it is dropped when the variable is assigned. `x as C` is a
  checked downcast (`CAST`, which traps on a wrong class) or a free upcast;
  anything else is an error.
- **Unions of classes** `A | B` come from an annotation or from an array
  literal or `?:` mixing instances. General unions are in §4.
- **Printing.** console.log prints `{ x: 1, y: 'a' }` and
  `Point { x: 1, y: 2 }`, nested, with `[Circular]` for a cycle. A template
  or `String(o)` calls `o.toString()` when the object's type declares
  `toString(): string`, and is an error otherwise.
- **Equality.** `===` on objects is identity (`EQ_REF`), between any two
  object types where one is assignable to the other.

## 9. Assignability

`S` is assignable to `D` when:

1. `S` and `D` are the same type; or
2. `D` is a union and `S` is assignable to some member; or
3. `S` is a class and `D` is the same class or a base class; or
4. `S` is a class or an object type and `D` is structural, and every member
   of `D` exists in `S` (public members only, for a class) where: a mutable
   property has an equivalent type and is not readonly in `S` (writes
   through either type must be valid for both); a readonly property's type
   is assignable; a method is a method or a function property of an
   equivalent type; an optional member `p?: T` is present with type
   `T | null` (an object type without `p` does not satisfy it, unlike TS,
   so that every view of one object agrees on its members). Recursive
   interfaces are checked coinductively; or
5. `S` is a literal type and `D` is its base (`"a"` → `string`); or
6. `S` is `never`.

Notably **not** assignable: `number` ↔ `i32`/`i64`/`bigint` in either
direction, anything to `null`, `null` to a non-nullable type, and arrays with
different element types (`T[]` is invariant, because it is mutable).

## 10. Errors and exhaustiveness

*Implemented in stage 10.*

A thrown value must be an `Error` or a subclass, not an arbitrary value, so a
`catch` block has a usable type without inspecting anything.

- **The hierarchy.** `Error`, `TypeError`, `RangeError`, `SyntaxError` and
  `ReferenceError` and `URIError`, each with a constructor `(message?: string)` and the
  fields `message`, `name` and `stack` (strings). They are written in TSX-VM
  itself, in `stdlib/error.tsv`, which the compiler adds to every program
  that uses `try`, `throw` or one of their names; redeclaring one is an
  error. A user class may `extend Error` (or a subclass), call
  `super(message)` and set `this.name`. `stack` is `""` until the error is
  first thrown, when the VM fills it with `Name: message` and the trace
  (JavaScript fills it at construction; filling at the throw makes the
  trace point at the `throw`, and a rethrow keeps it). `console.log` of an
  Error prints its stack, as Node does; nested in an array or object it
  prints `[Name: message]`. A template or `String(e)` gives `Name: message`
  through `toString()`.
- **`throw e`** needs `e` to be a non-null Error: `throw "x"` is
  `only an Error can be thrown, found string; use 'throw new Error("x")'`.
  `throw` ends its path, like `return`: code after it is unreachable, and a
  function every path of which throws may return `never`. A call to a
  `never` function also ends its path. So does a `while (true)`, `for (;;)`
  or `do ... while (true)` (literal `true` only) with no `break` of its own
  (a `break` inside a nested loop or `switch` does not count): the function
  need not return after it. Any other constant condition is not proved.
- **`try { } catch (e) { } finally { }`**, `try/finally` and `catch { }`
  without a binding behave as in JavaScript. `e` is an `Error`; the only
  annotation allowed is `catch (e: Error)`. Narrow it with `instanceof`.
  `finally` runs on normal exit, on a throw, and on a `return`, `break` or
  `continue` that leaves the try or the catch; a `return` or `throw` in
  `finally` replaces the pending outcome. Runtime errors (an index out of
  range, a stack overflow...) are caught like thrown ones; their classes are
  listed in spec/bytecode.md, "Runtime errors".
- **Narrowing across `try`.** The catch block may run after any point of the
  try, and finally after any point of the try or the catch, so each starts
  without the refinements of the variables those blocks assign, and of the
  mutable globals if they call user code. A try or catch exits for the
  enclosing flow only when every way out of it does (or the finally does).
- **Uncaught**, an Error stops the program with exit code 1, printing
  `Uncaught Name: message` and the stack; a trap keeps the
  `runtime error: ...` form (spec/bytecode.md).

Exception handlers live in a per-function table in the bytecode (start offset,
end offset, handler offset, caught type), so entering a `try` costs nothing
when nothing throws.

Checked statically:

- every path of a non-`void` function returns or throws;
- a `switch` a function relies on (it ends the function, or a `never`
  check follows it) covers every member of its finite type, or has a
  `default`; the error lists the missing members;
- no code is unreachable after `return`, `throw`, `break`, `continue` or a
  call to a `never` function;
- `break`/`continue` appear inside a loop (`break` also inside `switch`).

## 11. Deliberately absent

| Omitted | Why | Use instead |
|---------|-----|-------------|
| `any` | defeats the whole system | a union, a generic, or `never` |
| `unknown` | needs runtime type tests | a tagged union |
| `undefined` | two empty values is one too many | `null` |
| `==` / `!=` | coercion | `===` / `!==` |
| `typeof` as a value | types are static | `typeof x === "string"`, allowed only as a narrowing comparison (§4) |
| truthiness | `if (0)` is a bug magnet | an explicit comparison |
| prototypes, `with`, `eval` | no dynamic shapes, no dynamic code | classes, interfaces |
| dynamic `this` | source of most JS confusion | `this` as a typed parameter |
| overloading | complicates inference and dispatch | unions, distinct names |
| destructuring in `catch (...)` and in the initializer of a classic `for` | not supported yet, with dedicated diagnostics (destructuring elsewhere, §3c) | bind the error to a name and destructure it; declare the names before the loop |
| generic function types, generic virtual methods, variance annotations | not needed by monomorphization (§6) | a generic function or class, a concrete method |
| declaration merging | surprising at a distance | one declaration per name |
| mapped and conditional types | a type-level language of its own | concrete types |
| `yield` outside a generator, `yield` with no value, `yield` as a value of `undefined` | there is no `undefined` | `yield null`, a generator with `R = null` |
| decorators that replace or wrap what they decorate | the checker could no longer prove the types | native decorators that only attach metadata (§14) |

`as` exists only for narrowing a union to one of its members. It cannot
reinterpret an unrelated type, so there is no escape hatch to be audited.

## 12. Async, `Promise<T>` and timers

`Promise<T>` is a built-in generic type, invariant like an array, except that
`Promise<never>` (what `Promise.reject` returns) fits any `Promise<T>`. `T`
may be `void`, and may not be a promise: a promise never holds one.

An `async` function, arrow, function expression or method must declare its
return type as a `Promise<T>`; its body returns a `T`, or a `Promise<T>`,
which it adopts. `await e` has the type `T` of its operand's `Promise<T>`, and
is valid only in an async function and at the top level of the module (as in
an ES module). `await` of anything that is not a promise is an error.

| API | Type |
|-----|------|
| `p.then(f)` | `Promise<R>`; `f` takes the value and returns `R` or `Promise<R>` |
| `p.catch(f)` | `Promise<T \| R>` as in TS; `f` takes an `Error` and returns `R` or `Promise<R>`; a `void` `f` contributes `null` (`Promise<T \| null>`), so the result needs narrowing before use as a `T` |
| `p.finally(f)` | `Promise<T>` |
| `new Promise<T>((resolve, reject) => ...)` | `Promise<T>`; the type argument is required |
| `Promise.resolve(v)`, `Promise.reject(e)` | `Promise<T>`, `Promise<never>`; `Promise.reject<T>(e)` is a `Promise<T>` |
| `Promise.all([a, b])` | `Promise<[A, B]>` for a tuple or literal of different promises, `Promise<T[]>` for an array |
| `Promise.allSettled(...)` | the same, with `PromiseSettledResult<T>` elements |
| `Promise.race(...)`, `Promise.any(...)` | `Promise<T>`, or `Promise<A \| B>` for a tuple |
| `setTimeout(f, ms)`, `setInterval(f, ms)` | `Timeout`, a class; `clearTimeout(t)` and `clearInterval(t)` take `Timeout \| null` |

Limits: `then` takes one callback (use `catch` for the rejection); inputs of
the combinators must be promises, not plain values; a `void` element becomes
`null` in a tuple or settled result, and `Promise.all` of `Promise<void>[]` is
a `Promise<void>`; the rejection reason is always an `Error`.

Narrowing is **sound across `await`**: it suspends the fiber, so the
refinements of mutable globals and of variables some closure assigns are
dropped after it, exactly as after a call to user code. A `let` that nothing
else assigns keeps its refinement.

## 13. Modules and the standard library

### Modules

A program is an entry file and the files it imports, linked into one
bytecode image. Imports are static and resolved at compile time:

```ts
import { a, b as c } from "./x.tsv"      // named, renamed
import path from "tsv:path"              // a standard module's default is the namespace of its named exports
import d from "./x.tsv"                  // the default export
import type { T } from "./x.tsv"         // a type only
export const k = 1                       // function, class, interface, type, enum, const, let
export { a, b as c }                     // a list
export { a } from "./y.tsv"              // a re-export
export default function () {}            // also a class, an interface or an expression
```

- The path is relative and may omit the extension, like Node (decided 2026-12-17):
  `X` is tried as `X.tsv`, then `X.tsvl` (a compiled library with its `.d.tsv`),
  then `X/index.tsv` (or `index.tsvl`). `X.tsv` and `X.tsvl` both existing is an
  error naming both; an explicit extension is used as written; a missing file
  lists the candidates tried. The same holds for aliases and remote packages.
- There is no `import * as ns` and no `export * from`: both are compile errors with
  a hint (`tsv fix` rewrites them). A user module has a default import only if it
  declares `export default`. Every standard module's default import is the
  compile-time namespace of its named exports (`import fs from "tsv:fs"`;
  `fs.readFileSync(...)`, `fs.Stats` as a type), except modules that declare a real
  default (`process`, `cluster`: an object). It is not a value: `const x = fs` is an error.
- Standard modules are imported as `tsv:<name>` (`tsv:fs`, `tsv:fs/promises`,
  `tsv:path`, `tsv:process`, `tsv:crypto`, `tsv:di`, `tsv:test`, `tsv:tdbc`...),
  the canonical form; every future library uses `tsv:`. The bare name (`"fs"`)
  is the same module. `node:<name>` is accepted only for modules Node has (`fs`,
  `fs/promises`, `path`, `process`, `buffer`, `crypto`, `url`, `net`, `http`);
  `node:tdbc` is an error: `"node:tdbc" is not a Node module; import "tsv:tdbc"`.
  `tsv fix` (`spec/fix.md`) rewrites `node:` to `tsv:`.
- An import cycle is a compile error that prints the whole cycle:
  `import cycle: a.tsv -> b.tsv -> a.tsv`.
- `export internal function f()` (any declaration) can be imported only by
  files in the same directory (the package is the directory, spec/decisions.md).
  Re-exporting keeps the restriction.
- Each module has its own names: two modules may both declare `const x` or
  `class K`, and they are different bindings. An import brings in a binding
  that is read-only in the importer (`cannot assign to "a": it is imported...`).
- A module's top level runs once, before the top level of every module that
  imports it (post-order depth-first walk, the order of ES modules without
  cycles). Module-level variables are globals named `file.tsv:name`.
- `export default` of a value declares a constant called `default`.
- Diagnostics and stack frames name the file that holds the code
  (`lib.tsv:3`); the entry file is named by its base name and every other file
  by its path relative to the entry file's directory.

### Packages (stage 17)

**Resolution order** of an import specifier, in one resolver
(`compiler/module.go`, shared by build, run, disasm and fmt):
1. relative (`./`, `../`): extension optional (`.tsv`, then `.tsvl`, then `index.tsv`), or `.tsvl` for a compiled library (below);
2. a standard module (`tsv:fs`, `fs`, `node:fs`...);
3. an alias of the importing package's `tsv.config.json`;
4. a named dependency of the importing package's manifest (longest name prefix; rewritten to its module path);
5. a remote package `host/owner/repo[/path]`, from `vendor/` when it exists,
   else from the global cache.

**Named dependencies** (2026-12-20). An entry of `dependencies`, `devDependencies` or `peerDependencies` may be
`"owner/pkg": { "github.com/owner/pkg": "v1.0.0" }`; `import x from "owner/pkg[/sub]"` and the module path name the same
module (one copy, one init). Name rules and `tsv add` behavior: `spec/decisions.md`, "Named dependencies and package
defaults". A dependency package module without `export default` has the namespace default of its exports, as `tsv:`
modules do; a local file only has a default if it declares one.

**Compiled libraries** (stage 39b, `spec/bytecode.md` "Compiled libraries"). A path that ends in
`.tsvl` (relative, an alias target, a file of a vendored or cached package) names a library built
by `tsv build --lib`. The checker reads its declarations (`x.d.tsv`, embedded in it; the syntax is
this language's with `declare` and no bodies), and the compiler links its bytecode into the one
program. A directory import loads `index.tsv`, or `index.tsvl` when there is none. Importing the
`.d.tsv` itself is an error ("import the .tsvl"). A generic export is monomorphized from its IR
text; what a library may export is listed in `spec/decisions.md`, "Stage 39b".

**Registry packages** (`ghcr.io/owner/package`). `tsv publish` pushes a compiled library as an OCI
artifact and a module path on `ghcr.io` is downloaded from the registry instead of git into the same cache
(`<module>@vX.Y.Z`, tag `X.Y.Z`): `index.tsvl`, `index.d.tsv`, a `tsv.package.json` made from the config blob and
the manifest as sent (so the `tsv.sum` `h1:` hash pins it). Manifest keys `author`, `repository`, `main`;
rules and limits in `spec/decisions.md`, "tsv publish to OCI registries".

**tsv.config.json** (JSONC: `//`, `/* */` and trailing commas allowed) is the
first one found walking up from the entry file's directory. Keys:
`compilerOptions.baseUrl` and `compilerOptions.paths`; any other key is an
error with a "did you mean". Aliases follow TS `paths`: at most one `*`, targets
tried in order, an exact pattern beats a wildcard, then the longest prefix
wins; two wildcard patterns of equal prefix length that both match are an
ambiguity error. A target (and `baseUrl`) outside the directory of the config
is an error. The alias import must name a `.tsv` file (`@app/user.tsv`), or a
path ending in `/` or naming a directory, which loads its `index.tsv`
(`"@lib/"`); an exact alias maps to its target as written (`"@cfg"` ->
`src/config.tsv`). Nothing is rewritten in the output. Aliases apply to the
package whose config declares them; a remote package uses its own.

**tsv.package.json** (strict JSON, since `tsv add` and `prune` rewrite it):
`name`, `version` and `"tsv": { dependencies, envFiles, permissions, autoImport }`.
`permissions` is enforced since stage 26a (spec/permissions.md). `envFiles` are the
default of `--env-file` when the flag is absent. The directory of the nearest
manifest is the **package root**: `export internal` is visible to every file
under it (without a manifest, to the same directory, as before). A remote
module's root is its own tree.

**devDependencies and peerDependencies.** `"tsv"` also takes `devDependencies` (same shape as
`dependencies`), `peerDependencies` (module -> npm semver range) and `peerDependenciesMeta`
(module -> `{ "optional": bool }`; an optional entry missing from `peerDependencies` is an optional peer with range `*`, as in npm). Details and limits in
`spec/decisions.md` "devDependencies and peerDependencies". A module in both `dependencies` and
`devDependencies` is an error at its key; ranges are validated when the manifest loads.

**`tsv.autoImport`** (stage 35). `{ "include": [globs], "exclude": [globs] }`,
both lists of strings; unknown keys and wrong types are errors with
`file:line:col`. Patterns are relative to the manifest directory, with `/`; an
absolute path or a `..` that leaves that directory is an error. Without
`include` nothing is auto-imported. Matching is at compile time (no `fs`, no
`--allow-read`): `*` and `?` stay inside a path segment, `**` crosses
directories; only `.tsv` files match; `vendor/`, `node_modules/` and dot
directories are never entered; `*.test.tsv` is **not** excluded implicitly; a
pattern that matches nothing is not an error. **`exclude` always wins** over
`include`, and a pattern that names a directory (`src/legacy/**` or `src/legacy`)
excludes everything below it. `exclude` only affects the auto-import: an
explicit `import "./x.tsv"` of an excluded file keeps working. Every matched
file enters the program as if the entry began with `import "<file>"` for each,
sorted by path (bytewise, `/` separated), **before** the entry's own imports;
the entry is never duplicated; each module still runs once, post-order, cycles
are errors, `export internal` applies. Only the root project's `autoImport`
counts (a dependency's is ignored, like its permissions). `tsv debug` ignores
the manifest. `tsv dev` restarts when a matching file appears or disappears.

**Module paths.** `github.com`, `gitlab.com` and `codeberg.org`: exactly
`host/owner/repo`. Any other host: `host/owner/repo` with a dotted host is
accepted and cloned from `https://<module>.git`; the module is the longest
dependency of the manifest that prefixes the import path, so a deeper module
path is declared by listing it. Versions are exact semver tags or a commit
hash (7 to 40 hex digits) and live only in the manifest.

**Module hosts (Security P2).** The host (first segment) must be a domain name: the last label
starts with a letter, no label is `localhost`, and `net.ParseIP` rejects it; IP literals in any form
the resolver accepts are refused by `validModule`. The `import` permission gates every node of the
graph in `remoteSet.walk` before its manifest is read (so before any download), and `tsv add`/`prune`
take the policy from the manifest. `cmpVersion` follows semver.org precedence for pre-releases
(numeric identifiers numerically). `export internal` compares the real (symlink-resolved)
directory of the file. The git rewrite hook is the package variable `gitRewrite`, set only by tests.

**Cache and verification.** Trees are cloned over HTTPS with `git` into
`$TSV_CACHE`, else `$XDG_CACHE_HOME/tsv/pkg`, else `~/.cache/tsv/pkg`, as
`host/owner/repo@version`, without `.git` and read-only. `tsv.sum` (project
root, committed) has one line `module version h1:<hash>` per module@version of
the graph. The hash is Go's dirhash: SHA-256 of the sorted lines
`<hex sha256 of file>  module@version/<path>\n`, base64, prefixed `h1:`. A tree that ships signed
libraries (`.tsvl`, stage 39c) adds a fourth field `signer:<id>[,<id>...]`, the sorted key ids, so a
change of signer between versions shows in the `tsv.sum` diff; it is part of the compared value. Every
build recomputes it from the tree it reads (cache or vendor); a mismatch is a
hard error naming module, version, expected and actual. On the **first pin** of a module (no `tsv.sum` line, `tsv add`/`install`/`prune`) the tree is always downloaded
into a temporary directory and hashed there; the cache entry of that name, if any, is replaced by the
downloaded tree and never trusted. A module missing from
`tsv.sum` is an error suggesting `tsv add` or `tsv install`. A package missing
from the manifest is an error suggesting `tsv add <module>@<version>`.

**Minimal Version Selection.** The graph is the manifest's requirements plus,
recursively, each downloaded module's own `tsv.package.json` requirements.
For every module the selected version is the **highest** version any node
requires (never newer). Commit hashes cannot be ordered: if one is among
differing versions of a module, the project's manifest must name the module
(its entry wins), else it is a conflict error. The nodes of the whole graph,
not only the selected versions, are listed in `tsv.sum`.

**Boundaries.** A remote package may import only its own files (a `../` that
leaves its root is an error) and its own dependencies. Remote code is compiled
from source; no bytecode is fetched. `loader.allowImport` is the single hook
where the `import` permission (spec/permissions.md) gates each remote module.

Commands: `tsv add <module>[@<version>] ...` (no version: latest semver tag;
aliases `install`, `i`), `tsv install [--frozen]` (downloads the graph, writes
`tsv.sum`, leaves the manifest alone; `--frozen` fails if `tsv.sum` would
change), `tsv remove` (`rm`), `tsv update` (`up`), `tsv prune` (syncs the
manifest with the imports), `tsv vendor` (copies the graph into `./vendor`; when it exists the
resolver reads it instead of the cache, still verified), `tsv why
<module>` (shortest chain of requirements), `tsv list` (`ls`, `from to` lines).
The old `get`, `tidy` and `mod` print the new name and exit 2.

### Standard library

`Map<K, V>`, `Set<T>`, `JSON`, `Date` and `process` are globals, as in JS: a
file that mentions one links the module that declares it, and a declaration of
the same name in the file wins. `fs`, `fs/promises` and `path` are imported.

- `Map` and `Set` are classes written in TSX-VM. Keys use SameValueZero for
  primitives (NaN equals NaN, -0 equals 0) and identity for objects; entries
  keep insertion order. `get` returns `V | null`. `keys()`, `values()` and
  `entries()` return arrays (snapshots, not iterators), `for (const e of map)`
  walks `entries()` and `for (const v of set)` walks `values()`.
- `JSON.parse<T>(text)` validates the text against `T`, builds the value and
  throws `SyntaxError` for malformed JSON or `TypeError` with the path of the
  bad field: `$.items[2].id: expected number, found string`. `T` may be
  primitives, literals, unions, `T | null`, arrays, tuples, object types and
  interfaces; a class is built field by field without its constructor when
  every instance field is public and describable, else refused
  (`JSON.parse<P>: P.y is private: ...`; §14, `fromJson`). Extra fields are ignored; a missing non-optional field is
  `$.f: missing field`.
- `JSON.parse(text)` returns `JsonValue = null | boolean | number | string |
  JsonArray | JsonObject`. TSX-VM has no index signatures, so the two
  containers are classes (`JsonArray.items`, `JsonObject.get(key)`), the
  minimum that makes the recursive type expressible. `JSON.stringify(value,
  null, indent)` takes a number or a string indent; a replacer is not supported.
- `Date` has `new Date()`, `new Date(ms)`, `new Date("iso")` and
  `new Date(y, m, d, ...)`, `getTime`, `toISOString`, `toJSON`, the UTC and the
  local getters and setters, and `Date.now()`. An invalid date has time `NaN`
  and `toISOString` throws a `RangeError`. The clock is the VM's: tests inject one.
- `process.argv`, `cwd()`, `platform`, `exit(code)` need no permission;
  `process.env.get("NAME")` returns `string | null` and needs `--allow-env`.
  Index signatures do not exist, so `process.env.NAME` cannot be checked.
- `fs` functions are synchronous and block every fiber; `fs/promises` runs on
  a host goroutine and posts to the completion queue. A failed call throws an
  `FsError` whose `code` is Node's (`ENOENT: no such file or directory, open 'x'`).
- **Bytes (stage 16a).** `Uint8Array` is a class in `stdlib/modules/bytes.tsv`
  whose first field holds a host byte slice. `u[i]` and `u[i] = v` on a
  `Uint8Array` or a subclass compile to `CALL_NATIVE Bytes.get` and
  `Bytes.set` (no new opcode), so they read and write numbers 0-255 and a
  write wraps modulo 256. `Buffer` is a `final` subclass; `for...of` walks
  `values()`. Only `Uint8Array` exists, not the other typed arrays.
- **Encoding-dependent returns.** One name has one signature, so
  `readFileSync(path)` (a `Buffer`) and `readFileSync(path, enc)` (a `string`)
  are two library functions, the second called `readFileSync$text`; a library
  call that gives that many arguments is routed to the sibling. The same rule
  covers `readFile` and `digest()` / `digest(enc)` (methods named `digest$text`).
- **Optional parameters on library methods.** A standard-library method or
  static method may declare trailing `?` parameters; a call that omits them
  passes `null`.
- `crypto`, `URL`, `URLSearchParams`, `dotenv` and `logger` are library
  modules over natives (`Crypto.*`, `Url.*`, `Dotenv.*`, `Logger.kind`); see
  `docs/stdlib`. `process.env` gained `set`, `has`, `delete`, `required`, `keys`, `toObject`,
  `int` and `bool`, and `process.on("SIGTERM", fn)` registers a signal handler
  that runs in a fiber on the scheduler's turn.
- A denied permission throws `PermissionDenied`, naming the flag that grants
  it: `read access to "./s.txt" denied; run with --allow-read=./s.txt`.

## 14. Decorators (stage 18)

A decorator is an **ordinary typed function**, run **once**, where its class
is declared. It receives a *context* describing its target and may **only
attach metadata**. It never replaces or changes a class, a method or a field,
so the checker's proofs about them stay valid.

```typescript
import { MetadataKey, metadataOf, ClassDecorator, MethodDecorator } from "tsv:decorators"

const Route = new MetadataKey<string>("route")

function log(ctx: MethodDecorator): void { console.log(ctx.name) }
function controller(prefix: string): (ctx: ClassDecorator) => void {
  return (ctx: ClassDecorator): void => { ctx.metadata.set(Route, prefix) }
}

@controller("/users") class UserController { @log list(): void {} }
const prefix: string | null = metadataOf(UserController).get(Route)
```

### Where and what

| Target | Context | Fields |
|---|---|---|
| class | `ClassDecorator` | `kind: "class"`, `name`, `static: false`, `class`, `metadata` |
| method | `MethodDecorator` | `kind: "method"`, `name`, `static`, `class`, `metadata` |
| field | `FieldDecorator` | `kind: "field"`, `name`, `static`, `class`, `metadata` |
| parameter | `ParameterDecorator` | `kind: "parameter"`, `name`, `method`, `index`, `static`, `class`, `metadata` |

All fields are `readonly`. `class` is a `ClassHandle`, one per class, so it is
usable as a `Map` key; it exposes `id`, `name` and `parent()` and nothing that
reaches the class's instances, methods or fields. `metadata` writes to the
one target the decorator is placed on.

A decorator is `@name`, `@ns.name` or `@name(args)`. The expression must have
type `(Context) => void` for the context of its target; with arguments it is a
factory, called with them (checked as any call) and returning that function. A
factory used without a call, a decorator of the wrong target, one returning
anything but `void` (so `async` is out too), and one that is not in scope are
errors. Decorators are refused on constructors (decorate their parameters or
the class), functions, variables, interfaces, aliases and enums, on a
parameter of a plain function, and anywhere inside a generic class, whose
instances would each run them again (decorate a non-generic subclass).

### Records

A record may be decorated: `@d record R(@f a: string, @g @h b: number)`. The decorators before `record`
are class decorators. A decorator before a component is a **field decorator** (`FieldDecorator`, scope
`m/<component>`, read by `metadataOf(R).member("a")` and `memberNames`), exactly as if `a` were a decorated
field; this differs from a plain class, where `constructor(@d readonly x)` stays a parameter decorator. The
parser copies the decorator tokens in front of the generated constructor parameter and marks it
(`Param.RecordField`); the generated `copy(...)` parameters carry none. Run order: the components in header
order (before the declared methods), several on one component bottom-up, then the class decorators. A
generic record refuses decorators like any generic class. `.d.tsv` declarations keep them in the header.

### Order

As TC39. Where the class is declared, before the statements that follow it
and before its static field initializers: the static members and parameters,
then the instance ones, each in source order (a parameter right after its
method); then the class's own decorators. Several on one target run
bottom-up, the closest first. A decorator that throws stops the program
with `decorator @name on Class.member (file:line:col) threw ...` and the
trace of the module code that declared the class.

### Metadata

Metadata is **typed by key**: `new MetadataKey<T>(name)` holds one `T` per
target, so `ctx.metadata.set(key, v)` is checked against `T`, and
`metadataOf(C).get(key)` is `T | null`. `metadataOf` takes a class name (the
compiler turns it into its handle) or a `ClassHandle`. A `MetadataView`
reads one target:

| Reader | Returns |
|---|---|
| `metadataOf(C).get(key)` / `getAll(key)` | the class's value, or the closest superclass's; `getAll` lists each class's value, base first |
| `.member(name)` / `.staticMember(name)` | a view of a method or field |
| `.param(method, index)` / `.staticParam(...)` | a view of a parameter; the constructor is `"constructor"` |
| `.memberNames(key, isStatic)` | the members that set `key`, inherited ones first |
| `.constructorParams()` | `TypeRef[]` |
| `.fields()` | `FieldInfo[]`: the public instance fields, inherited first, then the class's own, in declaration order |

`FieldInfo` has `name`, `isReadonly` and `type` (a `TypeRef`; an optional
field is nullable). It carries names and types only, never a value, so it
cannot read or write an instance (soundness unchanged). It works inside a
decorator too: `metadataOf(ctx.class).fields()` in a field decorator sees the
whole class, because the table is static. Private and protected fields,
statics and generic classes are not listed.

Metadata is **inherited** for every target: a subclass sees what its
superclass set unless it sets the same key itself.

### `TypeRef`

The compiler records the static type of every constructor parameter, nothing
being erased, interfaces included: `name`, `kind` (`"class"`, `"interface"`,
`"primitive"`, `"array"`, `"function"`, `"union"` or `"null"`), `nullable`
(`T | null`), `args` (generic arguments; for a function its parameters then
its result; for a union its members) and `classRef` (a `ClassHandle`, for a
class, else `null`). `Map<string, Store[]> | null` is a nullable `class` named
`Map` whose arguments are `string` and an `array` of the `interface` `Store`.

`typeRefOf<T>(): TypeRef` (stage E1-core C4) is the descriptor of the static
type `T` itself, with the same encoding: a compile-time constant per
instantiation (an intrinsic of `tsv:decorators`, `typeRefParts<T>()`, lowered
to the flattened names and shape arrays), so inside a generic function `T` is
the instantiated type. `TypeRef.equals(other)` compares kind, name,
nullability, arguments in order and the class (`classRef.id`), and `toString()`
prints it, so a decorator factory such as `Transform<T>(f: (v: T) => T)` can
compare `typeRefOf<T>()` with the field's `TypeRef` from
`metadataOf(ctx.class).fields()` and throw at class declaration. It reads a
type, never a value, so it adds no access to what is decorated.

### Soundness

Nothing here reaches what is decorated. Contexts have `readonly` fields; the
class handle has no members that read or write instances; a `MetadataKey`'s
store is `private`; the only way to store is `ctx.metadata.set` on the
target's own scope. A decorator's return value is `void`, so there is no
replacement to apply. Private members are not exposed by any reader, and the
class table only holds names and types.

### `fromJson<C>` and `toJson<C>` (stage E1-core C3)

`tsv:decorators` also exports `fromJson<C>(value: JsonValue): C` and
`toJson<C>(obj: C): JsonValue`. They are **standard generics instantiated on
the static type `C` at the call site**, lowered like `JSON.parse<C>`
(`jsonSchemaOf<C>()` is a compile-time constant descriptor handed to
`Json.fromValue` / `Json.toValue`): the type comes from the program text, never
from a `ClassHandle`, a `TypeRef` or a decorator, so the soundness above is
unchanged. A handle still cannot build or read an instance.

- `fromJson` validates the `JsonValue` like `JSON.parse<C>` does a text (same
  `TypeError`, `$.items[2].id: expected number, found string`, first error only)
  and builds `C`.
- A **record** is built by its components. A **class** is built field by field
  **without running its constructor** (field initializers do not run either),
  so every instance field, inherited ones included, must be `public` and
  describable in JSON; otherwise the instantiation does not compile, at the
  call site, naming the field (`P.y is private: ...`). Library classes
  (`Date`, `Map`, `Set`, `Buffer`...), abstract classes, `bigint`, functions
  and recursive types are refused as in `JSON.parse<T>`.
- A key missing from the JSON for a nullable (`T | null`) or optional field of a
  class or record reads as `null`; a missing non-nullable field is
  `$.f: missing field`.
- `toJson` writes the public fields in declaration order (inherited first)
  and never a private or protected one, so `toJson<C>` also accepts a class
  whose private fields have any type (its schema is *partial*: it can write a
  value, never build one).
- `JSON.parse<C>` accepts the same classes (it shares the descriptor).
- The VM refuses a crafted descriptor whose `o` node does not name every field
  of its shape (a build would leave null slots) unless it is partial, and
  never builds from a partial one.

### Deliberate differences from TypeScript 5 decorators

TS lets a decorator return a replacement and gives it `context.addInitializer`
and `accessor` targets; here a decorator cannot replace, there are no
accessors, and the context has no initializer hook. `context.metadata` is a
typed `MetadataWriter`, not a bare object, and `Symbol.metadata` is
`metadataOf`. Parameter decorators exist (as in the legacy TS/Angular
decorators) because dependency injection needs them.

## 15. Types and expressiveness (stage 20)

Everything here lowers to constructs that already exist: no opcode, no
format field and no bytecode version changed (see `spec/bytecode.md`, "Stage
20"). Each form that departs from TypeScript is justified in its own entry.

### Result<T, E> and `?`

`Result<T, E>` is a library type (`stdlib/modules/result.tsv`), a plain
discriminated union: `{ ok: true, value: T } | { ok: false, error: E }`.
`Ok(v)` and `Err(e)` build the one member they name, so `Ok(1)` fits any
`Result<number, E>` and `Err("x")` any `Result<T, string>`. `unwrapOr(r,
fallback)` is the only helper; `Option` is `T | null`.

The postfix `expr?` (no space before the `?`, and no operand after it) unwraps
a `Result<T, E>` to a `T`, or returns `{ ok: false, error }` from the
enclosing function at once. It is checked as: the operand is a Result; the
function declares a `Result<_, E2>` return type (or `Promise<Result<_, E2>>`
when async); and `E` is assignable to `E2`. It is lowered to a block with a
hidden constant and an early `return`, so `finally` blocks run.

*Departure:* TypeScript has no `?` operator. It is Rust's, chosen by the
owner; `a ? b : c` is unaffected because the `?` of a conditional is followed
by an operand or spaced from its left side.

The parser decides by scanning ahead: a `?` that touches its operand is a
conditional when a matching `:` follows at the same nesting level (nested
`?:`, parentheses, brackets and braces respected, newlines ignored), and a
try otherwise, so `a?\n 1 : 2`, `a?+1:2`, `a?super.g():2` and `a?%:0` keep
their meaning. `r?.a` and `r?[0]` read as the optional chain, so a try before
a member access is written `(r?).a`.

### `match`

`match (x) { when pattern [if (guard)]: expr; default: expr }` is an
expression, written as in the TC39 pattern-matching proposal. Patterns: a
literal (`0`, `"a"`, `true`, `null`), a name (binds the value; `_` binds
nothing), `Enum.Member` and `Enum.Variant(p, ...)`, an object pattern `{ kind:
"circle", r }` (a property is a name, which binds it, or `name: pattern`),
`ClassName { p }` (the `instanceof` form), and an array/tuple pattern `[a, 1]`
(a tuple of that length, or an array holding exactly that many elements).
Patterns nest.

Each arm is checked in a scope of its own. A pattern is a chain of tests and
bindings: a literal test narrows the matched value like `===` does, so after
`{ kind: "circle", r }` the subject is the `Circle` member and `r` is its
property. The subject is evaluated once. The result type is the expected type
when every arm fits it, else the union of the arm types.

*Exhaustiveness* reuses the `switch` machinery: after the arms, what the
subject may still be is its type minus the members earlier arms fully cover
(an arm with a guard, or a nested literal or array test, covers nothing). If
anything is left and there is no `default`, it is an error listing it:
`match is not exhaustive: missing Shape.Rect, "b"`. `default` is optional when
everything is covered, and an arm after full coverage is an error.

*Departure:* `match` and `when` are contextual: `match` is a keyword only
when followed by `( ... ) {` and a `when`, `default` or `}`, so a function
called `match` keeps working. `default` has no `when`, as in the proposal.

### Enums with data

`enum Shape { Circle(r: number), Rect(w: number, h: number), Dot() }` declares
one object type per variant, `{ readonly $tag: "Shape.Circle"; r: number }`, and
`Shape` as the union of them. `Shape.Circle(1)` builds the object (`$tag` is
the discriminant), `Shape.Dot` (no fields) is also accepted, and `match`
narrows through `$tag`, so every guarantee of unions applies, including
printing with `console.log` (`{ $tag: 'Shape.Circle', r: 1 }`). The tag carries the enum name, so a `Db.Ok` is never taken by `when Http.Ok`
and `Http | Db` is not exhaustive after the `Http` arms alone. An enum is
either all plain members or all variants.

*Departure:* TypeScript enums carry no data. The syntax is Rust's/Swift's
variant list; it compiles to the discriminated union TS programmers write by
hand, so no runtime type exists beyond objects.

### Block and `if` expressions

`do { statements; value }` is the TC39 do-expression: the statements run in a
scope of their own and the last expression, with no `;` after it, is the
value. `if (c) { ... v } else { ... w }` in expression position is a
conditional whose arms are blocks; the `else` is required and `else if`
chains. Statement `if` is unchanged: `if` starts an expression only where an
expression is expected (an initializer, an argument, a `return`, an arm).
`break`, `continue` cannot cross a block expression, and its value cannot be
void.

*Departure:* TS has neither. `do { }` follows the TC39 proposal; `if` as an
expression follows Rust and Kotlin, with the `else` mandatory because the
language has no `undefined` to fill a missing branch.

### The pipe

`a |> f(%) |> g(%, 1)` is the Hack-style pipe (TC39 stage 2): `%` is the
value of the left side, and each step is an arbitrary expression using it
(`await %` works in an async function). It binds looser than `?:` and tighter
than assignment, left to right. Using `%` outside a pipe, or a step that
never uses it, is an error. `%` is also the remainder operator: it is the
topic only where an operand is expected.

### Default and named arguments

`function f(a: number, b: number = 1, c?: string)`. A default is a literal;
`c?: T` is `T | null` and defaults to null. Defaults work on functions,
methods and constructors; an arrow accepts the syntax (`x?: number` is
`number | null` inside it and a default is type-checked) but a call through a
value must pass every argument (see below), and a required parameter cannot
follow an optional one. Function types and object types take neither.

A call may name arguments after the positional ones: `f(1, c: "x")` or
`new Box(h: 5)`. The compiler reorders them against the declared parameters
and fills omitted optional ones, so the bytecode never sees a name. Unknown
names, a name given twice, a positional argument after a named one, and a
missing required argument are errors. Arguments are evaluated in source order, as in JS: when the order differs
from the parameters' they go through temporaries. Named arguments and
defaults are only supported when calling a declared function, method or
constructor, not a function value: an arrow bound to a `const` does not carry
its arity or defaults in its function type (function types take neither), so
`const k = (b: string = "z"): string => b; k()` is an error: call `k("z")`, or
declare it with `function` to use them.

*Departure:* TS has no named arguments; `f(x, { y: 2 })` passes an object
and stays that. `f(x, y: 2)` is not valid TS, so it cannot be mistaken for
anything else, and `name:` before an expression is unambiguous in an argument
list.

### Traits and `impl`

`trait Show { label(): string; banner(): string { return `[${this.label()}]` } }`
is an interface some of whose methods have bodies. A class implements it with
`implements Show`, or separately with `impl Show for Tag { label(): string {
... } }` (which may add methods and implements the trait). A class gets a
copy of each default it does not define, so the call is an ordinary
statically dispatched method; a value typed as the trait is an interface
value. A generic class cannot take defaults yet.

*Departure:* TS interfaces have no bodies. The keywords are Rust's, and
`impl Trait for Class` must be in the module of the class.

### Extension methods

`extension string { shout(): string { return this.toUpperCase() + "!" } }`
adds methods to any type, including `number[]`, with `this` the receiver. Each
method is the top-level function `ext$T$name(this, ...)`, and `x.shout()` is
rewritten to a call of it, so dispatch is static. An extension is exported
with `export extension` and applies only in the modules that import its
module (a side-effect import, `import "./shout.tsv"`, is enough). A real
method or property of the type always wins. An extension on `T[]` does not
apply to `readonly T[]`, since `this` is a writable `T[]` inside it and
would allow writes through a readonly view; use a function taking `readonly T[]`. A call resolves to the extension
of the receiver's type or of one of its base classes. Two imported extensions
providing the same method for the same type are an error naming both modules.

`extension<T> T[] { ... }` and `extension<T> Iterable<T> { ... }` (stage 42)
declare a **generic extension**: `extensionDecl = "extension" [ typeParamList ]
type "{" { methodDef } "}"`. Each method is rewritten to the generic function
`function ext$T[]$m<T>(this$: T[], ...)` and monomorphized like any generic
function; a call `xs.m(...)` finds the extension whose target matches the
receiver (`T` is bound from it) and infers the rest from the arguments. A
concrete extension (`extension number[]`) wins over a generic one. Limits: the
methods themselves cannot be generic, `Iterable<T>` is structural (a class or
object with an `iterator()` method; arrays are not `Iterable`, use `T[]`), and
a generic extension of two modules for the same target spelled differently
(`T[]` vs `U[]`) are two extensions.

### Inference from async arrows and from the context (stage 42)

- `f<R>(fn: (...) => Promise<R>)` infers `R` from an `async` arrow, as it does
  from a sync one. An arrow with no value is `Promise<void>` and binds
  `R = void`, which inference (not a written `<void>`) may do. Inside the
  standard library such an `R` can `return await f()` of a void value; user
  code cannot (`function "f<void>" returns void and cannot return a value`).
  `Connection.transaction<R>` and `taskGroup<R>` use it and return `Promise<R>`.
- A call to a generic function whose type parameter no argument mentions
  (`after(5)`, `none()`) takes it from the type its context expects: an
  annotated variable or a parameter, or, inside an array literal, the other
  elements (`select([ch.recv(), after(5)])`) or the expected element type
  (`select<number>([ch.recv(), after(5)])`). When nothing gives it, the error
  stays `cannot infer type argument "T" of "after"`.

*Departure:* TS has no extension methods (prototype patching is what the
language avoids). Static dispatch keeps typing sound.

### Operator overloading

A class may define `operator +(o: T): R`, and likewise `-`, `*`, `/`, `%`,
`<`, `<=`, `>`, `>=`; the comparisons must return `boolean`. `a + b` where
`a` is a class instance calls it. It is never allowed on primitives (they keep
their own operators), `===` and `!==` are always identity and cannot be
defined, and any other operator is a parse error.

*Departure:* TS has no operator overloading. The method-name form keeps it
visible in the class and type-checked as a method.

### Immutability (opt-in)

`readonly T[]`, `ReadonlyArray<T>`, `Readonly<T>` and `as const` create types
that cannot be written through; `let` and ordinary fields stay mutable as in
TS, so nothing existing breaks. A `readonly T[]` accepts reads, `map`,
`filter`, `slice` and `for...of`; `push`, `pop`, `shift`, `unshift`,
`reverse`, `fill`, `sort` and element assignment are errors, and it is not
assignable to `T[]` (a `T[]` is assignable to `readonly T[]`). `Readonly<T>`
makes the properties of an object type readonly, one level deep. `as const` on
an object literal gives readonly properties with literal types; on an array,
a `readonly` array. Nothing is frozen at runtime.

### Null safety audit

Closed in stage 20: the matched value is narrowed in `match` (`when null: 0;
default: x + 1` sees a non-null `x`), a default parameter never makes a
parameter nullable, and `x?: T` is `T | null`. Verified to be errors:
arithmetic, indexing, calls, `for...of`, `-x`, `<`, templates' `?:` conditions
and field reads on a nullable value. Not narrowed by design: fields
(`this.p`), since another call may change them.

## 17. Flow and concurrency (stage 21)

### `defer`

`defer expr` and `defer { block }` run when the enclosing **block** exits, last
in first out: on `return`, on a throw, on `break` and `continue`, and in an
async function after its last `await`. This is Go's `defer` and the TC39
explicit-resource-management idea (`using`) in the form that needs no
`Symbol.dispose` and no special object; it is not TypeScript syntax, which is
why it is justified here. It is a statement the parser rewrites: the statements
after `defer` in the same block become the body of a `try` whose `finally` is
the deferred code, so it uses the `finally` machinery as is (spec/bytecode.md,
`finally` handlers) and costs nothing when unused. Two differences from Go:
the scope is the block, not the function (so a `defer` in a loop body runs at
the end of each iteration), and the expression is evaluated when the block
exits, not when `defer` runs. `defer` is contextual: `const defer = 1` still
works.

### `using` and `await using` (stage 43)

`using x = e` and `await using x = e` (TC39 / TS 5.2) release a resource when the
block exits. Like `defer` they are rewritten by the parser (`parser_using.go`)
into `const x = e; let $err: Error | null = null; try { rest } catch ($e) {
$err = $e; throw $e } finally { if (x !== null) { try { x.dispose() } catch
($d) { if ($err !== null) { throw new SuppressedError($d, $err) } throw $d } } }`,
so LIFO order and every way out come from `finally`. No bytecode change.
The protocol has no Symbol: `dispose(): void` and `asyncDispose():
Promise<void>`, found structurally like `iterator()`; `Disposable` and
`AsyncDisposable` (interfaces) live in `tsv:flow`. The checker (`check_using.go`)
picks the method: `using` needs `dispose`; `await using` prefers `asyncDispose`
and falls back to `dispose`. A type that is never null drops the `!== null`
guard. `using` is contextual (`const using = 1` is valid) and only legal
directly in a block. If a dispose throws while the block throws, the error is a
`SuppressedError(error, suppressed)`, chained across disposers; after a normal
exit it propagates as is.

### Generators

`function* f(...): Generator<T, R, N>` (or `IterableIterator<T>`, which is
`Generator<T, null, null>`) and the class method `*name()` are sync
generators; `async function*` and `async *name()` return
`AsyncGenerator<T, R, N>` (or `AsyncIterableIterator<T>`). The return type is
mandatory and must be one of those. `yield e` needs a value (there is no
`undefined`), must fit `T`, and evaluates to what `next(v)` sent: an `N` or
`null`. `return e` must fit `R`; with `R = null` falling off the end, or a bare
`return`, returns `null`. `yield` is valid only directly in the generator's own
body, not in a nested function. `yield* it` is a **statement** that delegates
to an iterable (it is lowered to a `for...of` that yields each value; the
values `next(v)` sends are not forwarded and the inner return value is dropped).

The protocol is JavaScript's, with the result typed as a union discriminated by
`done`:

```typescript
type IteratorResult<T, R> = { done: false, value: T } | { done: true, value: R }
interface Iterator<T, R, N> { next(v: N | null): IteratorResult<T, R>; close(): void }
class Generator<T, R, N> { next(v?: N), return(v: R), throw(e: Error), close(), iterator() }
```

`r.value` is a `T` while `r.done` is false and an `R` after, so no `undefined`
is needed. `next()` can be called with no argument (a generator's `N`
defaults to `null`). `return(v)` ends the generator after running its pending
`finally` and `defer` blocks and gives `{ done: true, value: v }`; `throw(e)`
raises `e` at the pending `yield`. A finished generator stays finished.
Resuming one that is running is a `TypeError`.

### Iterables and `for...of`

The TS-closest way to say `[Symbol.iterator]` without symbols is a method
named **`iterator()`** that returns an `Iterator<T, null, null>`, recognized
structurally: any class or object type with such a method is an `Iterable<T>`
(`asyncIterator()` for `for await`). `for...of` accepts, in this order, a
`Map`/`Set`/`Headers`/`URLSearchParams`/byte array as before (see below), an
array or tuple, a `string` (one UTF-16 code unit at a time), and any iterable
or iterator (a `Generator` is its own iterator). Over an iterable it lowers to

```typescript
{ const $it = it.iterator(); try { while (true) { const $r = $it.next(null)
  if ($r.done) { break } const x = $r.value; body } } finally { $it.close() } }
```

so `break`, `return` and a throw in the body close the iterator, which for a
generator runs its `finally` and `defer`. `for await` is the same with
`asyncIterator()` and an `await` on `next` and `close`.

`Map` and `Set` have an `iterator()` method (a generator that skips entries
deleted meanwhile) and `for (const e of map)` yields `[K, V]` tuples, a set its
values. `keys()`, `values()` and `entries()` keep **returning arrays**
(snapshots): changing them to iterators would break every program that prints,
sorts or indexes them (`examples/inventory.tsv`, `examples/stdlib.tsv` and the
owner's `collections.tsv` do), and an `Array` already is iterable. `Body`
(http) and `Socket` (net) have `asyncIterator()`, so `for await (const chunk of
res.body)` works alongside `read()`.

### Cancellation, channels, structured concurrency

`AbortController`, `AbortSignal` (`aborted`, `reason`, `throwIfAborted()`,
`AbortSignal.abort/timeout/any`), `AbortError` and `TimeoutError` (a subclass),
`sleep(ms, signal?)`, `Channel<T>`, `select`, `after`, `taskGroup` and
`TaskGroup` are global names of the standard module `"flow"`, and the types of
generators are globals of `"iter"`; spec/concurrency.md sections 12 to 16
describe how they behave. Differences from the Web: `reason` is an `Error`
(never an arbitrary value), `addEventListener` is `onAbort(cb)` / `offAbort(id)`,
and a signal is aborted only by its own controller (a `TimeoutError` for
`timeout`).


## 18. Tagged templates

`` tag`a${x}b${y}c` `` is the ordinary call `tag(["a", "b", "c"], [x, y])`: the parser
lowers it, so there is no new node after parsing and no new opcode. `tag` is any member or call
expression (`` sql`..` ``, `` db.sql`..` ``). Typing is that of the call: the first parameter is
`string[]` (the cooked strings, `n + 1` of them) and the second an array `T[]` that every `${}` must
be assignable to; it is also the context type of each substitution. Without substitutions the
second argument is `[]`, so a tag may not omit it (a tag taking only the strings is a type error).
Evaluation order is the call's: the tag expression, then the substitutions left to right.

Decision: tagged templates pass the substitutions as one array (they predate rest parameters, §19). There is no `strings.raw` (no raw strings), and the `strings` array is allocated anew on
every evaluation (ECMAScript caches one per call site). Untagged templates are unchanged. ``tag?.`x` ``
is not supported.

## 19. `keyof`, indexed access types and rest parameters (stage 34a)

*Implemented in stage 34a; the base of the typed `EventEmitter<Events>` (stage 34b).*

### `keyof T`

`keyof T` is the union of the names of `T`'s members as string-literal types, for an interface, an
object type or a class (public fields and methods only; accessors, `private` and `protected` members
and statics are not keys). `keyof { a: number; m(): void }` is `"a" | "m"`. `T` must be one of
those: `keyof number`, `keyof (A | B)`, `keyof` of a nullable type or of a tuple is a compile error
(`'keyof' needs an interface, an object type or a class, found ...`). TS gives the common keys of a
union and the keys of an intersection; here a union is refused, and there are no intersections.
An empty interface has `keyof` equal to `never`.

On a type parameter, `keyof T` is resolved per instance, after monomorphization substitutes `T`
(§6), so no deferred type exists in the checker.

### `T[K]`

`T[K]` is the type of the member `K` names; `K` is a string literal, a union of them, or
`keyof T`. A union gives the union of the member types, and an optional member keeps its
`| null`. A key that is not a member is an error at the key: `"x" is not a property of E`. A key
that is not a string literal (`E[string]`, `E[number]`) is refused: there are no index signatures.
Methods are members: `E["m"]` is the method's function type. Like `keyof`, an indexed access
on a class is resolved once the class is laid out; in a signature written before that, `keyof C`
is still available (read from the declaration) and `C["x"]` is an error that says so.

### `K extends keyof T`

A type parameter bounded by `keyof T` is inferred from a string-literal argument and keeps the
literal: `on<K extends keyof E>(name: K, listener: E[K])` called as `on("data", fn)` binds
`K = "data"`. The other arguments are then checked against `E["data"]`, and an unannotated arrow
passed as `listener` gets its parameter types from it (`on("data", (s) => ...)`, `s: string`).
Two arguments bound to the same `K` make a union. A non-literal `string` argument is an error
(`type parameter "K" of ... must be a string literal that is a key of E (...); a value of type string
cannot be proved to be one`), and a literal that is not a key is the usual constraint error.
An explicit `on<"data">(...)` works too.

Each distinct `K` is a separate monomorphized instance (`on<"data">`, `on<"close">`), as for any
type argument (§6); there is no sharing for parameters used only in types. At runtime `name: K` is a
plain `string`, usable as a `Map` key.

### Rest parameters and `Parameters<F>`

- `function f(a: A, ...rest: T[])` collects the trailing arguments into an array `T[]`; it may get
  none. `...rest: [A, B]` takes exactly those arguments, checked for count and type (`function
  "f" expects 3 argument(s), found 2`; `argument 2 of "f" expects string, found number`).
- The rest parameter is the last one, is neither optional nor has a default, has an array or tuple
  type (after substitution: `...args: Parameters<E[K]>` works in a generic) and cannot be combined
  with optional parameters or named arguments. It is allowed on functions, methods (including
  generic ones), arrows, function expressions, constructors and function types
  (`(a: string, ...xs: number[]) => R`), not on a constructor parameter property.
- A function type with a rest parameter is a type of its own, printed `(...number[]) => R`: it is
  assignable only from (and to) a function type with the same rest, `(...xs: number[]) => R` and
  `(xs: number[]) => R` are different types, and a rest arrow, a rest function and a rest method
  all have it. Calling a value of that type packs the trailing arguments (`f(1, 2)`, `f(...xs)`),
  as for a declared function. Array-method callbacks cannot be rest functions.
- Constructors: `new C(a, b, c)` and `super(a, ...bs)` pack the rest; a subclass without a
  constructor takes the same rest (a tuple rest is passed element by element). A class resolved by
  the DI container (`@injectable`, `@singleton`, `@scoped`) cannot have a rest constructor
  parameter. `Parameters<F>` of a tuple-rest function splices the tuple; of an array rest it is an
  error (no variadic tuple).
- Spread in calls: `f(...xs)` and `f(a, ...xs, b)` into an **array** rest are accepted when `xs`
  can be spread in an array literal (§3); spread into a tuple rest, into fixed parameters or into
  a function with no rest is an error. The call site builds the rest as an array literal, which is
  what the existing array-spread lowering handles: no new opcode, the bytecode version is unchanged.
- `Parameters<F>` is the tuple of the parameter types of a function type `F` (`Parameters<(a:
  string, b: number) => void>` is `[string, number]`), the only utility type. `F` must be a function
  type, not nullable. A user type called `Parameters` shadows it.

## 20. `tsv:events` and the process exit events (stage 34b)

`tsv:events` (also `node:events`) is `stdlib/modules/events.tsv`: `EventEmitter<Events>` with the
Node methods, typed by the event map through `keyof`, `Events[K]`, a rest `emit` and
`Parameters<Events[K]>`; and `once(emitter, name): Promise<Parameters<Events[K]>>`. Listeners are
stored as `Typed<F>` entries and read back by event name with the library-only `cast<T>`; a stored
listener is called with the library-only `applyArgs(fn, args)` (expands to `fn(args[0], ...)` by the
tuple's arity) and `collectArgs<F>(fn)` builds the listener of `once`. See `spec/decisions.md`,
"Stage 34b". `process.on` is typed by `ProcessEvents` and accepts `exit` and `beforeExit` besides the
three signals (`spec/concurrency.md`: the handlers run outside the interpreter loop, from the end of
`Machine.Run`). No bytecode change.

## 21. `@OnEvent` (stage 34c)

`@OnEvent<E>("k", { once?, prepend? })` (`tsv:events`), only on a public instance method. The parser
accepts type arguments in a decorator. `compiler/check_events.go` checks that `E` is a named interface,
`"k"` one of its members of function type, and the method's parameters accept the listener's (fewer
is fine), then rewrites the decorator into `onEventBind<E, "k", C>(name, options, bridge)` where the
bridge `(self: C): E["k"] => (a, b) => { self.m(a, b) }` is built from the types. `onEventBind` keeps
a `Hook` per class and event map (identified by `typeIndex<E>()`, now valid for a named interface);
`EventEmitter.subscribe(obj)` attaches the hooks of the class chain. A class that declares
`@OnEvent` methods gets `diWire` in its provider registration (`diRegisterClass` gains a `wire`
argument). No bytecode change.

## 22. The `tsv:http` router and typed route parameters (stage 37)

`tsv:http` exports `http`, the default `App`; `http.create(options?)` makes another. `Router<P>` has
`get post put patch delete query head options all`, `use`, `onError`, `group` and `static`; `App` adds
`onRequest`, `onResponse`, `onNotFound`, `prefix`, `handle`, `listen` and `close`. The decisions and the
order of the lifecycle are in `spec/decisions.md` ("HTTP router"); the user guide is `docs/stdlib/http.mdx`.

**Typed params.** `P` is the literal of the group prefixes so far (`""` at the top). A route method is
`get<R extends $route, H extends Response | Promise<Response>>(route: R, handler: (ctx: Ctx<$params<$cat<P, R>>>) => H)`.
Three names exist only inside the standard library:

- `$route` as a bound: the argument must be a string literal, and the type parameter keeps it (as a
  `keyof` bound does). A non-literal is `a route must be a string literal so that its parameters can be typed`.
- `$cat<A, B>`: the literal `A` followed by `B`.
- `$params<R>`: the object type with one member per parameter of the pattern `R`, `string`, or
  `string | null` for `:name?`; `*name` is a `string`. A malformed pattern is `invalid route "...": ...`
  at the route argument (duplicate names, an optional parameter or a catch-all that is not last, an
  unclosed constraint).

`routeParams<R>(map)` (library only) is an object literal `{ name: paramReq(map, "name"), ... }` built
by the checker (`compiler/check_route.go`), so the values are never read through a type-unsafe path.
No bytecode change.

A bound of a type parameter is resolved in the module that declares it.

## 23. `tsv:regex`

`new Regex(source).test(text)`: an NFA simulation (Pike), anchored, per code point, linear in the text
times the size of the compiled program. The syntax is the subset documented in `docs/stdlib/http.mdx`;
anything else is a `SyntaxError` naming the feature.

## 24. Limits of the type checker (Security P2)

- **Nesting.** The parser refuses more than 1000 levels (`parser.nest`, `maxNesting`); the checker, codegen
  and formatter, which recurse over the AST, therefore never see a deeper tree. Left-nested operator
  chains are built by a loop and are not counted (a 100000-term `1 + 1 + ...` checks fine).
- **Type size.** `resolve` rejects a type whose tree size (arrays, promises, tuples, function types and
  unions written out, memoized in `typeSize`) passes 100000 nodes: `type is too large to expand`.
  Types are interned, so `type P<T> = [T, T]` applied n times is n nodes but 2^n leaves, and printing,
  naming or describing it is exponential.
- **`$any`.** `typeOpaque` is the library-internal type of natives. `checker.expr` rejects, in a module
  that is not the standard library, any expression whose type is or holds it (`hasOpaque`), so
  `expect(p).resolves.value()`, `Buffer.wrap(v)` and `adopt(v)` cannot launder a value into a native.
- **`keyof` parameters.** A library type parameter `K extends keyof T` takes a single literal key; a union
  is an error (`must be a single key of`), so `on<"a" | "b">` cannot pick `Events["a" | "b"]`.

## 25. Records (stage 46)

`record Name[<T>](field: Type, ...) [implements I, ...] [{ methods }]` is a final class the parser writes
(`compiler/parser_record.go`): tokens `record class Name ...` that `classDecl` parses like any class, so
the checker, codegen and the VM have no record-specific code. `ClassDecl.Record` marks it (a generic record
keeps the marker in its captured tokens, so every instance has it).

- **Members.** `constructor(readonly f: T, ...) {}` (the positional constructor, so named arguments and
  field order come from the ordinary rules); `equals(o: Name<T>): boolean`; `hashCode(): number`;
  `toString(): string` (`recText`, the console.log text); `copy(f: T = $this, ...): Name<T>`. A body method
  named `equals`, `hashCode` or `toString` replaces the generated one; a field in the body, a constructor
  or `copy` is an error. Fields named like a generated member are an error. `extends` is an error, and
  `class X extends R` says that a record is final.
- **`record` is contextual.** `atRecord` needs `record Ident (` or `record Ident <` on one line at the top
  level, so `record(...)` calls and a method `record` are untouched.
- **Value equality.** The generated code calls `$rsame<T>(a, b)` and `$rhash<T>(a)` with the field's type;
  `checker.eqCall` lowers them once `T` is known (`compiler/check_record.go`): a record by its own
  `equals`/`hashCode`; `R | null` and arrays through `recEqOpt`/`recArrEq`/`recHashOpt`/`recArrHash`
  (`stdlib/modules/record.tsv`, recursive through `$rsame`); `string`, `boolean`, `bigint` with `===`;
  anything else with the host's SameValueZero (`Hash.same`). The hash combines fields as
  `(h * 31 + field) % 2147483647` from 17, always non-negative.
- **Map and Set.** `collections.tsv` calls `$keyEq<K>` and `$keyHash<K>`: with `K` a record (or `R | null`)
  they are `equals`/`hashCode`; with any other `K` they are the same `Hash.same`/`Hash.code` natives as before
  (no extra call, arrays stay by identity).
- **`copy`.** The default `$this` (an identifier only the generated code writes) is not a literal: the
  call site fills each omitted parameter with `receiver.field` (`fillThis`), after named arguments are
  placed, so `copy(email: null)` can set a nullable field to null. A receiver that is not a name or a chain of
  fields is bound once by `do { const r = e; r.copy(...) }` (`copyCall`).
- **Arrays.** A header type `T[]` becomes `readonly T[]` (shallow immutability).
- **JSON and TDBC.** `schemaOfMode` describes a record as an object whose shape is the class: the VM builds
  the instance field by field (the constructor has no other effect). A record cannot be a database column.
- **Libraries.** `tsv build --lib` writes a record as `export declare record Name(...) { methods }`; a generic
  record falls under the generic class rule.
