# `Seq<T>` and `AsyncSeq<T>` (stage 47)

Library `tsv:seq` (`stdlib/modules/seq.tsv`), written in TSX-VM. No bytecode change. `Seq`, `AsyncSeq`
and the identifier `seq` load the module without an import; `Grouping` and `OrderedSeq` are imports.

## 1. Form

`class Seq<T>` holds an `Iterable<T>` and asks it for a new iterator on every walk. Nothing runs until a
terminal (`toArray`, `count`, `first`, `for...of`) pulls, a Seq can be walked many times, and each walk
runs the pipeline again. Every lazy stage is a generator function, so leaving early (`break`, `take`,
`first`) closes the source. `new Seq<T>(iterable?)` is empty without an argument.

An array is not an `Iterable<T>` here, so the entries for arrays are `xs.seq()`, `Seq.of(...)` and
`Seq.fromArray(xs)`.

| Entry | Meaning |
|---|---|
| `Seq.from(it)`, `new Seq<T>(it)` | wrap an `Iterable<T>` (Set, generator, another Seq) |
| `Seq.of(...xs)`, `Seq.fromArray(xs)` | from values / an array |
| `Seq.range(start, count)`, `Seq.repeat(x, n)` | numbers / repetition |
| `Seq.generate(fn)` | infinite: `fn(0)`, `fn(1)`... |
| `xs.seq()` | extension on `T[]`, `Iterable<T>` (Set, Map as `[K, V]`), `string` (characters), `AsyncIterable<T>` (an `AsyncSeq`) |

## 2. Operators

Callbacks take the element only (use `withIndex()` for an index). The LINQ names are aliases.

| Group | Methods |
|---|---|
| Lazy | `map`, `filter`, `flatMap` (callback returns an array), `flatMapSeq` (returns a Seq), `take`, `skip`, `takeWhile`, `skipWhile`, `distinct`, `distinctBy`, `concat`, `zip`, `chunk(n)`, `window(n)`, `withIndex()` |
| Buffered | `orderBy`, `orderByDescending` (then `thenBy`, `thenByDescending`; stable), `groupBy` (`Seq<Grouping<K, T>>`, first-seen order), `reverse`, `innerJoin`, `groupJoin` |
| Terminals | `toArray`, `toMap(k, v)`, `toSet`, `first`/`last`/`single` (throw `RangeError` on none), `firstOrNull`, `lastOrNull`, `find`, `firstOrDefault(d)`, `count`, `some`, `every`, `includes`, `forEach`, `reduce(fn, init)`, `join(sep)`, `sumBy`, `averageBy`, `minBy`, `maxBy` |
| Numbers (`Seq<number>`) | `sum()`, `average()`, `min()`, `max()` |
| LINQ aliases | `where`=`filter`, `select`=`map`, `selectMany`=`flatMap`, `aggregate`=`reduce`, `any`=`some`, `all`=`every` |

`chunk`, `window`, `withIndex`, `join`, `sum`, `average`, `min` and `max` are extensions (a method
`chunk(): Seq<T[]>` would lay out `Seq<T[]>`, `Seq<T[][]>`... without end; `sum` needs `T = number`).
`distinct`, `distinctBy`, `groupBy`, `includes`, `toSet` and `toMap` compare as `Map` keys, so records
(stage 46) compare by value. Keys of `orderBy` compare with `<`/`>`.

## 3. `AsyncSeq<T>`

Over `AsyncIterable<T>` (`AsyncSeq.from`, `new AsyncSeq<T>(it)`, `.seq()` on an async generator,
a `Channel<T>` or a `ChannelReader<T>`, `seq.toAsync()`). Lazy: `map`, `mapAsync`, `mapConcurrent(n, fn)`,
`filter`, `filterAsync`, `flatMap`, `take`, `skip`, `takeWhile`, `skipWhile`, `distinct`, `distinctBy`,
`concat`, `chunk`, `withIndex`. Terminals return a `Promise`: `toArray`, `toSet`, `toMap`, `first`,
`firstOrNull`, `find`, `count`, `some`, `every`, `forEach`, `forEachAsync`, `reduce`, `sumBy`, `join`.
The LINQ aliases exist as well.

`mapConcurrent(n, fn)` keeps at most `n` calls of `fn` started and not yet yielded, and yields in source
order. A failure is thrown when its result is reached; calls already started are not cancelled.

## 4. Generic statics

The module relies on stage 47's rule that a generic class may declare `static` methods (`Seq.of<U>`,
`Channel.bounded<T>`); see `spec/types.md` section 6.
