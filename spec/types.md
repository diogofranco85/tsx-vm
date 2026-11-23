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
| `string`   | immutable UTF-8         | Indexing yields a one-character `string`. |
| `boolean`  | `true` / `false`        | The only type a condition accepts. |
| `null`     | the single empty value  | There is no `undefined`. |
| `void`     | absence of a value      | Only valid as a return type. |
| `never`    | the empty type          | Result of exhaustive narrowing; no value has it. |
| `T[]`      | heap array of `T`       | Also spelled `Array<T>`. |
| `[A, B]`   | tuple                   | Fixed length, positional types. |
| `A \| B`   | union                   | Tagged at runtime only where needed (§4). |
| `interface`| structural object type  | Fixed shape; no runtime property addition. |
| `class`    | nominal object type     | Identity by declaration, not by shape. |
| `enum`     | named constants         | Backed by `i32` or `string`. |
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

Conversions are explicit function calls, and the lossy ones say so:

| Call | Meaning |
|------|---------|
| `Number(x)` | `i32`/`i64`/`bigint` → `number`; may lose precision above 2^53 |
| `Math.trunc(x)` | `number` → `number`, integral |
| `i32(x)`, `i64(x)` | `number` → integer, **traps** if `x` is not integral or out of range |
| `BigInt(x)` | integer or integral `number` → `bigint` |
| `String(x)` | any printable type → `string` |
| `x.toString()` | same, as a method |

**Template strings are the one exception.** A `${x}` substitution accepts any
primitive (`string`, `number`, `i32`, `i64`, `boolean`, `null`; `bigint` once it
lands) and converts it with `TO_STR`, printing exactly as `console.log` does.
The conversion is visible in the syntax, so it cannot surprise anyone the way
`"n = " + 1` would. `void` is rejected; objects and arrays are rejected until
`toString` exists.

`i32(x)` traps instead of truncating silently: a silent truncation is the class
of bug this language exists to prevent.

## 3. `null`, and nothing else

*Implemented in stage 4:* `T | null` for every primitive `T`, `type` aliases,
narrowing by `=== null` / `!== null` (also through `!`, `&&`, `||` and early
exits), `??` and `??=`. General unions and literal types arrive with stage 9.
A narrowing is dropped when the variable is assigned, at the head of a loop
whose body assigns it, and, for mutable globals, at every call to a user
function, since the callee may assign it.

There is no `undefined`. A type is nullable only if it says so:

```ts
let a: string = null          // error: cannot assign null to string
let b: string | null = null   // ok
b.length                      // error: 'b' is possibly null
b?.length                     // ok: string | null  (null short-circuits)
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

## 4. Unions and narrowing

A union value carries a tag only when its members need distinguishing at
runtime. `string | null` needs one bit; `A | B` over two classes uses the
object's existing class pointer, so it costs nothing extra.

Narrowing is flow-sensitive and happens in these positions:

| Form | Narrows |
|------|---------|
| `x !== null`, `x === null` | removes or selects `null` |
| `x === "a"` where `x: "a" \| "b"` | literal types |
| `x instanceof C` | class types *[stage 9]* |
| `switch` on a literal union | each case, plus exhaustiveness |
| `if (...) return;` | the code after it |
| `d.kind === "circle"` | discriminated unions, by a literal-typed field |

A `switch` over a union that covers every member needs no `default`; the
checker proves exhaustiveness and gives the scrutinee type `never` afterwards.
A missing case is an error that lists what is missing, which is the whole point
of having `never`.

## 5. Inference

Inference is **local**: within one function body, never across function
boundaries.

```ts
const x = 5             // number   (not the literal type 5)
const s = "hi"          // string
const xs = [1, 2, 3]    // number[]
const t = [1, "a"]      // (number | string)[]  — a tuple needs an annotation
let n = null            // error: cannot infer a type from null alone
```

What is **always** annotated, by design:

- function parameters;
- function return types;
- class fields without an initializer.

Inferring return types requires analysing a whole function before checking its
callers, which breaks mutual recursion and makes error messages point at the
wrong place. Writing the return type is cheap and documents intent.

Literal types arise only from an explicit annotation (`const k: "a" = "a"`) or
from a union of literals, so a plain `const` stays widened and assignable.

## 6. Generics: monomorphization

Each distinct instantiation of a generic produces its own specialized code and
its own entry in the function table. `identity<number>` and `identity<string>`
are two functions in the bytecode.

**Why not erasure.** Erasure needs one uniform representation for `T`, so every
`T` becomes a boxed pointer. That would box every element of `Array<number>`
and force the VM to inspect types at runtime, contradicting the core premise of
a typed bytecode.

**What it costs.** Code size grows with the number of instantiations, and
separate compilation becomes impossible. The second cost is already paid:
`import`/`export` are resolved at compile time (stage 13), so the compiler
always sees the whole program.

**Rules.**

- Instantiation is driven by call sites and by type annotations; a generic that
  is never instantiated emits no code.
- Constraints (`<T extends Shape>`) are checked once against the constraint,
  then once per instantiation.
- Recursive instantiation (`f<T>` calling `f<T[]>`) is a compile error with the
  cycle printed, rather than an infinite expansion.
- Monomorphization keys on the *representation*, so instantiations that
  compile identically are shared.

## 7. Functions and closures

A function value is a pair of (code pointer, captured environment).

- Captured variables become **upvalues**: a `let` that is captured and mutated
  is boxed into a heap cell shared by every closure over it; a `const` or an
  unmutated `let` is copied by value.
- Arrow functions and `function` expressions differ only in syntax. There is no
  dynamic `this`: inside a method `this` is a typed, immutable parameter, so
  `self = this` and `.bind()` have no reason to exist.
- Overloading is not supported. Use a union parameter or distinct names.
- Parameter and return types are invariant; a function type is assignable only
  when the signatures match exactly. *(Contravariant parameters are sound and
  can be relaxed later; starting strict means relaxing never breaks a program.)*

## 8. Classes and interfaces

- `class` is **nominal**: two classes with identical fields are different
  types. `interface` is **structural**: anything with the right shape conforms.
- Single inheritance, multiple interface implementation.
- An object's shape is fixed at `new`. There is no property addition or
  deletion, which is what lets a field access compile to a constant offset
  (`GET_FIELD`) instead of a hash lookup.
- `private` and `protected` are enforced by the checker and have no runtime
  representation.
- `readonly` is enforced at every assignment site.
- Methods are dispatched through a vtable (`INVOKE_VIRTUAL`); a method on a
  `final`-shaped receiver is devirtualized to a direct `CALL`.
- An `abstract` class cannot be instantiated, and a concrete subclass must
  implement every abstract member.

## 9. Assignability

`S` is assignable to `D` when:

1. `S` and `D` are the same type; or
2. `D` is a union and `S` is assignable to some member; or
3. `S` is a class and `D` is a base class or an implemented interface; or
4. `S` is an object type whose members structurally satisfy interface `D`; or
5. `S` is a literal type and `D` is its base (`"a"` → `string`); or
6. `S` is `never`.

Notably **not** assignable: `number` ↔ `i32`/`i64`/`bigint` in either
direction, anything to `null`, `null` to a non-nullable type, and arrays with
different element types (`T[]` is invariant, because it is mutable).

## 10. Errors and exhaustiveness

A thrown value must be an `Error` or a subclass, not an arbitrary value, so a
`catch` block has a usable type without inspecting anything.

Exception handlers live in a per-function table in the bytecode (start offset,
end offset, handler offset, caught type), so entering a `try` costs nothing
when nothing throws.

Checked statically:

- every path of a non-`void` function returns;
- a `switch` over a union is exhaustive or has a `default`;
- no code is unreachable after `return`, `throw`, `break` or `continue`;
- `break`/`continue` appear inside a loop (`break` also inside `switch`).

## 11. Deliberately absent

| Omitted | Why | Use instead |
|---------|-----|-------------|
| `any` | defeats the whole system | a union, a generic, or `never` |
| `unknown` | needs runtime type tests | a tagged union |
| `undefined` | two empty values is one too many | `null` |
| `==` / `!=` | coercion | `===` / `!==` |
| `typeof` | types are erased by design | a discriminant field |
| truthiness | `if (0)` is a bug magnet | an explicit comparison |
| prototypes, `with`, `eval` | no dynamic shapes, no dynamic code | classes, interfaces |
| dynamic `this` | source of most JS confusion | `this` as a typed parameter |
| overloading | complicates inference and dispatch | unions, distinct names |
| declaration merging | surprising at a distance | one declaration per name |
| mapped and conditional types | a type-level language of its own | concrete types |
| decorators | needs runtime metadata | plain functions |

`as` exists only for narrowing a union to one of its members. It cannot
reinterpret an unrelated type, so there is no escape hatch to be audited.
