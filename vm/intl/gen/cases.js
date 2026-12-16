// cases.js writes testdata/cases.json: what a full-ICU Node prints for the
// calls below, which intl_test.go compares with the Go engine
// (`node gen/cases.js > testdata/cases.json`).
"use strict";
const LOCALES = ["en", "en-US", "en-GB", "pt-BR", "pt-PT", "es", "fr", "de", "it", "ja", "zh", "ru"];
const cases = [];
const enc = (x) => (typeof x === "number" && (!Number.isFinite(x) || Object.is(x, -0)) ? { num: Object.is(x, -0) ? "-0" : String(x) } : x);
const add = (api, locale, options, input, extra) => {
  if (api === "dtf" || api === "dtfp" || api === "dtfr") options = Object.assign({ timeZone: "UTC" }, options);
  let got;
  try {
    got = run(api, locale, options, input, extra);
  } catch (e) {
    got = { error: e.constructor.name };
  }
  cases.push({ api, locale, options, input: enc(input), extra, got });
};
function run(api, locale, options, input, extra) {
  switch (api) {
    case "nf": return new Intl.NumberFormat(locale, options).format(typeof input === "string" ? BigInt(input) : input);
    case "nfp": return new Intl.NumberFormat(locale, options).formatToParts(typeof input === "string" ? BigInt(input) : input).map((p) => p.type + ":" + p.value);
    case "dtf": return new Intl.DateTimeFormat(locale, options).format(input);
    case "dtfp": return new Intl.DateTimeFormat(locale, options).formatToParts(input).map((p) => p.type + ":" + p.value.replace(/\u202f/g, " "));
    case "dtfr": { const r = new Intl.DateTimeFormat(locale, options).resolvedOptions(); return r; }
    case "col": return new Intl.Collator(locale, options).compare(input[0], input[1]);
    case "pr": return new Intl.PluralRules(locale, options).select(input);
    case "prc": return new Intl.PluralRules(locale, options).resolvedOptions().pluralCategories;
    case "rtf": return new Intl.RelativeTimeFormat(locale, options).format(input, extra);
    case "lf": return new Intl.ListFormat(locale, options).format(input);
    case "dn": return new Intl.DisplayNames(locale, options).of(input);
    case "seg": return [...new Intl.Segmenter(locale, options).segment(input)].map((s) => s.segment + (s.isWordLike === undefined ? "" : s.isWordLike ? "+" : "-"));
    case "nfr": return new Intl.NumberFormat(locale, options).resolvedOptions();
  }
}
const T = (y, mo, d, h = 0, mi = 0, s = 0, ms = 0) => Date.UTC(y, mo - 1, d, h, mi, s, ms);
const dates = [T(2026, 12, 16, 15, 30, 45, 123), T(2001, 2, 3, 3, 5, 7), T(2024, 7, 4, 0, 0, 0), T(2024, 1, 31, 12, 0, 0), T(1999, 12, 31, 23, 59, 59)];

for (const L of LOCALES) {
  // numbers
  const nums = [0, 1, -1, 0.5, 1234.5, 1234567.891, -9876.54321, 1e21, 0.000123, 999999, 12345678901, NaN, Infinity, -0, 1.005, 2.5, 100, 1e-7];
  const nopts = [
    undefined, { style: "percent" }, { style: "percent", minimumFractionDigits: 1 },
    { style: "currency", currency: "USD" }, { style: "currency", currency: "EUR" }, { style: "currency", currency: "JPY" },
    { style: "currency", currency: "BRL" }, { style: "currency", currency: "GBP", currencyDisplay: "code" },
    { style: "currency", currency: "USD", currencyDisplay: "name" }, { style: "currency", currency: "USD", currencySign: "accounting" },
    { style: "currency", currency: "CAD", currencyDisplay: "narrowSymbol" },
    { minimumFractionDigits: 2 }, { maximumFractionDigits: 0 }, { maximumSignificantDigits: 3 }, { minimumSignificantDigits: 5 },
    { minimumIntegerDigits: 4 }, { useGrouping: false }, { useGrouping: "min2" }, { useGrouping: "always" },
    { notation: "compact" }, { notation: "compact", compactDisplay: "long" }, { notation: "scientific" }, { notation: "engineering" },
    { signDisplay: "always" }, { signDisplay: "exceptZero" }, { signDisplay: "never" }, { signDisplay: "negative" },
    { roundingMode: "floor", maximumFractionDigits: 1 }, { roundingMode: "halfEven", maximumFractionDigits: 0 }, { trailingZeroDisplay: "stripIfInteger", minimumFractionDigits: 2 },
    { style: "unit", unit: "kilometer" }, { style: "unit", unit: "kilometer-per-hour", unitDisplay: "long" }, { style: "unit", unit: "celsius", unitDisplay: "narrow" },
    { style: "unit", unit: "byte", unitDisplay: "long" }, { style: "unit", unit: "percent" }, { style: "unit", unit: "liter", unitDisplay: "long" },
  ];
  for (const o of nopts) for (const n of nums) add("nf", L, o, n);
  for (const o of [undefined, { style: "currency", currency: "USD" }, { notation: "compact" }, { style: "percent" }, { notation: "scientific" }, { style: "unit", unit: "meter", unitDisplay: "long" }])
    for (const n of [1234567.891, -0.5, NaN]) add("nfp", L, o, n);
  for (const b of ["0", "12345678901234567890", "-42"]) { add("nf", L, undefined, b); add("nf", L, { style: "currency", currency: "EUR" }, b); }
  add("nfr", L, { style: "currency", currency: "usd" });
  add("nfr", L, { notation: "compact" });
  add("nfr", L, undefined);
  // dates
  const dopts = [
    undefined, { timeZone: "UTC" },
    { dateStyle: "full", timeZone: "UTC" }, { dateStyle: "long", timeZone: "UTC" }, { dateStyle: "medium", timeZone: "UTC" }, { dateStyle: "short", timeZone: "UTC" },
    { timeStyle: "full", timeZone: "UTC" }, { timeStyle: "long", timeZone: "UTC" }, { timeStyle: "medium", timeZone: "UTC" }, { timeStyle: "short", timeZone: "UTC" },
    { dateStyle: "full", timeStyle: "long", timeZone: "UTC" }, { dateStyle: "long", timeStyle: "short", timeZone: "UTC" }, { dateStyle: "medium", timeStyle: "medium", timeZone: "UTC" }, { dateStyle: "short", timeStyle: "short", timeZone: "UTC" },
    { year: "numeric", month: "long", day: "numeric", timeZone: "UTC" }, { year: "numeric", month: "short", day: "numeric", timeZone: "UTC" },
    { year: "numeric", month: "2-digit", day: "2-digit", timeZone: "UTC" }, { year: "2-digit", month: "numeric", day: "numeric", timeZone: "UTC" },
    { weekday: "long", year: "numeric", month: "long", day: "numeric", timeZone: "UTC" }, { weekday: "short", month: "short", day: "numeric", timeZone: "UTC" },
    { month: "long", timeZone: "UTC" }, { month: "short", timeZone: "UTC" }, { month: "narrow", timeZone: "UTC" }, { year: "numeric", month: "long", timeZone: "UTC" },
    { weekday: "long", timeZone: "UTC" }, { weekday: "short", timeZone: "UTC" }, { year: "numeric", timeZone: "UTC" }, { day: "numeric", timeZone: "UTC" },
    { month: "numeric", day: "numeric", timeZone: "UTC" }, { month: "long", day: "numeric", timeZone: "UTC" },
    { hour: "numeric", minute: "numeric", timeZone: "UTC" }, { hour: "2-digit", minute: "2-digit", timeZone: "UTC" }, { hour: "numeric", timeZone: "UTC" },
    { hour: "numeric", minute: "numeric", second: "numeric", timeZone: "UTC" }, { hour: "numeric", minute: "numeric", hour12: true, timeZone: "UTC" },
    { hour: "numeric", minute: "numeric", hour12: false, timeZone: "UTC" }, { hour: "numeric", minute: "numeric", hourCycle: "h23", timeZone: "UTC" },
    { hour: "numeric", minute: "numeric", second: "numeric", fractionalSecondDigits: 3, timeZone: "UTC" },
    { minute: "2-digit", second: "2-digit", timeZone: "UTC" },
    { year: "numeric", month: "long", day: "numeric", hour: "numeric", minute: "numeric", timeZone: "UTC" },
    { year: "numeric", month: "short", day: "numeric", hour: "numeric", minute: "numeric", timeZone: "UTC" },
    { year: "numeric", month: "numeric", day: "numeric", hour: "numeric", minute: "numeric", second: "numeric", timeZone: "UTC" },
    { weekday: "long", year: "numeric", month: "long", day: "numeric", hour: "numeric", minute: "numeric", timeZone: "UTC" },
    { era: "short", year: "numeric", month: "numeric", day: "numeric", timeZone: "UTC" },
    { timeZone: "America/Sao_Paulo", dateStyle: "short", timeStyle: "short" }, { timeZone: "Asia/Tokyo", hour: "numeric", minute: "numeric" },
    { timeZone: "America/New_York", hour: "numeric", timeZoneName: "short" }, { timeZone: "Europe/Paris", hour: "numeric", minute: "numeric", timeZoneName: "short" },
    { timeZone: "UTC", hour: "numeric", timeZoneName: "short" }, { timeZone: "+05:30", hour: "numeric", minute: "numeric", timeZoneName: "short" },
    { timeZone: "Asia/Kolkata", hour: "numeric", minute: "numeric", timeZoneName: "longOffset" },
  ];
  for (const o of dopts) for (const d of dates) add("dtf", L, o, d);
  for (const o of [undefined, { dateStyle: "full", timeStyle: "short", timeZone: "UTC" }, { weekday: "long", hour: "numeric", minute: "numeric", timeZone: "UTC" }]) add("dtfp", L, o, dates[0]);
  for (const o of [undefined, { dateStyle: "short" }, { hour: "numeric", hour12: false }, { month: "long", day: "numeric", hourCycle: "h12" }, { timeStyle: "short" }]) add("dtfr", L, o);
  // collation
  const words = [["a", "b"], ["a", "A"], ["é", "f"], ["e", "é"], ["z", "ä"], ["ä", "z"], ["10", "2"], ["résumé", "resume"], ["Apple", "apple"], ["ñ", "o"], ["a b", "ab"], ["こ", "さ"], ["б", "а"], ["ß", "ss"]];
  for (const o of [undefined, { sensitivity: "base" }, { sensitivity: "accent" }, { sensitivity: "case" }, { numeric: true }, { caseFirst: "upper" }, { ignorePunctuation: true }])
    for (const w of words) add("col", L, o, w);
  // plural
  for (const o of [undefined, { type: "ordinal" }, { minimumFractionDigits: 1 }])
    for (const n of [0, 1, 2, 3, 4, 5, 7, 11, 12, 13, 21, 22, 23, 100, 101, 1.5, 0.5, 1000000, 2.0, 0.1])
      add("pr", L, o, n);
  add("prc", L, undefined); add("prc", L, { type: "ordinal" });
  // relative time
  for (const o of [undefined, { numeric: "auto" }, { style: "short" }, { style: "narrow", numeric: "auto" }])
    for (const u of ["second", "minute", "hour", "day", "week", "month", "quarter", "year", "days"])
      for (const v of [-2, -1, 0, 1, 2, 3, 5.5, -1.5, 21, 1000])
        add("rtf", L, o, v, u);
  // lists
  for (const o of [undefined, { type: "disjunction" }, { type: "unit" }, { style: "short" }, { style: "narrow", type: "unit" }])
    for (const l of [[], ["a"], ["a", "b"], ["a", "b", "c"], ["a", "b", "c", "d"], ["hielo", "iglesia"], ["siete", "ocho"], ["uno", "otoño", "hola"]]) add("lf", L, o, l);
}
for (const L of ["en", "pt-BR", "ja", "ru", "de"]) {
  for (const [t, codes] of [["region", ["BR", "US", "JP", "DE", "xx", "419"]], ["script", ["Latn", "Cyrl", "Hans"]], ["currency", ["USD", "EUR", "BRL", "JPY"]], ["language", ["en", "pt", "ja", "zh", "ru", "de"]]])
    for (const c of codes) add("dn", L, { type: t }, c);
}
for (const [gran, text] of [["grapheme", "éa🇧🇷👨‍👩‍👧x"], ["grapheme", "한국어"], ["word", "Hello, world! It's 3.14 o'clock."], ["word", "foo_bar baz  qux\nnext"], ["sentence", "Hello world. How are you? I'm fine! Dr. Smith is here. U.S.A. rocks."], ["sentence", "One.\nTwo.  Three"]])
  add("seg", "en", { granularity: gran }, text);
process.stdout.write(JSON.stringify(cases));
