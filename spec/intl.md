# Intl

ECMA-402 for TSX-VM. The decisions are in `spec/decisions.md` ("Intl"); this file says how it works.

## Layers

```
stdlib/modules/intl.tsv    the classes and option interfaces, the extension methods (TSX-VM)
vm/intl.go                 natives "Intl.*": convert values, map errors, read LANG/TZ
vm/intl/                   the engine: no VM types, plain Go, tested alone
vm/intl/data.json.gz       CLDR data of the eleven locales (generated), with the flexible day periods
vm/intl/names.json.gz      time zone names per locale (`node gen/gen.js names`)
vm/intl/info.json.gz       Intl.Locale get* data per region and language (`gen/info.js`)
vm/intl/ucol/              the collator: x/text's CLDR 23 tables, compressed (`gen/collate.go`)
vm/intl/gen/gen.js         the generator (full-ICU Node); gen/cases.js records the test cases
```

`intl.tsv` is linked when a program writes `Intl`, `toLocaleString`, `toLocaleDateString`,
`toLocaleTimeString`, `localeCompare`, `toLocaleUpperCase` or `toLocaleLowerCase`
(`compiler/parser_module.go`, `stdNames`). The checker binds its exports under the prefix
`Intl.` and its `extension` methods unprefixed (`bindIntl` in `compiler/check_module.go`).

## The spec string

A constructor sends the locales and the options to `Intl.<kind>Resolve` as `string[]` (`k, v, k, v`;
numbers and booleans as text). The host negotiates the locale, validates every option like
ECMA-402's `GetOption` (a `RangeError` or `TypeError` with Node's message) and returns the
resolved options as one string (`k\x1fv\x1f...`; keys starting with `$` are internal). The class
keeps it and passes it to every call; `Intl.options(spec)` gives the pairs back for
`resolvedOptions()`. Formatters are decoded once per spec and cached.

## Locale negotiation

`vm/intl/locale.go`. The first requested tag whose language is supported wins; the result keeps
the region when it is one of the data's (en: US GB; pt: BR PT; es: ES; fr: FR; de: DE; it: IT;
ja: JP; zh: CN) and an explicit script when it matches (`zh-Hant` does not). Otherwise the
default locale, then `en-US`. `-u-` keywords: `hc`, `kn`, `kf`, `co` are honoured and echoed in
`resolvedOptions().locale`; `ca` and `nu` are ignored. `Collator` additionally accepts every
language the collation tables have a tailoring for.

## Patterns

Dates use CLDR patterns: the data has, per locale, the patterns of every skeleton of year, month,
weekday and day (`yMMMd`, `EEEEyMMMMd`...), of hour, minute and second in the 12- and 24-hour
forms (also with a zone and with a weekday), the date and time styles, and the glue between date
and time by month width. `ResolveDateTimeFormat` chooses one pattern; `format` interprets it
(`y M L d E c G a h H K k m s S z`). Numbers use the symbols, the percent, currency, accounting
and unit patterns and the compact rows (divisor, pattern per plural category, the pattern of
exactly one) of the data; `decimal.go` rounds on digit strings with the nine ECMA-402 rounding
modes, so `1.005` and `1e21` format as ICU does.

## Day periods, zone names, Locale info, collation

- `dayPeriod` needs a 12-hour pattern: the data has the `Bh`, `Bhm`, `Bhms` (+ `z`, + weekday)
  patterns and, per width, the runs of the day by minute plus the periods of one exact time (noon).
  The time is cut to the fields the pattern shows before the lookup. Only 12-hour clocks use it.
- `timeZoneName` reads `names.json.gz`: per locale, name sets (long, short, long generic, short
  generic; standard and daylight) shared by zones; an empty name falls back to `GMT+h[:mm]`.
  The daylight variant is chosen when the offset is above the zone's standard offset of 2026.
- `Locale.get*` read `info.json.gz` through `LocaleInfo` (`info.go`): calendars and week info by the
  likely region, collations by language (and script), hour cycle and numbering by region when the tag
  has one, else by language; `-u-` keywords win; time zones need an explicit region.
- Collation: `ucol` is `golang.org/x/text/collate` and `internal/colltab` (BSD) without the 4 MB of
  Go source tables; `data.bin.gz` holds the same arrays (`go generate ./vm/intl/ucol`), so results
  are those of x/text (CLDR 23, Unicode 6.2). `TestMatchesXText` compares both packages.

## Not here

See the "Not supported" and "Simplified" rows of `spec/decisions.md`.
