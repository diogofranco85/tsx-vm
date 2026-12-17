# Intl

ECMA-402 for TSX-VM. The decisions are in `spec/decisions.md` ("Intl"); this file says how it works.

## Layers

```
stdlib/modules/intl.tsv    the classes and option interfaces, the extension methods (TSX-VM)
vm/intl.go                 natives "Intl.*": convert values, map errors, read LANG/TZ
vm/intl/                   the engine: no VM types, plain Go, tested alone
vm/intl/data.json.gz       CLDR data of the eleven locales (generated)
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
language x/text has a collation for.

## Patterns

Dates use CLDR patterns: the data has, per locale, the patterns of every skeleton of year, month,
weekday and day (`yMMMd`, `EEEEyMMMMd`...), of hour, minute and second in the 12- and 24-hour
forms (also with a zone and with a weekday), the date and time styles, and the glue between date
and time by month width. `ResolveDateTimeFormat` chooses one pattern; `format` interprets it
(`y M L d E c G a h H K k m s S z`). Numbers use the symbols, the percent, currency, accounting
and unit patterns and the compact rows (divisor, pattern per plural category, the pattern of
exactly one) of the data; `decimal.go` rounds on digit strings with the nine ECMA-402 rounding
modes, so `1.005` and `1e21` format as ICU does.

## Not here

See the "Not supported" and "Simplified" rows of `spec/decisions.md`.
