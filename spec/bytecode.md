# TSX-VM bytecode format (`.tsvc`)

Version 3. Little-endian. Signed integers are two's complement.

The compiler (Go) and the VM (Go) share only this format. Any other
implementation that reads this file can run TSX-VM programs, which is what
makes the language multi-platform at the bytecode level rather than at the
source level.

## Field types

| Name  | Size  | Description                            |
|-------|-------|----------------------------------------|
| `u8`  | 1     | unsigned integer                       |
| `u16` | 2     | unsigned integer                       |
| `u32` | 4     | unsigned integer                       |
| `i32` | 4     | signed integer                         |
| `i64` | 8     | signed integer                         |
| `f64` | 8     | IEEE-754 double                        |
| `str` | 4 + n | `u32` byte length, then UTF-8 bytes    |
| `vec` | 4 + … | `u32` count, then that many elements   |

## File layout

```
Header
ConstantPool
TypeTable          (classes and interfaces)
FunctionTable
NativeTable        (imported native signatures)
```

Sections are fixed in this order. A reader can skip a section it does not
understand only by length, so every table is length-prefixed.

### Header

| Field       | Type | Value                                      |
|-------------|------|--------------------------------------------|
| magic       | u32  | `0x5653_5400` (`"TSV\0"`)                  |
| version     | u16  | `3`                                        |
| flags       | u16  | bit 0: debug info present; others reserved |
| entryIndex  | u32  | function table index of the entry point    |
| globals     | vec  | `str` name of each module-level variable   |

The entry point is the synthesized function `<module>` holding the module's
top-level statements; the compiler always places it at index 0. There is no
required `main`: a `function main` is an ordinary function, called only if
the top-level code calls it.

Globals are the variables declared at the top level of the module (not inside
a block). `LOAD_GLOBAL` and `STORE_GLOBAL` address them by index into this
table. The names exist for diagnostics. Every global starts **uninitialized**:
reading one before its declaration has run (a function called earlier in the
module) traps with `cannot access "x" before its declaration runs`, which is
JavaScript's temporal dead zone. It cannot read as `null`, because a `number`
global holding null would break the typed bytecode.

### Constant pool

A `vec` of entries, each a `u8` tag plus a payload:

| tag | Kind     | Payload | Notes |
|-----|----------|---------|-------|
| `0` | number   | `f64`   | |
| `1` | i32      | `i32`   | |
| `2` | i64      | `i64`   | |
| `3` | string   | `str`   | |
| `4` | bigint   | `str`   | decimal text; the VM parses it once at load |

Constants are deduplicated by (tag, value). A float is keyed by its bit
pattern, so `-0.0` and `NaN` behave predictably.

### Type table

A `vec` of type descriptors. Index 0 is reserved for "no type".

| Field       | Type  | Description                                     |
|-------------|-------|-------------------------------------------------|
| kind        | u8    | `0` class, `1` interface                        |
| name        | str   | fully qualified name, used in traces            |
| superIndex  | u32   | base class, or `0`                              |
| interfaces  | vec   | `u32` indices of implemented interfaces         |
| fields      | vec   | field descriptors                               |
| methods     | vec   | method slots                                    |
| vtableSize  | u16   | total slots, including inherited                |

Field descriptor:

| Field  | Type | Description                                        |
|--------|------|----------------------------------------------------|
| name   | str  | for the disassembler and traces                    |
| slot   | u16  | offset within the object, assigned at compile time |
| repr   | u8   | `0` value (number/i32/i64/bool), `1` pointer       |

`repr` exists for the garbage collector: a mark phase must know which slots are
pointers without consulting any type information at runtime.

Method slot:

| Field    | Type | Description                                 |
|----------|------|---------------------------------------------|
| name     | str  | |
| slot     | u16  | vtable index; stable across subclasses      |
| funcIndex| u32  | function table index, or `0` when abstract  |

A subclass reuses its base's vtable indices and appends new ones, so
`INVOKE_VIRTUAL slot` is a single indexed load.

### Function table

A `vec` of functions:

| Field      | Type | Description                                            |
|------------|------|--------------------------------------------------------|
| name       | str  | as written in the source, with the instantiation suffix for generics |
| paramCount | u16  | parameters, including `this` for methods               |
| localCount | u16  | local slots, **including** the parameters              |
| maxStack   | u16  | maximum operand stack depth                            |
| upvalues   | vec  | upvalue descriptors (closures)                         |
| code       | vec  | `u8` instructions                                      |
| handlers   | vec  | exception handlers                                     |
| lines      | vec  | line table entries                                     |

Upvalue descriptor:

| Field     | Type | Description                                           |
|-----------|------|-------------------------------------------------------|
| fromLocal | u8   | `1` capture the enclosing frame's local, `0` its upvalue |
| index     | u16  | local slot or upvalue index in the enclosing function |

Exception handler:

| Field     | Type | Description                                  |
|-----------|------|----------------------------------------------|
| startPC   | u32  | first protected offset, inclusive            |
| endPC     | u32  | last protected offset, exclusive             |
| handlerPC | u32  | where to resume; the thrown value is pushed  |
| typeIndex | u32  | caught type, or `0` to catch everything      |

Handlers are ordered innermost first. A `finally` block is compiled as a
handler with `typeIndex = 0` that rethrows after running, so the interpreter
needs no separate concept for it.

Line table entry: `u32 offset`, `u32 line`. Sorted by increasing offset; the
line for a PC is the one from the last entry with `offset <= pc`.

### Native table

A `vec` of the natives this module calls:

| Field      | Type | Description                                     |
|------------|------|-------------------------------------------------|
| name       | str  | e.g. `string.split`, `fs.readFile`              |
| argCount   | u8   | fixed arity, including the receiver             |
| isAsync    | u8   | `1` if it returns a Promise and may suspend     |

`CALL_NATIVE` takes an index into this table, not a global ID, so bytecode
stays valid when the host's native registry grows. The VM resolves names to
host functions at load time and fails loudly on an unknown name, instead of
discovering it mid-execution. Signatures for the checker live in `stdlib/*.d.tsv`.

## Execution model

Stack-based, with frames on the VM's own heap. The interpreter loop is **not
recursive**: a call pushes a frame struct and continues the same loop, so
recursion depth is limited by the VM's configured frame limit rather than by
the host stack. This is what allows fibers (see `spec/concurrency.md`) to keep
one stack each without any host-level thread.

Each frame holds:

- `localCount` slots, parameters first in declaration order (`this` at slot 0
  for methods);
- an operand stack bounded by `maxStack`;
- its upvalue array;
- the return address.

Values are typed by construction: the checker proved the operand types, so no
instruction inspects a tag to decide what it means. Representations:

| Type | Runtime |
|------|---------|
| `number` | float64 |
| `i32` | int32 |
| `i64` | int64 |
| `bigint` | pointer to a heap bigint |
| `boolean` | bool |
| `string` | pointer to an immutable heap string |
| `null` | the null pointer |
| object, array, closure, Promise | pointer to a heap object |

## Opcodes

Immediates follow the opcode byte. `→` separates the stack before and after.

### Stack and constants (0x00–0x0F)

| Opcode       | Byte | Immediates | Stack           | Notes |
|--------------|------|------------|-----------------|-------|
| `HALT`       | 0x00 | —          | —               | stops the fiber |
| `POP`        | 0x01 | —          | `v` → —         | |
| `DUP`        | 0x02 | —          | `v` → `v v`     | |
| `SWAP`       | 0x03 | —          | `a b` → `b a`   | |
| `PUSH_CONST` | 0x04 | `u32` idx  | — → `v`         | |
| `PUSH_TRUE`  | 0x05 | —          | — → `true`      | |
| `PUSH_FALSE` | 0x06 | —          | — → `false`     | |
| `PUSH_NULL`  | 0x07 | —          | — → `null`      | |
| `PUSH_I32_0` | 0x08 | —          | — → `0`         | the commonest constant |
| `PUSH_I32_1` | 0x09 | —          | — → `1`         | |

### Locals and upvalues (0x10–0x1F)

| Opcode          | Byte | Immediates | Stack     |
|-----------------|------|------------|-----------|
| `LOAD_LOCAL`    | 0x10 | `u16` slot | — → `v`   |
| `STORE_LOCAL`   | 0x11 | `u16` slot | `v` → —   |
| `LOAD_UPVALUE`  | 0x12 | `u16` idx  | — → `v`   |
| `STORE_UPVALUE` | 0x13 | `u16` idx  | `v` → —   |
| `LOAD_GLOBAL`   | 0x14 | `u32` idx  | — → `v`   |
| `STORE_GLOBAL`  | 0x15 | `u32` idx  | `v` → —   |

### Arithmetic (0x20–0x4F)

Typed per operand type. Only the combinations the checker can produce exist.

| Group | `number` | `i32` | `i64` | `bigint` |
|-------|----------|-------|-------|----------|
| add   | `ADD_NUM` 0x20 | `ADD_I32` 0x28 | `ADD_I64` 0x30 | `ADD_BIG` 0x38 |
| sub   | `SUB_NUM` 0x21 | `SUB_I32` 0x29 | `SUB_I64` 0x31 | `SUB_BIG` 0x39 |
| mul   | `MUL_NUM` 0x22 | `MUL_I32` 0x2A | `MUL_I64` 0x32 | `MUL_BIG` 0x3A |
| div   | `DIV_NUM` 0x23 | `DIV_I32` 0x2B | `DIV_I64` 0x33 | `DIV_BIG` 0x3B |
| rem   | `REM_NUM` 0x24 | `REM_I32` 0x2C | `REM_I64` 0x34 | `REM_BIG` 0x3C |
| pow   | `POW_NUM` 0x25 | —              | —              | `POW_BIG` 0x3D |
| neg   | `NEG_NUM` 0x26 | `NEG_I32` 0x2D | `NEG_I64` 0x35 | `NEG_BIG` 0x3E |

- `number` follows IEEE-754: division by zero gives `±Inf` or `NaN`, never an
  error. `REM_NUM` is JavaScript's `%` (truncated, sign of the dividend).
- `i32`/`i64` wrap on overflow. Division or remainder by zero **traps**.
  `MIN / -1` wraps rather than trapping.
- `CONCAT_STR` 0x40 takes `a b` → `a++b`.

### Comparison (0x50–0x6F)

| Group | `number` | `i32` | `i64` | `bigint` | other |
|-------|----------|-------|-------|----------|-------|
| eq    | `EQ_NUM` 0x50 | `EQ_I32` 0x56 | `EQ_I64` 0x5C | `EQ_BIG` 0x62 | `EQ_BOOL` 0x66, `EQ_STR` 0x68, `EQ_REF` 0x6A, `EQ_NULL` 0x6C |
| ne    | `NE_NUM` 0x51 | `NE_I32` 0x57 | `NE_I64` 0x5D | `NE_BIG` 0x63 | `NE_BOOL` 0x67, `NE_STR` 0x69, `NE_REF` 0x6B, `NE_NULL` 0x6D |
| lt    | `LT_NUM` 0x52 | `LT_I32` 0x58 | `LT_I64` 0x5E | `LT_BIG` 0x64 | `LT_STR` 0x6E |
| le    | `LE_NUM` 0x53 | `LE_I32` 0x59 | `LE_I64` 0x5F | `LE_BIG` 0x65 | — |
| gt    | `GT_NUM` 0x54 | `GT_I32` 0x5A | `GT_I64` 0x60 | — | — |
| ge    | `GE_NUM` 0x55 | `GE_I32` 0x5B | `GE_I64` 0x61 | — | — |

`EQ_NULL` tests a nullable value against `null` in one instruction, since it is
the most frequent comparison in a language with no `undefined`. `bigint` has no
`GT_BIG`/`GE_BIG`: the compiler swaps the operands and uses `LT_BIG`/`LE_BIG`,
which costs nothing because both sides are already on the stack. String
ordering beyond `LT_STR` is synthesized the same way.

### Logic and bitwise (0x70–0x7F)

| Opcode     | Byte | Stack            | Notes |
|------------|------|------------------|-------|
| `NOT`      | 0x70 | `a` → `!a`       | boolean only |
| `BIT_AND`  | 0x71 | `a b` → `a&b`    | `i32`/`i64` |
| `BIT_OR`   | 0x72 | `a b` → `a\|b`   | |
| `BIT_XOR`  | 0x73 | `a b` → `a^b`    | |
| `BIT_NOT`  | 0x74 | `a` → `~a`       | |
| `SHL`      | 0x75 | `a b` → `a<<b`   | shift count masked to the width |
| `SHR`      | 0x76 | `a b` → `a>>b`   | arithmetic |
| `USHR`     | 0x77 | `a b` → `a>>>b`  | logical |

`&&` and `||` short-circuit through jumps; `??` uses `JUMP_IF_NOT_NULL`. None
of them has a dedicated opcode.

### Conversions (0x80–0x8F)

| Opcode        | Byte | From → To | Traps |
|---------------|------|-----------|-------|
| `NUM_TO_I32`  | 0x80 | number → i32 | non-integral or out of range |
| `NUM_TO_I64`  | 0x81 | number → i64 | non-integral or out of range |
| `I32_TO_NUM`  | 0x82 | i32 → number | never |
| `I64_TO_NUM`  | 0x83 | i64 → number | never (may lose precision) |
| `I32_TO_I64`  | 0x84 | i32 → i64 | never |
| `I64_TO_I32`  | 0x85 | i64 → i32 | out of range |
| `TO_BIG`      | 0x86 | integer → bigint | never |
| `BIG_TO_I64`  | 0x87 | bigint → i64 | out of range |
| `TO_STR`      | 0x88 | any primitive → string | never |

### Control flow (0x90–0x9F)

| Opcode              | Byte | Immediates   | Stack      | Notes |
|---------------------|------|--------------|------------|-------|
| `JUMP`              | 0x90 | `u32` target | —          | absolute offset in the function |
| `JUMP_IF_FALSE`     | 0x91 | `u32` target | `bool` → — | |
| `JUMP_IF_TRUE`      | 0x92 | `u32` target | `bool` → — | |
| `JUMP_IF_NULL`      | 0x93 | `u32` target | `v` → —    | for `?.` and `??` |
| `JUMP_IF_NOT_NULL`  | 0x94 | `u32` target | `v` → —    | |
| `SWITCH_I32`        | 0x95 | jump table   | `i32` → —  | dense `switch` |
| `SWITCH_STR`        | 0x96 | jump table   | `string` → —| string `switch` |

A jump table is `u32 count`, then `count` × (`i32`/`u32` key, `u32` target),
then a `u32` default target. Keys are sorted so the VM can binary search.

### Calls (0xA0–0xAF)

| Opcode            | Byte | Immediates              | Stack | Notes |
|-------------------|------|-------------------------|-------|-------|
| `CALL`            | 0xA0 | `u32` func, `u8` argc   | `arg1..argN` → `ret?` | static target |
| `CALL_CLOSURE`    | 0xA1 | `u8` argc               | `fn arg1..argN` → `ret?` | function value |
| `INVOKE_VIRTUAL`  | 0xA2 | `u16` slot, `u8` argc   | `recv arg1..argN` → `ret?` | vtable dispatch |
| `INVOKE_INTERFACE`| 0xA3 | `u32` type, `u16` slot, `u8` argc | same | interface dispatch |
| `CALL_NATIVE`     | 0xA4 | `u32` idx, `u8` argc    | `arg1..argN` → `ret?` | host function |
| `RET`             | 0xA5 | —                       | —     | void return |
| `RET_VAL`         | 0xA6 | —                       | `v` → — | value goes to the caller's stack |
| `MAKE_CLOSURE`    | 0xA7 | `u32` func              | — → `fn` | captures per the upvalue table |

Arguments are pushed left to right, so they are already in parameter slot order
when the callee's frame is built.

### Objects and fields (0xB0–0xBF)

| Opcode       | Byte | Immediates             | Stack | Notes |
|--------------|------|------------------------|-------|-------|
| `NEW`        | 0xB0 | `u32` type             | — → `obj` | fields zeroed/null |
| `GET_FIELD`  | 0xB1 | `u16` slot             | `obj` → `v` | constant offset |
| `SET_FIELD`  | 0xB2 | `u16` slot             | `obj v` → — | |
| `IS_TYPE`    | 0xB3 | `u32` type             | `obj` → `bool` | `instanceof` |
| `CAST`       | 0xB4 | `u32` type             | `obj` → `obj` | traps on failure |

There is no name-based property access: the shape is fixed at `new`, so every
access is a constant slot. This is the single most important consequence of
banning runtime property addition.

### Arrays (0xC0–0xCF)

| Opcode        | Byte | Immediates | Stack | Notes |
|---------------|------|------------|-------|-------|
| `NEW_ARRAY`   | 0xC0 | `u8` repr  | `len` → `arr` | `repr` selects the element width |
| `ARRAY_LIT`   | 0xC1 | `u8` repr, `u32` n | `e1..eN` → `arr` | |
| `ARRAY_GET`   | 0xC2 | —          | `arr idx` → `v` | **traps** when out of range |
| `ARRAY_SET`   | 0xC3 | —          | `arr idx v` → — | traps |
| `ARRAY_LEN`   | 0xC4 | —          | `arr` → `i32` | |
| `ARRAY_PUSH`  | 0xC5 | —          | `arr v` → — | grows by doubling |

An out-of-range read traps rather than yielding `undefined`, because
`undefined` does not exist. See `spec/types.md` §3.

### Exceptions (0xD0–0xDF)

| Opcode     | Byte | Immediates | Stack | Notes |
|------------|------|------------|-------|-------|
| `THROW`    | 0xD0 | —          | `err` → — | unwinds to the nearest matching handler |
| `RETHROW`  | 0xD1 | —          | `err` → — | used at the end of a `finally` |
| `END_TRY`  | 0xD2 | —          | —     | leaves a protected region normally |

Unwinding walks the frame stack, consulting each function's handler table. With
no handler anywhere, the fiber rejects: see `spec/concurrency.md`.

### Concurrency (0xE0–0xEF)

| Opcode          | Byte | Immediates | Stack | Notes |
|-----------------|------|------------|-------|-------|
| `AWAIT`         | 0xE0 | —          | `promise` → `v` | suspends this fiber only |
| `SPAWN`         | 0xE1 | `u8` argc  | `fn arg1..argN` → `promise` | starts a fiber |
| `PROMISE_NEW`   | 0xE2 | —          | — → `promise` | pending |
| `PROMISE_RESOLVE`| 0xE3 | —         | `promise v` → — | |
| `PROMISE_REJECT`| 0xE4 | —          | `promise err` → — | |
| `YIELD`         | 0xE5 | —          | —     | voluntary reschedule; used by long loops |

`AWAIT` is a single instruction, not a compiler-generated state machine: the
fiber's whole frame stack already lives on the heap, so suspending is recording
a resume point and handing control to the scheduler.

## Runtime errors

The VM raises a trap, carrying a stack trace built from function names and line
tables, on:

- integer division or remainder by zero;
- a failed conversion (`NUM_TO_I32` on a non-integral value, `CAST`);
- an array index out of range;
- a field or method access on `null`;
- frame limit exceeded (default 10000 frames per fiber);
- a deadlock, when every fiber is blocked with no pending timer or I/O;
- invalid bytecode rejected by the loader.

A trap becomes a rejection of the current fiber's Promise. An unhandled
rejection in the entry fiber terminates the program with a non-zero exit code
and prints the trace.

## Verification at load time

Before any code runs, the loader checks:

- the magic number and version;
- every opcode is known and its immediates fit in the code array;
- every constant, type, field slot, vtable slot, function and native index is
  in range;
- every jump target lands on an instruction boundary within the function;
- handler ranges are well formed and nested consistently;
- `paramCount <= localCount`.

This is why the interpreter loop performs no bounds checks of its own. Stack
depth and type consistency are **not** verified, because the compiler is the
only producer; a full verifier is listed in `spec/bytecode.md` as optional and
would be needed before running untrusted bytecode.

## Disassembler

Output is stable so tests can assert on it:

```
TSX-VM bytecode v3  entry=<module>  globals=1

constants:
  #0  number 10
  #1  string "fib("

types:
  @1  class Point  fields=[x:0 value, y:1 value]  vtable=2

function fib/1  locals=1 maxStack=3
  0000  line 2   LOAD_LOCAL    0          ; param n
  0003  line 2   PUSH_CONST    #0         ; number 2
  0008  line 2   LT_NUM
  0009  line 2   JUMP_IF_FALSE 0018
  0014  line 3   LOAD_LOCAL    0          ; param n
  0017  line 3   RET_VAL
```

## Changes from version 2

Version 3 adds the `globals` table to the header and implements `LOAD_GLOBAL`
and `STORE_GLOBAL`, so top-level statements and module-level variables work.
The VM rejects a v2 image: its header has no global table, so reading it as v3
would misparse every section after the header.

## Changes from version 1

Version 1 had `int`/`float` as separate primitive types with `ADD_INT` and
`ADD_FLOAT`. Version 2 replaces them with `number` (float64, matching
TypeScript) plus opt-in `i32`/`i64`, so `7 / 2` is `3.5`. The VM rejects a v1
image rather than attempting to interpret it: the numeric semantics differ, so a
silent reinterpretation would change results.
