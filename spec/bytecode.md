# TSX-VM bytecode format (`.tsvc`)

Version 13. Little-endian. Signed integers are two's complement.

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
TypeTable          (classes, interfaces and object shapes)
FunctionTable
NativeTable        (imported native signatures)
ClassMetaTable     (constructor parameter types, decorator sites and providers; versions 6 and 7)
TypeDeclarations   (descriptors and the declared types the verifier checks; version 11)
```

Sections are fixed in this order. A reader can skip a section it does not
understand only by length, so every table is length-prefixed.

### Header

| Field       | Type | Value                                      |
|-------------|------|--------------------------------------------|
| magic       | u32  | `0x5653_5400` (`"TSV\0"`)                  |
| version     | u16  | `11`                                       |
| flags       | u16  | bit 0: debug info present (line columns and the locals table, version 9); bit 1: library image (the code embedded in a `.tsvl`, stage 55a; refused as a program); others reserved |
| entryIndex  | u32  | function table index of the entry point    |
| globals     | vec  | `str` name of each module-level variable   |
| files       | vec  | `str` name of each source file; index 0 is "no file" (`""`) |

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
| `4` | bigint   | `str`   | decimal text: an optional `-` then digits; the VM parses it once at load and rejects anything else |

Constants are deduplicated by (tag, value). A float is keyed by its bit
pattern, so `-0.0` and `NaN` behave predictably.

### Type table

A `vec` of type descriptors. Index 0 is reserved for "no type".

| Field       | Type  | Description                                     |
|-------------|-------|-------------------------------------------------|
| kind        | u8    | `0` class, `1` interface, `2` object shape      |
| name        | str   | fully qualified name, used in traces            |
| superIndex  | u32   | base class, or `0`                              |
| interfaces  | vec   | `u32` indices of implemented interfaces         |
| fields      | vec   | field descriptors                               |
| methods     | vec   | method slots                                    |
| vtableSize  | u16   | total slots, including inherited                |
| file, line  | u32, u32 | debug images only: where a class is declared (file table index, line); lets the debugger tell two classes of one name apart |

Field descriptor:

| Field  | Type | Description                                        |
|--------|------|----------------------------------------------------|
| name   | str  | for the disassembler and traces                    |
| slot   | u16  | offset within the object, assigned at compile time |
| repr   | u8   | `0` value (number/i32/i64/bool), `1` pointer (arrays may also use `2`, see Arrays) |

`repr` exists for the garbage collector: a mark phase must know which slots are
pointers without consulting any type information at runtime.

Method slot:

| Field    | Type | Description                                 |
|----------|------|---------------------------------------------|
| name     | str  | |
| slot     | u16  | vtable index; stable across subclasses      |
| funcIndex| u32  | function table index, or `0` when abstract  |

A subclass reuses its base's vtable indices and appends new ones, so
`INVOKE_VIRTUAL slot` is a single indexed load. A class lists its whole
layout, inherited fields first, and its whole vtable; `funcIndex` names a
method function whose parameter 0 is the receiver, or is `0` for an
abstract slot.

The three kinds:

- A **class** is nominal. `NEW` creates its instances; `GET_FIELD`,
  `SET_FIELD`, `INVOKE_VIRTUAL`, `IS_TYPE` and `CAST` name it. `superIndex`
  and `interfaces` record `extends` and `implements` (for `IS_TYPE`, traces
  and the disassembler; the checker already proved conformance).
- An **object shape** is the layout of an object literal, one per distinct
  set of property names and types. `NEW` creates it (fields null) and
  `GET_FIELD`/`SET_FIELD` address it. Its methods list is empty.
- An **interface** is a structural **view**, never instantiated: its fields
  are the properties and its methods the method members of a structural
  type, each numbered from 0 in declaration order, with `funcIndex` 0. A
  structural type the program uses without a name (`{ x: number }` as an
  annotation) is an object shape and can serve as a view too.

#### Why views: values whose static type is structural

A value of an interface type may be any class instance or object literal
that has the members, in any field order, so the interface cannot fix a
slot. Converting the object to the interface's layout at the assignment
(a copy) would be unsound, because objects are mutable and aliased: a write
through one view must be seen through the other. Instead the VM resolves,
**at load time**, an *itable* for every pair of a concrete type (class or
object shape) and a view: for each view property the field slot that holds
it, for each view method the class method, or the field holding a closure
for a literal's function property, or "absent" when the shape lacks the
members. `GET_PROP view, k` is then two indexed loads (`shape.itabs[view]`,
`.props[k]`) and no name lookup, constant time like `GET_FIELD`. The
checker emits view opcodes only where the static type is structural; a
receiver whose static type is a class always uses the class's own slots.

*ponytail:* itables are computed eagerly, shapes x views entries; cache
them per call site on first use if type tables grow large.

### Function table

A `vec` of functions:

| Field      | Type | Description                                            |
|------------|------|--------------------------------------------------------|
| name       | str  | as written in the source, with the instantiation suffix for generics |
| flags      | u8   | bit 0: async function (calling it creates the `Promise` its frame settles); bit 1: generator body (`GEN_RESUME` splices its frame onto the caller's stack); others must be 0 |
| paramCount | u16  | parameters, including `this` for methods               |
| localCount | u16  | local slots, **including** the parameters              |
| maxStack   | u16  | maximum operand stack depth                            |
| upvalues   | vec  | upvalue descriptors (closures)                         |
| code       | vec  | `u8` instructions                                      |
| handlers   | vec  | exception handlers                                     |
| lines      | vec  | line table entries                                     |
| localNames | vec  | `str` name per local slot, in slot order (debug info)  |
| locals     | vec  | locals table, **only when header flag bit 0 is set** (version 9) |

Upvalue descriptor:

| Field     | Type | Description                                           |
|-----------|------|-------------------------------------------------------|
| fromLocal | u8   | `1` capture the enclosing frame's local, `0` its upvalue |
| index     | u16  | local slot or upvalue index in the enclosing function |
| cell      | u8   | `1` the captured slot holds a cell (shared, mutable variable), `0` a copied value |

`MAKE_CLOSURE` copies each captured slot into the new closure. A variable
that is captured and assigned lives in a **cell**: its slot holds a pointer
to a heap box, so copying the slot shares the variable. Every other capture
copies the value itself. The interpreter does not read `cell`; it is there for
the disassembler and the stage-11 collector, which must know what a slot
holds without type information. The entry function has no upvalues, and a
function with upvalues is only reached through `MAKE_CLOSURE` and
`CALL_CLOSURE`: the loader rejects a `CALL` to it.

Exception handler:

| Field     | Type | Description                                  |
|-----------|------|----------------------------------------------|
| startPC   | u32  | first protected offset, inclusive            |
| endPC     | u32  | last protected offset, exclusive             |
| handlerPC | u32  | where to resume; the thrown value is pushed  |
| typeIndex | u32  | caught type, or `0` to catch everything      |
| finally   | u8   | `1` for the handler of a `finally` or `defer` block (version 8) |

Handlers are ordered innermost first: the VM takes the first entry whose
range holds the faulting instruction. A `typeIndex` of `0` catches every
value; a non-zero one names a class and matches an instance of it or of a
subclass (`IS_TYPE` semantics). JavaScript has no typed catch, so the
compiler always writes `0` and narrows with `instanceof` inside the catch
block; the field stays for other producers. A `finally` block is compiled
as a `typeIndex = 0` handler that rethrows after running (see
"Exceptions"), so the interpreter needs no separate concept for it.

Line table entry: `u32 offset`, `u32 line`, `u32 file`, and, **only when
header flag bit 0 is set** (version 9), `u32 col` (1-based, `0` unknown). Sorted by increasing
offset; the line and the file for a PC are the ones from the last entry with
`offset <= pc`. `file` indexes the header's `files` vec and must be in range;
`0` means no file (code of the embedded preludes), and the frame then prints
`line n` instead of `file:n`.

`localNames` names the local slots, parameters first, for the disassembler
and debuggers. It may be empty (no debug info) or shorter than `localCount`;
the loader rejects it when longer.

Locals table entry (version 9, debug images only): `str name`, `str type`
(the static type as written in the language, `number`, `Point`, `string | null`),
`u16 slot`, `u32 start`, `u32 end`. The variable lives in `slot` for the offsets
`start <= pc < end`; the loader checks `slot < localCount`, `start <= end <=
len(code)` and that the rows are ordered by `start`. Two variables of
different blocks may share a slot only if their ranges are disjoint; the
compiler does not reuse slots today, so each slot has one row. A parameter
starts at 0. A `--release` image has flag bit 0 clear, no columns and no
locals table: stack traces only need offset, line and file, and an image
without the debug sections runs identically.

### Native table

A `vec` of the natives this module calls:

| Field      | Type | Description                                     |
|------------|------|-------------------------------------------------|
| name       | str  | e.g. `String.split`, `fs.readFile`              |
| argCount   | u8   | arity of this call site, including the receiver |
| isAsync    | u8   | `1` if it returns a Promise and may suspend     |

`CALL_NATIVE` takes an index into this table, not a global ID, so bytecode
stays valid when the host's native registry grows. The VM resolves names to
host functions at load time and fails loudly on an unknown name, instead of
discovering it mid-execution. Signatures for the checker live in `stdlib/*.d.tsv`,
and `stdlib/README.md` lists every native this VM provides.

Natives are **receiver-first**: for a method, argument 0 is the receiver
(`s.slice(1)` is `String.slice(s, 1)`). An omitted optional trailing parameter
is simply a shorter argument list. A void native pushes nothing; any other
native pushes exactly one value, which may be `null`. A native error is a trap
whose message starts with the native's name (`String.repeat: invalid count
value: -1`).

### Stage 16a: no format change

Stage 16a (bytes, `crypto`, `URL`, the logger, `.env`, signals) adds natives
and no opcode, no field and no version: an image still carries bytecode
version 5. What the VM gained is a new heap value, `*Bytes` (a byte slice,
accounted by `sizeOf` as 32 bytes plus its length, a leaf for the collector),
and two more roots: the registered signal handlers and the handlers a delivered
signal has queued. `u[i]` on a `Uint8Array` is `CALL_NATIVE Bytes.get/Bytes.set`
rather than `ARRAY_GET`/`ARRAY_SET`, because the storage is not an `Array`.
`Machine.Signal` queues a completion, so a handler runs on the scheduler's
turn like any other host result.

### Stage 16b: no format change

Stage 16b (`net`, `fetch`, `serve`, `--allow-net`) adds natives (`Net.*`,
`Http.*`) and no opcode, no field and no version: an image still carries
bytecode version 5. The VM keeps a table of open handles (sockets, listeners,
servers, response bodies) addressed by number; the program's own object for a
handle (`Socket`, `Listener`, `Server`) is a GC root while the handle is open
and garbage once it is closed. `Http.*` natives that wait on the network are
async natives and complete through the completion queue. Two Error classes
join the prelude: `NetError` (with `code`) and `FetchError extends TypeError`
(with `cause`).

### Stage 20: no format change

Stage 20 (`match`, `Result` and `?`, enums with data, block and `if`
expressions, the pipe, default and named arguments, traits, extension
methods, operator overloading, `readonly`) adds no opcode, no field and no
version: an image still carries bytecode version 7. Every form is lowered by
the compiler to what already exists: a `match` is a chain of `JUMP_IF_FALSE`
tests over hidden locals, a block expression is its statements followed by
its value, a pipe and a `?` are block expressions (`?` ends in a `RET_VAL`
when the error is returned), an enum variant is an object whose `$tag` field is
the discriminant, an extension method is a `CALL` of a top-level function with
the receiver first, an operator is a method call, and a default or named
argument is a positional argument the compiler wrote. `readonly` exists only
in the checker.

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

The `localCount` slots and the operand stack are one contiguous window of the
fiber's operand stack: parameters are already in slot order when `CALL` runs,
so a call allocates nothing; `maxStack` is what the VM reserves above the
locals.

Values are typed by construction: the checker proved the operand types, so no
instruction inspects a tag to decide what it means. Representations:

| Type | Runtime |
|------|---------|
| `number` | float64 |
| `i32` | int32 |
| `i64` | int64 |
| `bigint` | pointer to an immutable arbitrary-precision integer; every operation allocates a new one |
| `boolean` | bool |
| `string` | pointer to an immutable UTF-8 string |
| `null` | the null pointer |
| `T[]` | pointer to a mutable array object (reference semantics) |
| object, closure, Promise | pointer to a heap object |
| literal type, enum | its base: a `"a"` is a string, `E.A` a number or string |
| union `A \| B` | the member's own representation, untagged |

**Unions carry no tag.** Every value already has a distinguishable runtime
representation (float64, string, bool, bigint, null, array, closure,
object with its shape), so a union value is simply whichever member it
holds. The checker proved the set of possibilities; the two instructions
that look at a value's kind, `TYPEOF_IS` and `IS_TYPE`, only choose among
them. This is why a union may not mix `number` with `i32` or `i64`: typeof
calls all three "number", and nothing could tell them apart. A literal
union or an enum is its base type, so `"a" | "b"` uses the string opcodes
and `Dir` the number ones. (An array or field slot of a union
mixing values and pointers is marked `ptr`; the collector checks every slot's
dynamic type, so a value stored in a `ptr` slot, or a pointer in a `value`
slot, is handled.)

## Memory

The VM owns a heap (`vm/heap.go`). Arrays, objects, closures, cells and
bigints are registered in it when allocated; strings are immutable host
values outside the registry (no identity). A value is 16 bytes; scalars carry
their payload inline and never allocate. An array whose literal carried repr
`2` stores its elements as unboxed float64 (8 bytes each, no pointers); every
other array stores 16-byte values. Collection is **stop-the-world mark and
sweep**, marked with an explicit worklist (never host recursion). Roots: the
operand stack, every frame's locals and upvalues, the globals, the cache of plain
closures, and, through the Errors they annotate, the traps of caught
exceptions. A collection can only start right after an instruction pushed its
result, so no value is ever held only by the host. Unreachable values are
dropped from the registry and cleared.

Allocation is accounted in deterministic approximate bytes (not Go's real
footprint). A collection runs when the volume allocated since the last one
reaches `max(1 MiB, live size)`. With a memory limit
(`tsv run --max-memory <bytes>`), exceeding it first collects; if the live
heap still does not fit, the allocating instruction traps
`RangeError: out of memory`, catchable like any trap. `--gc-stats` prints
`collections`, `freed`, `live`, `peak` and `allocated` to stderr at exit.

Strings are accounted too (one byte per UTF-8 byte, counted when `CONCAT_STR`,
`repeat`, `padStart` or `padEnd` produce them) and count against the limit
until the next collection; a native that grows its array receiver in place
(`unshift`) is accounted by the growth. Large requests (`NEW_ARRAY`, concat,
`repeat`, `pad*`) are refused before allocating. `push`, `unshift` and small
results are checked after the fact: when one traps, the mutation is already
committed and the heap stays over the limit, so a later allocation traps again
(even in the `catch`) until the program drops enough data. A local slot keeps
its last value alive until reused or the frame returns, even after its block
scope ended.

Stage 11 changed no opcode and no file format (the version was then 3).

String length and indices count **UTF-16 code units**, as in JavaScript,
although strings are stored as UTF-8: `"😀".length` is 2. An ASCII string
indexes in O(1); others may take O(n).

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
| `NEW_CELL`      | 0x16 | `u16` slot | — → —     |
| `LOAD_CELL`     | 0x17 | —          | `cell` → `v` |
| `STORE_CELL`    | 0x18 | —          | `v cell` → — |

`LOAD_UPVALUE`/`STORE_UPVALUE` read and write the current closure's own
upvalue slots. `NEW_CELL` puts a fresh, uninitialized cell in a local slot;
the compiler emits it when a cell variable's scope starts (for a parameter,
after loading the argument, which it then stores into the cell), and again at
the end of every iteration of a `for (let ...)` loop, copying the current
value, so each iteration's closures see their own binding as in JavaScript.
A cell variable is read with `LOAD_LOCAL slot LOAD_CELL` (or
`LOAD_UPVALUE idx LOAD_CELL`) and written with the value first, then the
cell, then `STORE_CELL`. `LOAD_CELL` on a cell never written traps
`cannot access "x" before its declaration runs`, which is reachable when a
hoisted function runs before the `let` it reads.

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
- `bigint` is exact. `DIV_BIG` truncates toward zero and `REM_BIG` takes the
  sign of the dividend, as in JavaScript. Division or remainder by zero traps
  `bigint division by zero`; `POW_BIG` with a negative exponent traps
  `bigint exponent must be non-negative`.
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

All comparisons take `a b` → `bool`. `LT_STR` orders by **UTF-16 code units**,
like JavaScript, which differs from UTF-8 byte order where a character above
U+FFFF meets one from U+E000 to U+FFFF. `EQ_REF`/`NE_REF` compare pointer
identity (arrays and objects); `null` equals `null`.

### Logic and bitwise (0x70–0x7F)

The bitwise opcodes serve `number`, `bigint`, `i32` and `i64` (version 12;
they were reserved for the integers before). Both operands have the same
type and so has the result. `number`: ToInt32 operands, count masked to 5
bits, `USHR` gives an unsigned value, result float64. `bigint`: arbitrary
precision, two's complement, a negative count flips the direction, a too
large left shift traps `RangeError`, `USHR` is a verification error (a
`TypeError` if run unverified). The verifier rejects mixed operand types.

| Opcode     | Byte | Stack            | Notes |
|------------|------|------------------|-------|
| `NOT`      | 0x70 | `a` → `!a`       | boolean only |
| `BIT_AND`  | 0x71 | `a b` → `a&b`    | `i32`/`i64`/`number`/`bigint` |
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
| `TO_BIG`      | 0x86 | number, i32 or i64 → bigint | a non-integral or non-finite number: `cannot convert 1.5 to bigint: it is not an integer` |
| `BIG_TO_I64`  | 0x87 | bigint → i64 | out of range: `cannot convert 9223372036854775808n to i64: out of range` |
| `TO_STR`      | 0x88 | any primitive or `null` → string | never |

`TO_STR` is JavaScript's `String(x)`: `-0` gives `"0"`, a bigint gives its
digits without `n`, `null` gives `"null"`. `TO_BIG` is the one opcode that
inspects its operand's runtime representation, because `BigInt(x)` accepts
all three numeric types through one instruction.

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

A jump table is `u32 count`, then `count` × (key, `u32` target), then a
`u32` default target. For `SWITCH_I32` a key is an `i32` value; for
`SWITCH_STR` it is a `u32` constant pool index naming a string. The VM
binary searches the keys and jumps to the matching target, or to the
default when none matches; the scrutinee is popped either way. The loader
requires the keys **strictly increasing** (no duplicates): by signed value
for `SWITCH_I32`, by the string's UTF-16 code units (the `LT_STR` order)
for `SWITCH_STR`, whose keys must also be string constants. Every target,
the default included, must be an instruction boundary.

The compiler emits `SWITCH_STR` for a switch whose cases are all string
constants, and `NUM_TO_I32 SWITCH_I32` for one whose scrutinee is a
finite set of integers in `i32` range (a numeric enum, or a union like
`0 | 1 | 2`), so the conversion cannot trap. Any other switch is a chain:
the scrutinee goes to a scratch local, and each case in order is
`LOAD_LOCAL`, the case, the typed `EQ_*`, `JUMP_IF_TRUE`. Clause bodies
follow in source order, so a clause without `break` falls into the next,
as in JavaScript.

### Calls (0xA0–0xAF)

| Opcode            | Byte | Immediates              | Stack | Notes |
|-------------------|------|-------------------------|-------|-------|
| `CALL`            | 0xA0 | `u32` func, `u8` argc   | `arg1..argN` → `ret?` | static target |
| `CALL_CLOSURE`    | 0xA1 | `u8` argc               | `fn arg1..argN` → `ret?` | function value |
| `INVOKE_VIRTUAL`  | 0xA2 | `u32` class, `u16` slot, `u8` argc | `recv arg1..argN` → `ret?` | vtable dispatch |
| `INVOKE_INTERFACE`| 0xA3 | `u32` view, `u16` slot, `u8` argc | same | itable dispatch |
| `CALL_NATIVE`     | 0xA4 | `u32` idx, `u8` argc    | `arg1..argN` → `ret?` | host function |
| `RET`             | 0xA5 | —                       | —     | void return |
| `RET_VAL`         | 0xA6 | —                       | `v` → — | value goes to the caller's stack |
| `MAKE_CLOSURE`    | 0xA7 | `u32` func              | — → `fn` | captures per the upvalue table |

Arguments are pushed left to right, so they are already in parameter slot order
when the callee's frame is built.

A function value is a closure: a function index plus its captured upvalues.
`MAKE_CLOSURE` of a function with no upvalues returns the same closure every
time, so a top-level function named twice as a value is `===` to itself.
`CALL_CLOSURE argc` takes the closure from under its arguments, checks that
the target takes `argc` parameters (a mismatch traps; the compiler never
emits one), and runs it with the closure's upvalues. Function values compare
by identity with `EQ_REF`. The loader checks that every upvalue of a
`MAKE_CLOSURE` target names a local slot or an upvalue the enclosing function
has.

`INVOKE_VIRTUAL class, slot, argc` calls the receiver's own vtable entry
`slot` with `recv` as argument 0; `argc` counts the arguments after the
receiver. The class immediate is the receiver's static type: the loader
checks the slot against its vtable, and the disassembler names the method.
`INVOKE_INTERFACE view, slot, argc` calls method `slot` of the view through
the receiver's itable: a class method gets the receiver as argument 0, a
literal's function property is a closure called with the arguments alone.
A method whose class has no subclass overriding it is called directly with
`CALL func, argc+1`, the receiver first; so is `super.m()` and every
constructor. A method used as a value is a closure: the compiler
synthesizes `(args) => recv.m(args)` with the receiver as its one upvalue,
so it stays bound (there is no dynamic `this`).

### Objects and fields (0xB0–0xBF)

| Opcode       | Byte | Immediates             | Stack | Notes |
|--------------|------|------------------------|-------|-------|
| `NEW`        | 0xB0 | `u32` type             | — → `obj` | a class or object shape; every field null |
| `GET_FIELD`  | 0xB1 | `u32` type, `u16` slot | `obj` → `v` | constant offset in a class or shape |
| `SET_FIELD`  | 0xB2 | `u32` type, `u16` slot | `obj v` → — | |
| `IS_TYPE`    | 0xB3 | `u32` class            | `v` → `bool` | `instanceof`: the object's class is it or a subclass; `null` gives `false` |
| `CAST`       | 0xB4 | `u32` class            | `v` → `v` | checked downcast (`as`); `null` passes; traps `cannot convert an instance of A to B` |
| `GET_PROP`   | 0xB5 | `u32` view, `u16` slot | `obj` → `v` | property `slot` of a view, through the itable |
| `SET_PROP`   | 0xB6 | `u32` view, `u16` slot | `obj v` → — | |
| `TYPEOF_IS`  | 0xB7 | `u8` kind              | `v` → `bool` | `typeof v === kind`, from the value's representation |

`TYPEOF_IS` kinds: `0` string, `1` number (a float64, i32 or i64), `2`
bigint, `3` boolean, `4` object (an array, an object, or `null`, as in
JavaScript), `5` function (a closure). The loader rejects any other kind.
It compiles `typeof x === "kind"`; `!==` adds `NOT`.

There is no name-based property access: the shape is fixed at `new`, so every
access is a constant slot, or two constant-time indexes through a view's
itable. This is the single most important consequence of banning runtime
property addition. The type immediate of `GET_FIELD`/`SET_FIELD` is the
receiver's static type: the loader checks the slot against it and the
disassembler names the field (`; Point.x`); the interpreter ignores it.

A field or method access on `null` traps `cannot read 'x' of null` (or
`cannot call 'm' of null`). The checker rejects every such access in source
code, so the trap only guards hand-written bytecode, as does the trap
`an object of type A does not have the members of I` for a view access on
a shape lacking them.

Field initialization is the compiler's job: `new C(a)` is
`NEW @C DUP a CALL C.constructor, 2`, and the constructor stores parameter
properties and field initializers with `SET_FIELD` right after `super(...)`.
A static field is a global named `C.x`.

### Arrays (0xC0–0xCF)

| Opcode        | Byte | Immediates | Stack | Notes |
|---------------|------|------------|-------|-------|
| `NEW_ARRAY`   | 0xC0 | `u8` repr (0 value, 1 pointer) | `len` → `arr` | `len` is a `number`; elements are `null`; traps `invalid array length -1` unless a non-negative integer |
| `ARRAY_LIT`   | 0xC1 | `u8` repr (0 value, 1 pointer, 2 number), `u32` n | `e1..eN` → `arr` | the n popped values, in order |
| `ARRAY_GET`   | 0xC2 | —          | `arr idx` → `v` | `idx` is a `number`; **traps** when not an integer in range |
| `ARRAY_SET`   | 0xC3 | —          | `arr idx v` → — | same traps; never grows the array |
| `ARRAY_LEN`   | 0xC4 | —          | `arr` → `number` | |
| `ARRAY_PUSH`  | 0xC5 | —          | `arr v` → `number` | appends; pushes the new length, as JS `push` returns it |

`repr` is `0` (value) or `1` (pointer), recorded for the garbage collector.
`ARRAY_LIT` may also use `2`: an array whose elements are all `number`, which
the VM stores unboxed. `NEW_ARRAY` does not accept `2`, because its elements
start as `null`. The loader rejects any other byte. Index traps read
`index 1.5 is not an integer` and
`index 3 is out of range for an array of length 3`, with the index formatted
like a `number`. Storing a non-number into a compact array (`ARRAY_LIT`,
`ARRAY_SET`, `ARRAY_PUSH`, or a writing native) traps
`TypeError: cannot store <typeof> in a number[]`; compiled programs never
reach it (the checker is invariant on `T[]`), so it only turns a type lie in
hand-written bytecode or a native into a trap instead of a VM crash. An
out-of-range read traps rather than yielding `undefined`,
because `undefined` does not exist. See `spec/types.md` §3.

### Exceptions (0xD0–0xDF)

| Opcode     | Byte | Immediates | Stack | Notes |
|------------|------|------------|-------|-------|
| `THROW`    | 0xD0 | —          | `err` → — | fills `err.stack` if empty, then unwinds to the nearest matching handler |
| `RETHROW`  | 0xD1 | —          | `err` → — | unwinds without touching `stack`; ends a `finally` |
| `END_TRY`  | 0xD2 | —          | —     | marks the normal end of a protected region; no effect |

**Unwinding.** When an instruction traps or throws, the VM looks at the
current frame's handler table, then its caller's, and so on outward,
dropping each frame that has no match. In the frame that matches it empties
that frame's operand stack, pushes the error and continues at `handlerPC`.
This is a loop over the frame stack, never a host-level recursion, and the
interpreter loop resumes from the same place it left. With no handler
anywhere the program ends (the fiber rejects: see `spec/concurrency.md`). A throw inside a compiler-generated callback helper
(`<Array.map:...>`, an instance of `stdlib/array.tsv`) unwinds through the helper's frame like any other.
Natives never call back into the interpreter, so a native error is simply
a trap at its `CALL_NATIVE`.

**`stack`.** An Error's `stack` is filled at its first `THROW`, not at
construction: `Name: message`, then one `    at f (file:line)` line per frame,
innermost first (a compiler-generated helper has no line). A rethrow keeps
it, so the stack names where the error was first thrown, which is also what
JavaScript shows. The VM finds `message`, `name` and `stack` by field name
on any instance of a class whose root is named `Error`.

**`finally`.** The compiler emits each `finally` block once and routes
every exit through it with a *pending completion* held in two scratch
locals: a `kind` (`0` normal, `1` throw, `2` return, `3 + n` the n-th
`break` or `continue` leaving through it) and a `value` (the error or the
return value). The shape is:

```
start:    <try block>  END_TRY
          JUMP normal                    ; only with a catch
catch:    STORE_LOCAL e | POP  <catch block>     ; handler [start, catchStart)
normal:   PUSH kind 0, STORE kind, JUMP finally
thrown:   STORE value, PUSH kind 1, STORE kind   ; handler [start, thrown)
finally:  <finally block>
          if kind = 1: LOAD value, RETHROW
          if kind = 2: LOAD value, RET_VAL (or the next finally)
          if kind = 3+n: JUMP to that break/continue target (or the next finally)
```

A `return`, `break` or `continue` inside the try or catch stores its
completion and jumps to `finally` instead of leaving. When another
`finally` encloses this one, the dispatch hands the completion on to it,
so code size grows linearly with nesting, never exponentially. A `return`
(or `throw`) inside the finally block simply replaces the pending
completion, as in JavaScript. The catch's handler is listed before the
finally's, which covers the catch block too: innermost first.

### Concurrency (0xE0–0xEF)

| Opcode          | Byte | Immediates | Stack | Notes |
|-----------------|------|------------|-------|-------|
| `AWAIT`         | 0xE0 | `u8` mode  | `promise` → `v` (mode 0), `promise` → — (mode 1) | suspends this fiber only |
| `SPAWN`         | 0xE1 | `u8` argc  | `fn arg1..argN` → `promise` | starts a fiber |
| `PROMISE_NEW`   | 0xE2 | —          | — → `promise` | pending |
| `PROMISE_RESOLVE`| 0xE3 | —         | `promise v` → — | resolves, or adopts the state of a promise `v` |
| `PROMISE_REJECT`| 0xE4 | —          | `promise err` → — | |
| `YIELD`         | 0xE5 | —          | —     | ticks a virtual clock once the step budget is spent; never runs other work |
| `GEN_RESUME`    | 0xE6 | `u8` mode  | `gen v` → `done` | continues generator `gen` (mode 0 next with `v`, 1 return `v`, 2 throw `v`); pushes `done`, and `gen`'s value waits for the native `Gen.take` |
| `GEN_YIELD`     | 0xE7 | —          | `v` → (on resume) `sent` | only in a generator body: lifts the frame off the call stack, keeps its window in the `Gen`, and gives the resumer `done = false` |

### Debugging (0xF0)

| Opcode  | Byte | Immediates | Stack | Notes |
|---------|------|------------|-------|-------|
| `BREAK` | 0xF0 | —          | —     | never in an image and refused by the loader; the debugger patches it over the first byte of an instruction in its own copy of the code (spec/debug.md) |

**Generators (stage 21, version 8).** A generator is a heap value (`Gen`) that
holds one suspended frame and its window of locals and operands. The native
`Gen.new(body)` makes one from a zero-parameter function flagged `gen`.
`GEN_RESUME` copies the window onto the resumer's operand stack and pushes the
frame on the resumer's call stack: the interpreter loop never recurses, and no
fiber is created, so `await` inside an async generator suspends the awaiting
fiber like any other (the suspension moves the async frame and the generator
frames above it to a fiber of their own). `GEN_YIELD`, a `RET`, or a throw
that leaves the body lifts the frame again; the resumer then sees `done`
(`true` after a return, `false` after a yield) and reads the value with
`Gen.take`. Resuming a running generator is a `TypeError`; resuming a finished
one reports `done = true` again (`throw` rethrows). Mode 1 (`return`) unwinds
the body as a throw of the generator itself, which only handlers flagged
`finally` catch, so pending `finally` and `defer` blocks run and then the frame
ends with `done = true`. The collector treats a `Gen` as a root while reachable
(its saved window, upvalues and pending value) and frees it afterwards.

`AWAIT` is a single instruction, not a compiler-generated state machine: the
fiber's whole frame stack already lives on the heap, so suspending is recording
a resume point and handing control to the scheduler. Mode `0` is the user's
`await`: it pushes the value, or throws the rejection at the `await`. It always
goes through the microtask queue, even for a settled promise, as in JavaScript.
Mode `1` is the library's `settle`: it pushes nothing and never throws, and
the library reads the outcome with the natives of `stdlib/promise.d.tsv`; the
loader rejects any other mode. `SPAWN` runs `fn` in a new fiber, started from
the microtask queue, and pushes the promise that fiber settles; it traps
`TypeError` when the argument count differs from the closure's `paramCount`,
as `CALL_CLOSURE` does (`"f" takes 1 argument(s), spawned with 2`).

**Async frames.** Calling a function whose `async` flag is set pushes a frame
that carries a fresh `Promise`; the call pushes that promise instead of a
result, once the frame returns or suspends. `RET` and `RET_VAL` resolve the
promise (a void return resolves it with `null`), and a throw no handler of
the frame catches rejects it. At its first suspending `AWAIT` the async frame
leaves its caller's fiber and goes on, with its operand stack, as a fiber of
its own; the caller continues with the promise. A loop gets a `YIELD` at its
head in any program with async code.

**Fibers.** A fiber has its own operand stack and frames, in `Runnable`,
`Running`, `Blocked` or `Done` state. The scheduler runs the microtask queue
dry, then takes one thing: host completions, else the earliest due timer, else
it waits on the clock. See
`spec/concurrency.md`.

## Runtime errors

The VM raises a trap, carrying a stack trace built from function names and line
tables. A trap is a catchable exception: inside a protected region it becomes
an instance of the Error class below, with `message` set to the trap text,
`name` to the class, and `stack` to the trace, and unwinds like a `THROW`.
The class is looked up by name among the program's classes whose root class
is `Error`; the compiler's prelude provides them in every program that uses
`try`, `throw` or an Error name. A program without them cannot catch a trap,
and the trap ends it as before.

| Trap | Message | Class | JavaScript equivalent |
|------|---------|-------|-----------------------|
| array or string index not an integer, or out of range | `index 3 is out of range for an array of length 3` | `RangeError` | none (JS yields `undefined`) |
| `NEW_ARRAY` with a bad length | `invalid array length -1` | `RangeError` | `new Array(-1)` |
| integer division or remainder by zero (`i32`, `i64`) | `integer division by zero` | `RangeError` | `1n / 0n` |
| bigint division by zero, negative exponent | `bigint division by zero` | `RangeError` | same |
| failed `NUM_TO_I32`, `NUM_TO_I64`, `I64_TO_I32`, `BIG_TO_I64`, `TO_BIG` | `cannot convert 1.5 to i32: ...` | `RangeError` | `BigInt(1.5)` |
| call stack overflow (more than 10000 frames) | `call stack overflow (...)` | `RangeError` | `Maximum call stack size exceeded` |
| failed `CAST` (`as` to the wrong class) | `cannot convert an instance of A to B` | `TypeError` | none (TS casts are unchecked) |
| field or method access on `null` | `cannot read 'x' of null` | `TypeError` | same |
| abstract slot, wrong closure arity (`CALL_CLOSURE`, `SPAWN`), missing view members | (as worded) | `TypeError` | `x is not a function` |
| reading a global or captured variable before its declaration runs | `cannot access "x" before its declaration runs` | `ReferenceError` | same (TDZ) |
| native error | `<native>: <detail>` | per native: `RangeError` for `String.repeat`, `String.padStart`/`padEnd` lengths, `toFixed` digits; `TypeError` for `reduce` of an empty array; `SyntaxError` for `BigInt("x")`; `Error` otherwise | same as JS |
| `fs` native error | the OS error, e.g. `ENOENT: no such file or directory, open 'x'` (no native prefix) | `FsError` | `Error` with `code` |
| a denied `fs` or `env` access | e.g. `env access to "HOME" denied; run with --allow-env=HOME` | `PermissionDenied` | none |
| anything else | | `Error` | |

**Uncaught.** With no handler the program stops with exit code 1. A user
throw prints like Node, `Uncaught ` and the Error's stack:

```
Uncaught MyError: bad
    at f (main.tsv:5)
    at <module> (main.tsv:8)
```

A trap keeps its own format, even when a `finally` ran and rethrew it on
the way out, so existing output stays unchanged:

```
runtime error: index 3 is out of range for an array of length 3
	at <module> (main.tsv:2)
```

An uncaught error in an async frame rejects its Promise and stays in that
fiber. A rejected promise that nobody awaited or chained by the time the
microtask queue is empty terminates the program with the error and the trace of
its original throw, and exit code 1, in **any** fiber, as Node does. A
deadlock (the entry fiber blocked with nothing left to wake it) and invalid
bytecode rejected by the loader are not catchable.

## Verification at load time

Before any code runs, the loader checks:

- the magic number and version (versions before 11 are refused with a "rebuild" message);
- the SHA-256 trailer (see "Checksum trailer"), before the body is parsed;
- every opcode is known and its immediates fit in the code array;
- every constant, type, field slot, vtable slot, function and native index is
  in range;
- every jump target lands on an instruction boundary within the function;
- every handler range is non-empty, within the code and on instruction
  boundaries, its target is an instruction, its `typeIndex` is `0` or a
  class, and any two ranges are disjoint or nested with the inner one listed
  first;
- `paramCount <= localCount` and `len(localNames) <= localCount`;
- every bigint constant is well formed;
- every array `repr` byte is `0` or `1`, or `2` on `ARRAY_LIT` only;
- every opcode belongs to a stage this VM implements (all of them, up to
  the latest); an `AWAIT` mode is `0` or `1`;
- every jump table has strictly increasing keys, string constants for
  `SWITCH_STR`, and every `TYPEOF_IS` kind is `0` to `5`;
- every type entry has a known kind; its fields use slots `0..n-1` exactly
  once with a known `repr`; only a class extends, only a class, without a
  cycle; `interfaces` name interfaces; every method slot is below
  `vtableSize`, a class method names a function that takes a receiver and
  has no upvalues, and a view's methods have no function;
- every `CALL_NATIVE` passes as many arguments as its native table entry
  declares;
- every object opcode names a type of the right kind (`NEW` a class or
  shape; `IS_TYPE`, `CAST` and `INVOKE_VIRTUAL` a class; `GET_FIELD` and
  `SET_FIELD` a class or shape; the view opcodes an interface or shape) and
  a field, vtable or view method slot that exists;
- every `MAKE_CLOSURE` capture is in range, the entry function has no
  upvalues, and no `CALL` targets a function that has upvalues;
- every `CALL` passes exactly the callee's `paramCount` arguments.

This is why the interpreter loop performs no bounds checks of its own. Stack
depth and type consistency are proved by the verifier below.

## Disassembler

Output is stable so tests can assert on it:

```
TSX-VM bytecode v13  entry=<module>  globals=1
checksum sha256:<64 hex digits>   (only when the program was loaded from a .tsvc)

files:
  %1   fib.tsv

constants:
  #0  number 10
  #1  string "fib("

types:
  @1   class Shape  fields=[name:0 ptr]  methods=[area:0 abstract describe:1 Shape.describe]  vtable=2
  @2   class Circle extends Shape  fields=[name:0 ptr r:1 value]  methods=[area:0 Circle.area describe:1 Shape.describe]  vtable=2
  @3   interface Point  fields=[x:0 value y:1 value]  vtable=0

function fib/1  locals=1 maxStack=3 file=fib.tsv
  0000  line 2   LOAD_LOCAL    0          ; param n
  0003  line 2   PUSH_CONST    #0         ; number 2
  0008  line 2   LT_NUM
  0009  line 2   JUMP_IF_FALSE 0018
  0014  line 3   LOAD_LOCAL    0          ; param n
  0017  line 3   RET_VAL
```

Object opcodes name the type and the member they address:

```
  0003  line 11   GET_FIELD        @1, 0      ; Shape.name
  0019  line 11   INVOKE_VIRTUAL   @1, 0, 0   ; Shape.area
  0059  line 81   GET_PROP         @3, 0      ; Point.x
```

A closure shows its target and where each upvalue comes from, both on
`MAKE_CLOSURE` and on every upvalue access:

```
function makeCounter/0  locals=1 maxStack=2
  0000  line 2    NEW_CELL         0          ; cell for n
  0015  line 3    MAKE_CLOSURE     3          ; <anonymous>; captures local 0 (cell)

function <anonymous>/0  locals=0 maxStack=2 upvalues=1
  0000  line 3    LOAD_UPVALUE     0          ; captures local 0 (cell)
  0003  line 3    LOAD_CELL
```

## Console output

`console.log`, `console.error` and `console.warn` render each argument like
Node's `util.inspect`, which is not `TO_STR`: a function prints as
`[Function: name]` or `[Function (anonymous)]`, a top-level string prints raw,
`-0` prints `-0`, a bigint prints with a trailing `n` (`10n`), and an array
prints as `[ 1, 'a', null, [ 2, 3 ] ]` (empty: `[]`). An object prints its
fields in slot order, `{ x: 1, y: 'a' }` (empty: `{}`), prefixed by its
class name for a class instance (`Point { x: 1, y: 2 }`); a value reached
again through itself prints `[Circular]`, where Node writes
`<ref *1> ... [Circular *1]`. Strings inside an array
are single-quoted with JavaScript escapes; Node's quote choice applies (double
quotes when the string has `'` but no `"`, backticks when it has both). Output
is always one line.

### Stage 11d: no format change

Stage 11d adds the array repr `2` (number only, `ARRAY_LIT` only) and no
opcode, no field and no version: an image still carries bytecode version 5. A
loader before stage 11d rejects `2`; this one accepts `0`, `1` and `2`. A
`number[]` built with repr `0` by an older compiler stays boxed and runs the
same. Object field descriptors still accept only `0` and `1`.

## Class metadata table (version 6)

Version 6 (stage 18) appends one section after the native table, the
**class metadata table**. It holds what the compiler knows statically about a
class and the runtime cannot recover: the types of its constructor parameters
and the place of every decorator. No opcode changed.

```
ClassMetaTable = vec<ClassMeta>
ClassMeta      = u32 type            ; index in the type table; a class, once per class
                 vec<CtorParam>
                 vec<FieldMeta>        ; version 13
                 vec<DecoratorSite>
CtorParam      = str name, TypeRef
FieldMeta      = str name, u8 readonly, TypeRef   ; version 13
TypeRef        = str name            ; "Dep", "Array", "Map", "Function", "union", "null", "number"
                 u8 kind             ; 0 class, 1 interface, 2 primitive, 3 array, 4 function, 5 union, 6 null
                 u8 nullable         ; 0 or 1 (`T | null`)
                 u32 class           ; type table index when kind is class and the class has a layout, else 0
                 vec<TypeRef> args   ; generic arguments; a function lists its parameters then its result
DecoratorSite  = u8 target           ; 0 class, 1 method, 2 field, 3 parameter
                 str member          ; "" for a class; a parameter's method ("constructor" for the constructor)
                 u8 static
                 u16 param           ; the parameter's index; 0 unless target is 3
                 str name            ; the decorator as written, "controller" or "ns.get"
                 u32 file, u32 line, u32 col
```

Sites are listed in the order the decorators run. The loader refuses an image
whose entry names a type that is not a class, repeats a class, holds a
`TypeRef` of an unknown kind, nested deeper than 32 levels, naming a class
index that is not a class, or a site with an unknown target, an unknown file,
no name, a member on a class site, no member on another, an index on a
non-parameter site, or a `static` class site.

Version 13 (stage E1-core C2) adds `vec<FieldMeta>` between the constructor
parameters and the sites: the public instance fields the class declares itself
(a record's components too; no inherited, private, protected or static ones),
in declaration order, with the field's static type (`T | null` for an optional
field). The compiler emits it for every user class that has any such field or
any other metadata; stdlib classes carry none. The loader refuses a class that
repeats a field name or holds a bad `TypeRef`. `tsv disasm` prints
`field [readonly ]name: type`. The natives `Meta.fieldNames`,
`Meta.fieldReadonly`, `Meta.fieldRefNames` and `Meta.fieldRefShape` read it
(no I/O). Images of version 12 are refused ("rebuild"); no opcode changed.

The decorators themselves are ordinary calls in the module's code: the
compiler emits, where the class is declared, one `CALL` of a function of the
`decorators` module per decorator, in the order of spec/types.md, "Decorators".
`tsv disasm` prints the table under `metadata:`. The table is read through the
natives `Meta.className`, `Meta.superOf`, `Meta.refNames` and `Meta.refShape`,
which only read it.

## Providers table (version 7)

Version 7 (stage 19) extends each `ClassMeta` with an optional **provider**,
the entry the dependency-injection container is built from, and lets a
`TypeRef` of kind interface carry the type table index of its interface. No
opcode changed.

```
ClassMeta   = u32 type, vec<CtorParam>, vec<DecoratorSite>
              u8 hasProvider            ; 0 or 1
              Provider                  ; only when hasProvider is 1
Provider    = u8 lifecycle              ; 0 transient, 1 singleton, 2 scoped
              str scope                 ; the scope name; "" unless lifecycle is 2
              str name                  ; the `name` option, "" when absent
              vec<str> tags
              u8 eager                  ; 0 or 1; only a singleton
              vec<u32> provides         ; type indexes of the interfaces it implements
              vec<Dep>                  ; one per constructor parameter, in order
Dep         = u8 kind                   ; 0 class, 1 interface, 2 name, 3 all (interface)
              u32 type                  ; type table index of the class or interface; 0 for a name
              str name                  ; the token name of kind 2, else ""
              u8 optional               ; 1 for a parameter typed `T | null`
```

A `TypeRef` of kind interface (1) now holds in `class` the type index of the
named interface (0 for an anonymous object type); a class descriptor is as in
version 6. The loader refuses an image whose provider has an unknown
lifecycle, a scope on a non-scoped provider (or none on a scoped one), an eager
scoped provider, a `provides` entry that is not an interface, a number of
dependencies different from the constructor's, a dependency of unknown kind,
a type of the wrong kind for the dependency (a class for kind 0, an interface
for 1 and 3), or a by-name dependency without a name or with a type.

The compiler fills the table from what it proved about the graph; the
container reads it through the natives `Meta.providerNums`,
`Meta.providerStrs` and `Meta.typeName`. `tsv disasm`
prints it under `metadata:` as `provider ...`, `provides ...` and `dep[i] ...`.
The fiber context natives `Fiber.getContext` and `Fiber.setContext` are
described in spec/concurrency.md, section 11.

## Changes from version 8

Version 13 (stage E1-core C2) adds the field list to the class metadata table
(see "Class metadata table"); no opcode changed.

Version 12 (bitwise operators, decided 2026-12-17) changes no file layout and
adds no opcode: `BIT_AND`, `BIT_OR`, `BIT_XOR`, `BIT_NOT`, `SHL`, `SHR` and
`USHR` also take `number` and `bigint` operands, and the verifier checks them.
The version is bumped so that an older VM never runs such an image: it would
read a number as an integer. Images of version 11 are refused ("rebuild").

Version 9 (stage 24) adds the debug sections: a `col` in each line table entry
and a locals table per function, both present only when header flag bit 0 is
set (`tsv build --debug`, the default for `run`, `test` and `debug`;
`--release` clears the flag and omits them), and reserves the opcode `BREAK`
(0xF0). A v8 image is refused: its line entries are 12 bytes. The disassembler
prints `line:col` and a `locals:` list under each function of a debug image.
Debug images also carry `file` and `line` in each type entry (the version stays
9: the stage is unreleased).

## Changes from version 7

Version 8 adds the generator opcodes `GEN_RESUME` and `GEN_YIELD`, turns the
function table's `async` byte into a flags byte (bit 1 marks a generator body)
and gives each handler a trailing `finally` byte (`1` for the handler of a
`finally` or `defer` block, the only kind a generator's `return()` runs). A
v7 image is refused: its handlers would be read one byte short.

Handler layout: `start u32, end u32, handler u32, type u32, finally u8`.

## Changes from version 6

Version 7 adds the providers table and the interface index above. A v6 image is
refused: its class entries would be read without the `hasProvider` byte.

## Changes from version 5

Version 6 adds only the class metadata table above. A v5 image is refused: its
end would be read as a missing table.

## Changes from version 4

Version 5 (stage 13) adds modules and the host library:

- the header gains a `files` vec after `globals`, and every line table entry a
  `u32 file` index into it: a linked program is one image made of many source
  files, and a trace names the file of each frame, as `at f (lib.tsv:3)`;
- a program is the entry file plus its imports, linked into one `<module>`
  function that runs each module's top level once, in dependency order;
  module-level variables are globals named `file.tsv:name`;
- no opcode changed. New natives (`Hash.*`, `Json.*`, `Date.*`, `Process.*`,
  `Fs.*`, `FsP.*`) are declared in `stdlib/modules/*.tsv`; the `FsP.*` ones are
  marked `async` in the native table and answer with a `Promise` settled
  through the completion queue;
- every file-system and environment native passes the host's permission gate
  (`Host.CheckPath`, `Host.CheckEnv`) before it acts; a refusal is a
  `PermissionDenied` error, an I/O failure an `FsError` with a `code`;
- the Error prelude gains `PermissionDenied` and `FsError`.

## Changes from version 3

Version 4 (stage 12) adds fibers, promises and async functions:

- the function table gains an `async` byte after `name`; an older image is
  rejected;
- `AWAIT` takes a `u8` mode immediate (0 value, 1 settle);
- `AWAIT`, `SPAWN`, `PROMISE_NEW`, `PROMISE_RESOLVE`, `PROMISE_REJECT` and
  `YIELD` are executable;
- a promise is a heap value the collector traces; the roots now include every
  fiber's stacks and frames, the microtask queue, the timers and the pending
  host operations;
- stack traces gain `async` frames: the fibers waiting for the one that threw
  follow it, as `at async f (file:line)`;
- the VM gains an injectable clock (`vm.Clock`) and `tsv run` uses the real one.

## Changes from version 2

Version 3 was amended in place before release (no image of the earlier v3
draft was ever published):

- exceptions (stage 10): `THROW`, `RETHROW` and `END_TRY` are executable, with
  the semantics above (`THROW` fills an Error's `stack`; `END_TRY` has no
  effect); the handler table is used, matched innermost first, and the loader
  checks ranges, boundaries, nesting and that a non-zero `typeIndex` is a
  class; runtime traps are catchable and map to the Error classes in
  "Runtime errors"; an uncaught throw prints `Uncaught ` and the stack;
- the function table gains `localNames` after `lines`;
- bigint constants are validated at load;
- every stage-8 opcode (bigint arithmetic and comparison, `LT_STR`, `TO_BIG`,
  `BIG_TO_I64`, arrays) is executable, with the stacks and traps above;
  `ARRAY_LEN` and `ARRAY_PUSH` push a `number`, and array indices are
  `number`;
- `EQ_REF`/`NE_REF` move from stage 9 to stage 8, for array identity;
- natives are receiver-first and may return `null`;
- closures (stage 9a): `MAKE_CLOSURE`, `CALL_CLOSURE`, `LOAD_UPVALUE` and
  `STORE_UPVALUE` are executable; the cell opcodes `NEW_CELL` 0x16,
  `LOAD_CELL` 0x17 and `STORE_CELL` 0x18 are new; the upvalue descriptor
  gains the `cell` byte; the loader checks captures and rejects a `CALL` to a
  function with upvalues;
- objects (stage 9b): `NEW`, `GET_FIELD`, `SET_FIELD`, `IS_TYPE`, `CAST`,
  `INVOKE_VIRTUAL` and `INVOKE_INTERFACE` are executable; the type table
  gains kind `2` (object shape) and interfaces become views whose fields
  and methods are the structural members; `GET_FIELD`/`SET_FIELD` take a
  `u32` type before the slot (6 bytes of immediates), `INVOKE_VIRTUAL` a
  `u32` class before the slot (7 bytes, like `INVOKE_INTERFACE`); `GET_PROP` 0xB5 and
  `SET_PROP` 0xB6 are new; the loader validates every type entry and every
  object opcode's type kind and slot, and resolves the itables;
- unions, enums and switch (stage 9c): `SWITCH_I32` and `SWITCH_STR` are
  executable, with the table format above (a `SWITCH_STR` key is a string
  constant index; keys strictly increasing, checked at load); `TYPEOF_IS`
  0xB7 is new; no opcode of stage 9 is pending any more. The disassembler
  prints each table entry under its switch (`case "circle" -> 0043`) and
  names a `TYPEOF_IS` kind (`; typeof "number"`);
- the callback array methods are instances of the generic functions of
  `stdlib/array.tsv` (stage 11b; no format change), named
  `<Array.method:type>`, with no line table of their own (a trace shows them
  without a line); `Array.reduce` and `Array.reduceRight` are natives that
  only pick the seed of a reduce without an initial value, trapping
  `reduce of an empty array with no initial value`.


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

## Checksum trailer (version 10)

Version 10 appends a 32-byte trailer to the file: the SHA-256 of every byte
before it (header included). `Marshal` writes it; `Unmarshal` recomputes it
first and fails with `checksum mismatch (the file was modified or is corrupt)`
if it differs or the file is shorter than 32 bytes. A flipped byte anywhere,
or a truncation, is therefore always refused. The CLI prefixes the file name
(`x.tsvc: checksum mismatch ...`). `disasm` prints `checksum sha256:<hex>` for
a program loaded from a file. The checksum is a pure function of the content:
no timestamp or nonce, so the same source gives the same file and different
content gives a different checksum.

**Limit:** an unkeyed SHA-256 catches corruption and casual edits. It is not
authentication: whoever edits the file can recompute the hash. A keyed
signature (HMAC or ed25519) would be a separate stage.

## Type declarations (version 11)

Version 11 appends one section after the class metadata table: the types the
compiler proved, so a verifier can check them again. No opcode changed and the
interpreter never reads the section.

```
TypeDeclarations = vec<VTNode>            ; entry 0 is reserved: "no value" (void)
                   vec<u32> globals       ; declared type of each global
                   per type: vec<u32> fields, vec<u32> methods   ; field types, method signatures
                   per function: vec<u32> locals, u32 result, vec<u32> upvalues, vec<Hint>
                   per native:   vec<u32> params, u32 result
VTNode           = u8 kind, u32 type, u32 elem, vec<u32> list
Hint             = u32 pc, u32 type
```

A `vec` is empty (no declarations, which the verifier refuses) or exactly as long as the
table it describes. A descriptor refers only to earlier descriptors, so the table is a
forest of finite trees. Kinds: `0` any, `1` null, `2` number, `3` i32, `4` i64, `5` boolean,
`6` string, `7` bigint, `8` array (`elem`), `9` object (`type`: a type table index, `0` any
object), `10` function (`list` parameters, `elem` result, `0` for void), `11` union (`list`,
two or more members, none void, any or a union), `12` Promise (`elem`, `0` for
`Promise<void>`), `13` cell (`elem`), `14` bytes, `15` generator.

- `locals` has one type per local slot, parameters first (a parameter is slot `i`). A variable
  that lives in a cell is declared `cell<T>`; its parameter type is `T`. A scratch slot the
  compiler could not type is *any*; the verifier tracks what is stored in it.
- `result` is what `RET_VAL` returns, `0` when the function returns nothing. Calling an async
  function pushes a `Promise` of it.
- `upvalue` types are the type of the captured variable, wrapped in `cell` when the
  descriptor's `cell` flag is set.
- A method signature is a function descriptor without the receiver; a view's methods have one
  too.
- A native entry is one call-site shape: the table now holds one entry per name, arity **and**
  signature. `$any` and the library's placeholders are *any*.
- A hint types what the opcode alone cannot: the array `ARRAY_LIT`/`NEW_ARRAY` creates (every
  element must fit its element type), the Promise of `PROMISE_NEW`, the value `GEN_YIELD` receives.

`tsv disasm` prints `declares: (params) => result` under each function.

## Verification

`vm.Verify(p)` proves a program before it runs. It runs on every image loaded from a `.tsvc`
(`tsv run x.tsvc`, `tsv test`, any consumer of `Unmarshal` through the CLI; `disasm` skips it),
and on a program compiled in memory only when asked: `tsv run --verify`, or `TSV_VERIFY=1` in
the environment of the compiler, which the self-check test and CI use. Programs compiled in
memory (`tsv run x.tsv`, the REPL, `tsv dev`, the tests) come from the trusted compiler and
skip it to keep startup fast. Cost: 37 ms for `examples/http_app.tsv` (71 KB of code, the
largest example), 8 ms for `examples/interpreter`, 0.1 ms for `bench/numeric.tsv`: about
0.5 ms per KB of code, linear.

An error names the function, the offset and the opcode:
`verify: function "foo" at 0x1a (ADD_NUM): operand 2 is string, expected number`.

**Structure** (the loader's checks, repeated): known opcodes and whole immediates; every
constant, global, function, native, type, field, vtable and view slot in range; jump and switch
targets on instruction boundaries; local, upvalue and capture indices in range; handler ranges
non-empty, on boundaries, nested innermost first, targets on boundaries; no execution falls
off the end of a function.

**Stack**: a worklist abstract interpretation over the control-flow graph (iterative, never
recursive on the host stack). At every instruction the height is known and equal along every
incoming edge (a mismatch is reported at the second edge), never negative, never above
`maxStack`. A handler entry has exactly one value (the error); the locals it sees are the join
of the locals before every instruction its range covers. `RET` needs a function that returns
nothing, `RET_VAL` one that returns a value that fits `result`; a call's effect on the stack comes
from the callee's declared result, a closure's or method's declared signature, or the native's.

**Types.** The abstract type of every stack slot and local is a descriptor, or a union of
them, the least upper bound at a join: void, any, null, number, i32, i64, boolean, string,
bigint, bytes, generator, array of T, object of a type index, function, Promise of T, cell of T.
Rules:

- constants, comparisons, arithmetic, conversions, `NOT`, `CONCAT_STR`, `TO_STR`, switches and
  jumps take operands of exactly their kind, and push their result kind;
- `STORE_*` of a local, upvalue or global, `STORE_CELL`, `SET_FIELD`, `SET_PROP`, `ARRAY_SET`,
  `ARRAY_PUSH`, and every call argument must fit the declared type; `ARRAY_GET`, `LOAD_CELL`,
  `AWAIT`, field reads and calls push the declared type;
- `GET_FIELD`/`SET_FIELD` need a receiver whose class is, extends or is extended by the
  instruction's class (the downcast after `instanceof`), or any object for a view or shape,
  and the field at that slot of that type; `INVOKE_VIRTUAL`/`INVOKE_INTERFACE` check the
  receiver and the arguments against the method's signature;
- `MAKE_CLOSURE` checks every capture against the upvalue's declared type, and a captured cell
  must be a cell; `CALL_CLOSURE` and `SPAWN` need a function type whose arity matches
  and whose members agree on whether they return a value;
- `CALL` never targets a generator body (`Gen`), and the entry function is not one: only
  `GEN_RESUME` runs it;
- `AWAIT` appears only in an async function, a generator body (async generator) or the entry
  function (top-level `await`);
- a loop closes with `JUMP` or `JUMP_IF_TRUE`: any other conditional jump, and `SWITCH_*`, goes
  forward only. The interpreter checks `Options.Interrupt` on those two backward edges (after the
  step budget is spent) and when it resumes into a handler placed before the code that threw, so
  a crafted loop with no `YIELD` is still interruptible, at no cost to the other jumps (checking
  them too slowed `bench/numeric.tsv` by 70%).

**Declarations are tied to the code they describe (Security P1).** What a call leaves on the
stack is decided by the callee at run time, so the verifier no longer trusts a declaration it
cannot tie to the callee:

- *Method signatures.* Every method's declared signature has the function's parameter count,
  parameter types that overlap its locals, and a result equal to the function's own
  (`Promise<R>` for an async one), exactly. A method that fills a slot a base class already has
  must take as many parameters and leave a value exactly when the base method does
  (`INVOKE_VIRTUAL` checks the receiver's static type and runs the object's class).
- *Interface views.* The itable of a (shape, view) pair is built only if each view method's
  implementation has the view signature's arity and leaves a value exactly when the signature's
  result is not void; a function-valued field must be a function type of that arity and kind.
  A mismatch is "does not have the members of", never a call.
- *Natives.* `bindNatives` compares every `NativeRef` with the host's own table
  (`vm/native_sigs.go`, generated from the stdlib declarations and checked by
  `TestNativeSigsMatchDeclarations`): the argument count within the declared minimum and
  maximum (a rest parameter is variadic), whether the native returns a value (the interpreter
  pushes one exactly when the host native does), and, for parameters and results the declaration
  types as `number`, `string`, `boolean` or `bigint`, that the image declares that kind (or a
  union or *any* that contains it). An image that disagrees is refused at load.
- *Closures, interface and virtual calls.* The callee is not known statically, and a value of
  type *any* may be stored into a function-typed slot. `Verify` therefore records, for each
  `CALL_CLOSURE`, `INVOKE_VIRTUAL` and `INVOKE_INTERFACE`, whether the call site leaves a value
  (`Function.expect`, not serialized), and the interpreter compares it with the callee's own
  result before the frame exists: a mismatch is a `TypeError` trap (`"f" leaves nothing but the
  call site expects a value`) and the caller's slots are never touched.
- *Frame boundary.* `RET` and `RET_VAL` trap, with an internal-error message, if the frame holds
  fewer operands than its base (an underflow some rule missed), instead of returning over the
  caller's locals.

**Cost bounds.** The type comparison is memoized per pair of types and counts its work; an
image whose declarations need more than 20 million comparisons is refused with a clear error
(a family of closure types whose parameters are again such families was exponential). Every
declaration (locals, upvalues, hints, natives, methods) is range-checked before any check that
reads across them, and the loader validates the descriptor table (`Unmarshal` runs
`validateVTypes`), so a descriptor that names itself never reaches the verifier or the
disassembler. Rendering a descriptor visits at most 200 nodes.

**Unions are checked by membership.** The language narrows a union with a test the bytecode does
not repeat (`typeof x === "number"` and then `ADD_NUM`), so an operand that is a union is
accepted when at least one member has the required kind (*any* fits every kind); a value that
is not a union must match exactly. A member that does not fit reaches the interpreter's
checked readers, which trap with a `TypeError`. The verifier therefore proves "no definite
type error and a sound stack", not "no `TypeError` trap can happen".

**What the interpreter assumes, and where it is proved.**

| Assumption | Proved by |
|---|---|
| a decoded opcode, immediate or jump table is whole | structure |
| constant, global, function, native, type, field, vtable and view slot indices are in range | structure |
| `LOAD_LOCAL`/`STORE_LOCAL`/`NEW_CELL` slot and upvalue indices are in range | structure |
| a jump lands on an instruction; the code never runs past its end | structure, no fall-off |
| the operand stack never underflows into the caller's window and fits `maxStack` | stack heights |
| `RET` and `RET_VAL` leave the caller what its call expects | result declarations, `RET` only in void functions, method signatures equal to their function, natives equal to the host table, `Function.expect` checked at run time for closure and method calls, operand-underflow check at `RET` |
| a call passes `paramCount` arguments, a native its declared `argCount` | structure and declared signatures |
| a typed opcode (`asNum`, `asStr`, `asArr`, `asObj`...) gets its kind | kind rules above; union members that do not fit trap (`kindMismatch` becomes a `TypeError`) rather than reach a wrong read |
| `GET_FIELD slot` has a field at that slot | the receiver rule; the interpreter also checks `slot < len(Fields)` of the actual object |
| compact `number[]` opcodes touch only compact arrays | not needed: every array opcode dispatches on the array's own representation and traps a non-number store |
| `unsafe` pointer casts in `vm/value.go` | not needed: a `Value`'s kind is read from its pointee's header, every `asX` checks it first, and a scalar points at a static sentinel, so no bytecode can forge one |
| generators and closures: upvalue indices | structure; `GEN_YIELD` only in a generator body; a generator body entered any other way (a closure, a timer, `SPAWN`) traps at the call, and a `GEN_YIELD` with no generator traps |
| `$any` natives | declared *any*; only library code can write `$any` (the checker refuses it elsewhere) |

**Not proved (read before linking third-party code; a linked `.tsvl` is verified as part of the program, "Compiled libraries").** (1) A native's argument
count, whether it returns, and its primitive parameter and result kinds are checked against the
host's table at load (see "Natives" above); every other parameter and result type
(arrays, objects, unions, `$any`) is still the image's declaration, checked value by value with
the native's own readers. (2) Class conformance of a value
passed where a structural type (a view) is expected is checked at run time by the itable
(`an object of type A does not have the members of I`). (3) A union's non-matching members
trap instead of being rejected, as above. (4) Declared field and parameter types are trusted
as declarations; the verifier proves the code obeys them, not that they are the types the
source wrote. (5) Exhaustive `match` and non-void functions end with an unreachable `HALT`
(then `RET`) the checker proved never runs.

## Compiled libraries (`.tsvl`, stage 39b)

A `.tsvl` ships a package without its source. It does not change the `.tsvc` format or the
bytecode version (11): the library's program is an ordinary `.tsvc` image embedded in a container,
and linking produces an ordinary program.

```
u32  magic        0x4c565354  ("TSVL" in memory order, little endian)
u16  version      4   (55b: the unit sections below; 3 is still read, with none of them; 39c was 2, refused with "rebuild")
str  name
u32  n, n x str   standard modules the code links ("map", "fs", "<prelude:error>"...)
str  declarations the text of the .d.tsv
str  ir           the generic functions, comments removed, locals renamed `$0`, `$1`...
u32  n, n x (str name, u32 function index)   exported functions, "f" or "Class.method"
u32  n, n x (str name, u32 type index)       exported classes
u32  n, n x (str name, u32 global index)     variables the declarations name (exported and private ones the generic text uses)
u32  n, n x str                              generic classes: a library instance of one merges with the consumer's
-- version 4 only (stage 55b, a "unit": one module of a per-module build, see spec/decisions.md "Stage 55b") --
u32  n, n x (u8 kind, u32 index, str unit, str key)   foreign: items of the program that are stubs for an item another unit owns
u32  n, n x (u8 kind, u32 index, str "", str key)     copies: items nobody owns (generic instances, extensions, helpers), merged by key at link
u32  n, n x (u32 line, u32 col, str text)             IR items: generic, trait and extension declarations with their source position
u32  init         the function holding the unit's top-level code, 0xFFFFFFFF for none
-- end of the version 4 sections --
u32  size, bytes  the library's program: a complete .tsvc image, with its own trailer
u8   signed       0, or 1 followed by: str key id, [64] ed25519 signature
[32] sha256 of every byte before it
```

`str` is `u32` length and UTF-8 bytes. `kind` is 0 function, 1 type, 2 global; `index` is into the embedded program's
table of that kind. A *stub* is serialized as a one-instruction body (`RET`) for a function and with its declared layout
for a type; `UnmarshalLibrary` refuses a foreign entry whose index does not exist (type 0 included), that names a
function whose body is not exactly one `RET`, that repeats an item, or that has no unit or key, a copy with a unit, and an
`init` out of range; it then marks the stubs the way the compiler marks a `.d.tsv` declaration (`Function.Stub`,
`TypeInfo.Stub`, `Program.GlobalStubs`, with the unit id as the library). Version 3 files (and the libraries
`tsv build --lib` writes, which have none of these items) carry empty sections. `tsv disasm` prints the foreign table, the
copies, the generic items and the init. `UnmarshalLibrary` checks the trailer first, then the
embedded image with `Unmarshal` (every opcode, index and jump), then that each exported index
exists. The signature (stage 39c, optional) covers `"TSVL-sig-v1\0"` plus every byte before the `signed` byte; the key id is the first 16 hex digits of the SHA-256 of the public key. The compiler checks it against `trustedKeys` of the root `tsv.package.json` (`spec/decisions.md` "Stage 39c"). The disassembler (`tsv disasm x.tsvl`) prints the name, the signer's key id, the checksum, the standard
modules, the declarations, the IR and the program's disassembly. The trailer detects corruption,
not tampering; trust comes from the verifier and from the optional signature.

**Units** (stage 55b, `vm.Split`, `vm.LinkUnits`). A version 4 library that came out of `Split` is one module of a
unit-mode program: function 0 is its init (the joined top-level code; no method points at 0), `Funcs`, `Classes` and
`Vars` name what the module owns by symbol key (`file:name`), `Foreign` lists the stubs of other units' items (a stub type
keeps its shape and a layout digest `Check` compared at link, a stub function its signature), `Copies` the ownerless items every using unit carries. A
`JSON.parse<R>` or row-schema constant names its types by index (`"t":N`) and ends with `,"m":1}` in a unit; Split and
LinkUnits renumber it and LinkUnits drops the mark. `LinkUnits(order)` links the units (standard unit first, an
imported unit before its importers) in one pass: each stub is resolved by (unit, key) and compared with its target
(`ErrStale` on a mismatch), copies merge by key, and the inits are joined into the entry function (function 0, named
`<module>`): each trailing `RET` but the last is dropped, jump targets, handlers, lines, hints and the locals table move by
the code offset, local slots (and the captures of the closures an init makes) by the slots before. No `.tsvc` change.

**Linking** (`Program.Link`, `vm/link.go`). The consumer is compiled from the library's `.d.tsv`,
so each declared function, method, constructor, class and the library's own top-level code
(`$init`) is a *stub*: a `Function` or `TypeInfo` whose `Stub` names the library
(not serialized). Link appends the library's tables to the program's and rewrites every index:

| Table | Rule |
|---|---|
| files, constants | looked up by value, appended when new |
| types | a library instance of a generic class (`Box<number>`, listed in the container) is the consumer's instance of the same name, layout and member types; a class stub takes the library's class of that name (layout compared); a standard-library class (no file, or an `@std/` file) or a view or shape merges with the program's type of the same name, layout and member types; anything else is appended |
| descriptors | rewritten through the type map, unions re-sorted, interned |
| functions | a stub takes the library function of that name (parameter count, `async`, generator, parameter and result descriptors compared); the rest are appended |
| globals | standard-module globals map to the program's by name; a *global stub* (`declare const x: T;`, also the `static` fields as `C.x`) is the library's global of that name, descriptor compared; the rest are appended |
| natives | looked up by name, argument count, async and descriptors; each must exist in the host (`builtinNatives`) and agree with `native_sigs.go`, else the link fails |
| class metadata | appended for the library's classes that are new, remapped |
| class ids | a library build writes the type index of a class (decorator and DI runners, `metadataOf`, tokens) as a signaling NaN with payload `0x7FF4_0000_0000_0000 \| index` (`vm.LibClassMark`); Link replaces it with the linked index |
| code | every `PUSH_CONST`, `LOAD/STORE_GLOBAL`, `CALL`, `MAKE_CLOSURE`, `CALL_NATIVE`, type-carrying opcode and `SWITCH_STR` key; handlers' types, hints, local, upvalue and result descriptors, line files |

A mismatch is a `LinkError` the compiler reports at the declaration (`lib.d.tsv:6:25: "add" is
declared (number, number) => string but the bytecode is (number, number) => number`). The result
is then verified with `Verify`, always, even for a program that is not written to a file.
A program built from a library has no `.tsvl` at run time.

**Library flag.** Header `flags` bit 1 (`FlagLibrary`) marks the image embedded in a `.tsvl`. `Unmarshal` refuses
an image that has it (`this is the code of a compiled package (library), not a program`) and a file with the
`TSVL` magic of any container version (`this is a compiled package (library) file, not a program`); only
`UnmarshalLibrary` reads it. `Program.Link` clears the flag in the linked program, and the disassembler prints
`flags: library image`. The header layout and the bytecode version do not change.
