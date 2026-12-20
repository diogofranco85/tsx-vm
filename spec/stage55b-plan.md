# Stage 55b: per-module compile cache (implementation plan)

Status: design, not implemented. Binding inputs: `AGENTS.md`, `spec/decisions.md` "Stage 39b",
"Stage 54", "Stage 55a". Each phase below leaves `make check` (and `go test ./... -timeout 120s`)
green and is one commit. Until phase 9 the whole pipeline is behind `TSV_UNIT_CACHE=on`
(default `off`), so phases 1-8 change no default behavior.

## Owner decisions (2026-12-20)

1. DI and `tsv:events` programs fall back to the whole-program build in 55b; incremental
   build for them is stage 55c (re-run `diValidate` over all declarations at link time).
2. Programs that import a user `.tsvl` fall back to the whole-program build in 55b.

Everything else below is decided; reasons are given inline.

## Measured problem (verify before phase 1)

- Compiling one module as a `.tsvl` loads and checks the **source** of everything its
  signatures reach (`BuildLibrary` calls `LoadProgram`+`checkAll` on the whole closure). On
  `go run ./bench/genproject -lines 20000` (176 modules) the whole build is 0.61 s and
  `tsv build --lib` of the last module alone 1.4 s. One compile per unit is quadratic.
- `Program.Link` (`vm/link.go`) rebuilds `at`/`have`/`inst` maps from all of `dst` on every
  call; ~884 calls on the 100k project are quadratic. Std functions and generic instances are
  appended per library. Foreign stubs are never serialized (`Function.Stub`, `TypeInfo.Stub`,
  `Program.GlobalStubs` are memory-only), so a unit cannot refer to another unit.
- `generateDecls` (`compiler/library_decl.go`) refuses imports of non-std, non-relative
  modules and renames, keeps only std import lines and renames locals: fine for a shipped
  library, wrong for a unit that names types of other units.

## Design in one paragraph

A build compiles **one checker run per round**, never one per unit. Modules whose cached unit
is valid enter the round as their **unit declarations** (a `.d.tsv`-like text kept in the unit,
parsed in declaration mode, cheap); modules that must be compiled enter as **source**. The round
is compiled in *unit mode* (open world, one init function per module, class ids as
`LibClassMark`). The resulting program is **split** (`vm.Split`, the inverse of linking) into one
unit per compiled module; references to items of other units become entries of a **Foreign
table**. All units (cached and new) plus the std unit are then **linked in one linear pass**
(`vm.LinkUnits`) in the entry's import order, the module inits are **concatenated** into the
single entry function (exactly like today's `<module>` function), and the result is one `.tsvc`.
A cold build is the same pipeline with every module in round 1, so cold and warm outputs come
from the same code path.

## Unit mode compile (compiler side)

- `checkOpts.units bool` (implies `open: true`): devirtualization off (a dependent compiled
  later may override), class ids written as `vm.LibClassMark` (already done when `info.Open`).
- One init function per module: in `checkAll`, when `units`, each module gets its own
  `FuncDecl{Name: "$init", Pos.File: module}` with that module's top-level statements and its
  own `fnState` (instead of appending to the shared `ModuleName` function). `ModuleName` stays,
  empty, as `Entry` of the round program (ignored by the split). Nested functions declared at
  top level get the module's init as `Parent`.
- Ownership, returned by `compileUnits(mods, info) (*vm.Program, *vm.UnitMap, error)` in new
  `compiler/unitcompile.go`:
  ```go
  // vm/unitmap.go
  type UnitRef struct {
      Unit string // owning unit id = Module.Key; "@std" for every std module
      Key  string // symbol key, stable across builds: funcKeys() form "file:name",
                  // "file:Class", "file:name" for globals
      Copy bool   // no owner: generic instance, extension or checker helper; every unit
                  // that uses it carries a copy, LinkUnits dedups
  }
  type UnitMap struct {
      Funcs, Types, Globals []UnitRef // parallel to Program.Functions/Types/Globals
      Inits map[string]uint32         // unit id -> its $init function
  }
  ```
  Rules: a function's owner is the module of its declaration (`fn.Pos.File`), nested functions
  inherit the enclosing function's owner; generic instances (`Box3<string>.get`,
  `identity<number>`), extension functions and checker-synthesized helpers (names with `$`,
  `<`, lowering helpers) are `Copy`; a decl-mode (`Extern`) function is owned by its `Linked`
  unit; trait-default copies belong to the implementing class's unit. Types: classes by their
  file, generic class instances `Copy` with `Key = declaringFile:Box<number,…>` where type
  arguments are written with their own declaring file (two distinct `Box<number>` stay distinct),
  views and shapes `Copy` (no identity), std classes `@std`.
- `checkOpts.units` never changes diagnostics: on **any** compile error in the unit pipeline the
  build is redone by the plain whole-program path (`buildModules`) and *its* error is reported,
  so messages, files, lines and columns are exactly today's.

## Unit declarations (blocker 3)

`generateDecls(srcs, name, fieldType, varType, declOpts{unit: true})` for a single module:
- every import line of the module kept **verbatim** (relative, alias, named dependency, remote,
  `tsv:`), so names from other units resolve exactly as in the source; no refusal of
  renames/defaults in unit mode;
- no `/** */` (doc edits must not invalidate dependents; the editor reads sources), no local
  renaming;
- IR (generic functions/classes/methods, trait defaults, extensions) stored as
  `[]vm.IRItem{Line, Col uint32; Text string}` with the **original** start position; the loader
  re-materializes each item as `strings.Repeat("\n", Line-1) + strings.Repeat(" ", Col-1) + Text`
  parsed under the module's own `Name`, so stack traces and errors in instances compiled into
  dependents point at the real file and line (no lexer change);
- the decl module is parsed with the **source module's Key and Name** (declaration mode chosen
  by a parser flag `parseOpts.decl`, not by the `.d.tsv` file name), so `funcKeys`, import
  resolution and type identity are those of the source compile; `Extern`/`Linked = Key`;
  no `$init()` call is added (inits are concatenated at link).
- **Interface hash** `iface(M) = sha256(decl text, IR items incl. Line/Col, Std list)`.
  Known cost: an edit that moves lines above a generic/trait/extension body changes `iface` and
  recompiles importers (`ponytail:` upgrade path: store instance line tables relative to the
  item start and rebase at link with the owner's current start).

## Unit container: `.tsvl` version 4

`vm/library.go`: `LibVersion = 4`; `UnmarshalLibrary` reads 3 and 4 (published v3 packages keep
working; a v3 file has no Foreign table). New sections after `Generics`, before the image:
- `Foreign []ForeignRef{Kind byte (func|type|global); Index uint32 (local); Unit, Key string}`;
- `Copies []LibRef` (Key of each Copy function/type, for dedup);
- `IRItems` (above), `Init uint32` (the unit's init function, `^0` for none);
- `Funcs`/`Classes`/`Vars` keep their meaning, keyed by symbol `Key` for units.
Stub functions are serialized as a one-instruction body (`RET`); stub types keep their declared
layout (needed by `sameLayout`). `UnmarshalLibrary` restores `Stub`/`GlobalStubs` from `Foreign`
and refuses an index out of range or a Foreign entry on a non-stub. `tsv disasm` prints the
Foreign table. `spec/bytecode.md` "Compiled libraries" updated; the `.tsvc` bytecode version
does **not** change.

## Split (`vm/split.go`)

`func Split(p *Program, m *UnitMap, units []string) (map[string]*Library, error)` builds a unit
for each id in `units` (the round's source modules; decl modules produce nothing):
- roots: the unit's init, every function/type/global it owns, the `ClassMeta` of its classes;
- walk every included function's code with the operand table already in `link.go`
  (`operands`): a referenced item owned by the unit or `Copy` is included (and walked); one
  owned elsewhere becomes a local stub + Foreign entry `(Unit, Key)`; `@std` items become
  Foreign to `"@std"`;
- local tables (constants, vtypes, natives, files, types, functions, globals) are rebuilt in
  **first-reference order** of the walk, so a unit's bytes depend only on its code: the same
  module compiled cold or in a warm round yields **identical** unit bytes (tested, phase 5);
- `LibClassMark` constants are remapped to the local type index (still marked).

## Link (`vm/linkunits.go`, blocker 2)

`func LinkUnits(order []*Library) (*Program, error)`; `order` = std unit first, then units in
the loader's topological module order (entry last). One `unitLinker` holds **persistent** maps
for the whole link (never rebuilt per unit): `sym[unit+"\x00"+key] -> final index` per kind,
`copyFn[key] -> []final` , `copyType[key] -> final`, vtype/const/native/file pools.
- Imports point backwards (cycles are a load error), so every Foreign entry resolves when met;
  a missing one is `ErrStale` (the driver discards the unit and rebuilds, see fallbacks).
- Each stub is checked against its target with the existing `sameSignature`/`sameLayout`/global
  descriptor comparison: a stale-key bug becomes `ErrStale`, never a wrong program.
- Copies: types merge by key + `fingerprint` (identity: a `Box<number>` from two units is one
  class; differing fingerprints are an internal error); functions merge by key when the
  remapped code is equal, else are appended (functions have no identity).
- Std: std classes/globals of units resolve through Foreign to the std unit; the 39b
  name+layout merge stays only for `Program.Link` of user `.tsvl`.
- Inits: the inits are **concatenated** into one Entry function named like today's module
  function: each init's trailing `RET` dropped, absolute jump targets, handler ranges, line
  entries, hints and debug locals rebased by the code offset, local slots rebased by the sum of
  earlier `LocalCount`s (including `Upvalue{FromLocal}` of closures whose parent is an init).
  Result: top-level `await` in any module still runs in the entry (verifier rule unchanged),
  uncaught errors show a single `<module>` frame, as today. Slot total > 65535 → whole-program
  fallback.
- `FlagLibrary` cleared; `Program.Link` keeps its 39b/55a behavior for user `.tsvl` (refactor
  the shared operand remapping into helpers; no behavior change there).

## Std unit

Compiled standalone in unit mode from a synthetic entry importing exactly the std modules the
program uses (`compileStdUnit(stdKeys []string)`), owner `@std`, init = std top-level code in
today's order. Key: `sha256(toolchainID, sorted std keys, UsesAsync, UsesErrors)`. User units
never contain std code except `Copy` instances (`Map<string, number>.get`).

## Keys and rounds (`compiler/unitbuild.go`)

- `srcKey(M) = sha256(schema "55b-1", toolchainID (stage 54 binaryID), M.Key, sha256(source),
  resolved imports of M as (spec, target Key) pairs)`.
- Merkle interface closure: `ifc(M) = sha256(iface(M), ifc(D) for each direct non-std import D
  in import order)`. Transitive because a dependent can reach a class of C through B's
  declarations (field slots, method slots).
- `unitKey(M) = sha256(srcKey(M), ifc(D) for each direct import D)`.
- Algorithm (`BuildUnits(entry, opts) (*vm.Program, *UnitStats, error)`):
  1. load the module graph (phase 6: `LoadProgram`; phase 7: the index fast path);
  2. fallback check (below);
  3. walk in topological order: if every dep's `ifc` is known and `units/<unitKey>.unit` exists,
     reuse (record its `iface`); otherwise mark *dirty* and treat its `ifc` as unknown;
  4. round 1 = modules whose `srcKey` has no recorded unit (source or imports changed);
     everything else they reach enters as decl (latest unit). Compile, split, store each
     new unit under the key computed from the `ifc`s actually used;
  5. recompute keys in topological order; round 2 = every module whose key still has no unit
     (dependents of an interface change, plus round-1 modules compiled against a dep whose
     interface then changed), compiled **together** in one round. Two rounds always suffice:
     round 2 includes all remaining modules, dirty-to-dirty references are source-to-source;
  6. std unit (lookup or compile), `LinkUnits`, `Release` if `--release`, marshal; store the
     image in the stage-54 cache too and write the index.
- A body-only edit: round 1 = {M}, its `iface` unchanged, round 2 empty: dependents are not
  recompiled. An interface edit: round 2 = its transitive dependents.
- `UnitStats{Modules, Reused, Compiled, Rounds int; Load, Check, Codegen, Split, Link,
  Store time.Duration}` goes into `Timings` (`tsv build --timings` prints it).

## Fallback rules (whole-program build, stage 54 cache only)

Decided at load, by `unitEligible(mods) (bool, reason string)`; the reason is printed by
`--timings`:
- `TSV_UNIT_CACHE=off`, `--lib`, `tsv dev`, `tsv repl`, `tsv test`, debugger: never units
  (unchanged code paths);
- a user module imports `tsv:di` or `tsv:events` (question 1), or any `.tsvl` (question 2);
- fewer than `unitMinModules` user modules (default 16, set in phase 9 from measurement):
  the whole build is already fast;
- concatenated init slots would exceed 65535;
- at build time: any compile error, `ErrStale`, or a corrupt/unreadable unit → one retry as a
  cold unit build after deleting the offending unit; any further failure → whole-program
  build, whose error (if any) is the one reported.

## Cache layout (`.tsv-cache/`, same location and safety rules as stage 54)

```
.tsv-cache/
  <key>.tsvcache        stage 54 whole-program entries (unchanged, still looked up first)
  units/<unitKey>.unit  one unit: the .tsvl v4 bytes (has its own SHA-256 trailer), 0600
  units/std-<key>.unit  std unit
  index/<entryKey>.json per entry + options (entryKey = stage 54 key()): modules in topological
                        order with Key, sha256(source), srcKey, resolved imports, iface, ifc,
                        unitKey; the std key; the stage-54 cacheDeps of everything that is not a
                        module source (manifests, config, tsv.sum, negative probes, vendor/,
                        autoImport list)
```
Units are shared by every entry of the project (a key never contains the entry). Writes are
temp+rename; the 256 MiB LRU trim of stage 54 covers `units/` and `index/` (a reused unit is
touched); `tsv cache clean` removes both. A unit whose trailer fails is a miss and is
overwritten.

## Output identity

For an eligible program the `.tsvc` comes from `LinkUnits` whether the build was cold, warm or
`--no-cache` (`--no-cache` runs the same pipeline without reading or writing): the output
depends only on the sources. It is **behavior-equivalent, not byte-identical,** to today's
whole-program output (table order, no compile-time devirtualization). Cold-vs-warm outputs of
the same sources are byte-identical (unit bytes are canonical, phase 5 test).

## Budgets (100k lines: `go run ./bench/genproject -lines 100000 -out /tmp/proj`)

Same machine and session, 5 runs, report ranges against a stage-54 build of the same commit:
- cold `tsv build` ≤ 1.3× stage 54 cold (today 1.7-2.0 s → ≤ 2.6 s); peak RSS ≤ 1.2×;
- warm, body edit with unchanged line count in `helper{442}_0` of module 442 (half the
  program depends on it): ≤ 0.8 s and ≤ 40 % of cold; `Compiled == 1`, `Rounds == 1`;
- warm, interface edit (add a parameter to `helper442_0`): measured and reported, no target;
- no change: still the stage-54 hit (0.06-0.07 s);
- `tsv run` warm (hit or units): unchanged (unmarshal + `vm.Verify`);
- disk: report `units/` size after cold (expected ~1.2× the image).

## Phases

Each phase: code + tests + `make check`; spec/docs edits named in the phase.

1. **Unit-mode compile and ownership.** `checkOpts.units`, per-module `$init`,
   `vm.UnitMap`, `compileUnits` (`compiler/unitcompile.go`). Acceptance: every program in
   `examples/` (single and multi-file) and a 2k-line genproject compiles in unit mode;
   `TestUnitOwnership`: every function/type/global has an owner or `Copy`, every non-std
   module has exactly one init, instances are `Copy`; whole-program path untouched (suite
   green, no output change).
   *Phase 1 done (notes):* `compileUnits(mods)` runs the check itself (no `info` parameter).
   The round program is not verified: top-level `await` is legal only in the entry, which the
   link builds from the inits (phase 4). The empty `<module>` entry is owned by `vm.EntryUnit`
   (`"@entry"`); `Info.Inits` maps each init function (and `<module>`, key `""`) to its module key.
   Generic instances are recognized by `<` after the first character of the name; a type
   argument's declaring file is added to the class key only for class arguments (one level;
   a nested `Foo[]` argument is written without its file: `ponytail:` extend if two same-named
   classes ever meet there).
2. **Container v4 with Foreign table.** `vm/library.go` (v4 write, v3+v4 read, `ForeignRef`,
   `Copies`, `IRItems`, `Init`, stub body `RET`), disasm, `spec/bytecode.md`. Acceptance:
   marshal/unmarshal round trip with stubs of all three kinds; corrupt Foreign index refused;
   existing v3 test libraries still load; `TestEveryCompiledProgramVerifies` green.
   *Phase 2 done (notes):* `Copies` is `[]ForeignRef` with an empty `Unit` (it needs the kind;
   `LibRef` has none). `IRItem` fields are `u32`. `Library.Version` records the version read.
   `Marshal` fills the stub body (`RET`) of a foreign function and checks the references
   (`checkRefs`: index range, type 0, one `RET`, no repeats, `Init`); stubs are not detected
   for types and globals beyond the range check (the image has no marker for them).
   `tsv build --lib` now writes version 4 (empty unit sections).
3. **Split.** `vm/split.go`. Acceptance: `TestSplitExamples`: for each example, split the
   unit-mode program; every unit marshals, unmarshals, has only Foreign references to unit ids
   that precede it in module order (or `@std`), and the union of owned functions equals the
   program's non-copy functions; canonical-order test (splitting twice gives identical bytes).
   *Phase 3 done (notes):* `vm/split.go` (+ `vm/initcat.go`, `vm/remap.go`, `vm/schemamark.go`).
   Function 0 of a unit is its init (index 0 means "abstract" in a method table, so no method may
   sit there); the init is a joined function when the unit has several (`UnitMap.AllInits` lists
   every init, the standard modules share one unit) and an empty `RET` when it has none. Roots are
   walked in key order (types, globals, functions); stub types keep their layout (fields,
   method signatures, `FuncIndex 0`) and so cascade through field and signature types; stub
   functions keep name, params, async/gen, result and param types. `JSON.parse<R>` and row
   schemas embed type indices in a string constant (`"t":N`): unit mode ends each with `,"m":1}`
   (`Info.Units`), Split renumbers them to the unit's table, LinkUnits to the final one and drops
   the mark (text equals the whole build's). A union's members are sorted by new index.
4. **LinkUnits and init concatenation.** `vm/linkunits.go` (+ shared remap helpers out of
   `link.go`). The round trip `compile(units) → Split → LinkUnits` runs end to end, the std
   unit still split from the same program. Acceptance: `TestUnitRoundTrip` (in `cli`, like the
   e2e example tests): for every `examples/` program and genproject `-lines 5000`, stdout,
   stderr and exit code of the linked program equal the whole-program build's, including
   uncaught-error traces and top-level `await` (`examples/concurrency.tsv`); `vm.Verify`
   passes on every linked program; `Program.Link` tests unchanged.
   Measure: link time on the 100k project is linear (time 25k/50k/100k, ratio ≤ 2.3 per
   doubling).
   *Phase 4 done (notes):* `vm/linkunits.go`; `compiler.BuildFileUnits` (exported for the test,
   phase 6 builds on `linkUnits`). `Link` and `LinkUnits` share the `linker` (the dedup maps of
   files, constants, natives and descriptors persist across units). Deviations: a Copy function
   that meets an earlier one of the same key is merged and must be `reflect.DeepEqual` to it,
   otherwise the link fails (it cannot append a second one after the callers were rewritten);
   copy classes are compared by a fingerprint that lists a union's members in text order (the
   numbering differs per unit); the entry function is function 0, like the whole build's
   `<module>`. Stub layout or signature mismatches and missing symbols are `ErrStale`.
   Measured (genproject, GC off, link only): 25k/50k/100k lines = 0.13/0.43/1.64 s, linear in the
   total size of the units, which is itself quadratic there: `Box<k>` holds a `Box<k-1><number>`
   field, so every unit copies the whole chain of instances below the ones it imports (types
   per unit 125 -> 457 from 25k to 100k lines). Real projects with shallow generic chains do not
   grow like this; decide in phase 6/9 whether a copy that is only reached through a field type
   should be carried at all.
5. **Unit declarations and decl-mode rounds.** `generateDecls` unit mode, parser `decl` flag,
   loader hook `loader.unitDecl func(key string) (*vm.Library, bool)` that parses a unit's decl
   + IR items under the module's Key/Name, `iface`. `compileStdUnit`. Acceptance:
   `TestUnitDeclEquivalence`: for each multi-module example and genproject `-lines 3000`, for
   each module M: compile round {M} with every dependency as its cold unit's declarations →
   the split unit of M is **byte-identical** to M's unit from the cold split, and linking it with
   the other cold units gives the same output. This is the leak detector (anything a unit
   learns from a dependency's body that is not in its declarations fails here). Also
   `TestUnitDeclPositions`: a runtime error inside a generic instance compiled from IR reports
   the declaring file and line.
   *Phase 5 done (notes):* `compiler/unitdecl.go` (`compileRound`, `unitRound.decls`,
   `parseUnit`, `compileStdUnit`, `roundOf`), `generateUnitDecls` in `library_decl.go`,
   `parseDecl` (declaration mode by flag). Deviations: (1) the decl text is **placed**: every item
   starts on the line and column it has in the source (a `posWriter` pads with newlines/spaces;
   class members are joined on one line, no docs), because a stub class keeps `TypeInfo.Line`
   and a generic body keeps its columns; the IR items carry the original start `Line/Col` and are
   re-materialized by padding (a non-generic class's generic method is wrapped as `class N {` on
   the line before). No renaming of locals and comments are blanked, not cut, in unit mode.
   (2) Imports of the module are kept verbatim, internal exports kept (`export internal`),
   `export default <decl>` supported, re-exports of imported names written as export clauses;
   a generic method on line 1 or an `export internal` under another name is an error (the driver
   falls back). (3) Program-wide facts a round cannot see are parameters of it: `async`
   (`checkOpts.async`; every loop yields) and the standard set; they must be in every unit key
   and in the index. Globals of the last module of a round are prefixed like any other in unit
   mode (`checker.units`). (4) A stub function keeps only its parameters (`LocalCount =
   ParamCount`, params' `LocalTypes`). (5) The standard unit is always `compileStdUnit` (also in
   `linkUnits`): its module order is canonical (sorted), not the program's. (6) `noStubs` is off
   in unit mode. Tests: `TestUnitDeclEquivalence` (all `examples/` + `bench/` programs and a
   2000-line genproject), `TestUnitDeclLink`, `TestUnitDeclPositions`.
6. **Driver and unit cache (behind `TSV_UNIT_CACHE=on`).** `compiler/unitbuild.go`
   (`BuildUnits`, keys, rounds, fallbacks, error retry), `compiler/unitcache.go` (layout,
   store, lookup, trim integration), hook in `BuildCache.Build` after the stage-54 miss and
   in the `--no-cache` path, `Timings` fields, `cli/cache.go` clean. Acceptance
   (`compiler/unitbuild_test.go`, temp projects): cold → `Compiled == n`; body edit →
   `Compiled == 1, Rounds == 1`; interface edit → dependents recompiled, `Rounds == 2`; new
   file shadowing a resolution (negative probe), deleted module, changed `tsv.config.json`
   alias, autoImport list change → correct rebuild; edit introducing a type error → message
   equal to `--no-cache` whole build; tampered unit → rebuilt, same output; DI program and
   `.tsvl` importer → whole build with reason; output after every scenario equals a fresh
   cold build byte for byte. Measure all budgets (expected: warm misses the 0.8 s target
   because every source is still parsed).
   *Phase 6 done (notes):* `compiler/unitbuild.go` (driver, keys, index, fallbacks; one file instead of
   `unitcache.go`), `unitdecl.go` (`carryFunc`, parallel reads, background tokenization), hook in
   `BuildCache.Build` (`unitsOrWhole`) and `BuildUncached` for `--no-cache`, `--timings` line. Index
   per entry: `index/<c.key(entry)>.json`. Any error or unresolvable stub -> one cold retry -> whole
   build (`Timings.Units.Fallback`). **Quadratic size fix** (the plan did not foresee it): (a) a
   Copy that a unit already carried by a transitive import is a Foreign of the later units
   (`vm.Carry`, `Split(..., carry)`, `LinkUnits` falls back to the copy tables); (b) foreign class
   stubs keep only shape (counts, slots, super) and `ForeignRef.Check` = `vm.LayoutDigest`, compared
   at link instead of the full layout (`.tsvl` v4 Foreign gained `Check`, no version bump, dev-only).
   Units on the 100k-line genproject: 178 MB -> 22 MB. Not covered: a reused unit whose carrier no
   longer carries a copy is found by `ErrStale` at link (-> cold retry), not by a pre-check; the
   output after a copy-set change is valid but may not be byte-identical to a cold build.
   **Measured** (100k lines, noisy machine): stage-54 cold ~1.98 s / 712 MB RSS; units cold ~2.65 s /
   935 MB (1.34x, 1.31x: budgets 1.3x / 1.2x NOT met); body edit 884/885 reused, 1 round, ~1.6 s
   build (budget 0.8 s NOT met: all sources are still parsed (~0.8 s) and 884 units unmarshaled;
   needs the phase 7 index fast path); interface edit of a mid-chain module: 443 recompiled, 2
   rounds, ~2.9 s; no-op: stage-54 hit ~0.07 s. `units/` = 22 MB. Tests: `TestUnitBuildScenarios`,
   `TestUnitBuildResolution`, `TestUnitBuildErrorsAndFallbacks`, `TestUnitBuildCompiledLibrary`,
   `TestUnitConcurrentRounds`.
7. **Index fast path.** Warm load from `index/<entryKey>.json`: validate the non-source
   cacheDeps (reuse stage 54 `cacheMeta.valid`), hash every module source, parse only
   changed modules; if a changed module's resolved imports differ, or any validation fails,
   fall back to full `LoadProgram` (still reusing units by key). Acceptance: the phase 6
   scenarios rerun through the index path (same assertions) plus "edit adds an import" →
   full load; warm body-edit budget met (≤ 0.8 s, ≤ 40 % of cold); otherwise profile and fix
   before phase 9 (likely suspects: unit unmarshal → parallel `UnmarshalLibrary`, decl parse).
   *Phase 7 done (notes):* the index (schema `55b-2`) keeps what the last build read
   (`Meta`, the stage 54 dependency list), the context hash, the standard-module set and the
   async/errors facts, and per module its file, `Shape` (hash of its resolved imports, deps
   and async/errors flags) and user deps. `fastUnits`: `cacheMeta.changes` hashes the
   recorded files; if only module sources differ (and the manifests, probes, autoImport list
   are as before) the changed modules are the `need` set and the program is **never loaded
   in full**: the one reload of `compileSet` parses the changed modules and reads every other
   one from its unit's declarations. After that round `checkFast` requires each changed
   module's `Shape` to be the recorded one (an edit that adds or drops an import, or flips
   async/errors, is not fast: full load, same answer) and gives it its source key. Any error
   in the fast build falls back to the full path. `linkProgram` is now `linkPlan.link` over
   `umod` records (key, name, deps), not loaded modules; the syntax trees are freed before
   the link (`lightMods`). `UnitStats.Fast`, `Read` and `--timings` show it. Index per
   build also stores `Meta` only when every module has a file path.
8. **Link-time devirtualization (conditional).** Compare runtime of a multi-module
   method-heavy program (add `bench/genproject -calls` mode or a `bench/virtual/` project)
   built whole vs units. If units are > 3 % slower: `vm/devirt.go` on the linked program
   (closed world): `INVOKE_VIRTUAL C, slot` where no subclass of C overrides the slot and the
   method is concrete → `CALL f, argc+1`; code shrinks by 2 bytes, so jumps, handlers, lines,
   hints and debug locals are rebased with the same offset-remap helper as the init
   concatenation. No opcode or bytecode-version change. Acceptance: round-trip suite still
   equal; benchmark within 3 %; Verify passes. If ≤ 3 %, record the numbers in
   `spec/decisions.md` and skip.
9. **On by default, docs.** `TSV_UNIT_CACHE` default `auto` (eligible programs), set
   `unitMinModules` from a crossover measurement (smallest module count where the unit
   pipeline is not slower cold), `spec/decisions.md` "Stage 55b" (decisions above, measured
   table, limits), `docs/` build/cache page, `AGENTS.md` roadmap line 55 and command list
   (`TSV_UNIT_CACHE`, `--timings` unit fields). Acceptance: full suite with default `auto`;
   `make examples`; budgets table filled; delete this plan file or mark it done.

## Known limits (to record in decisions.md)

- DI/events and `.tsvl` importers: whole-program build (questions 1-2).
- Line shifts above a generic/trait/extension body recompile importers (see "Unit
  declarations").
- Output differs in bytes from a 54-style whole-program build; equivalent behavior.
- Clean-module sources are re-hashed on every build (fast); a symlink retarget without content
  change is not seen (as in stage 54).
