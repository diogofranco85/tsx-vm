// `node gen.js names` writes the time zone names instead (names.json.gz, see ../zonenames.go).
// gen.js derives the locale data of tsv:intl from the CLDR data behind a
// full-ICU Node (`node gen.js | gzip -9n > ../data.json.gz`, see ../intl.go).
// It probes Intl and writes patterns, symbols and names for the supported
// locales as JSON; it needs no network. The data is the output of ICU
// (CLDR), so the Go side only interprets patterns.
"use strict";
const LOCALES = ["en", "en-GB", "pt", "pt-PT", "es", "fr", "de", "it", "ja", "zh", "ru"];
const CURRENCIES = ["USD","EUR","GBP","JPY","CNY","BRL","INR","RUB","KRW","CHF","CAD","AUD","MXN","SEK","NOK","DKK","PLN","TRY","ZAR","ARS","CLP","COP","PEN","NZD","SGD","HKD","TWD","THB","IDR","MYR","PHP","VND","ILS","AED","SAR","EGP","NGN","UAH","CZK","HUF","RON","BHD","KWD"];
const UNITS = ["acre","bit","byte","celsius","centimeter","day","degree","fahrenheit","fluid-ounce","foot","gallon","gigabit","gigabyte","gram","hectare","hour","inch","kilobit","kilobyte","kilogram","kilometer","liter","megabit","megabyte","meter","microsecond","mile","mile-scandinavian","milliliter","millimeter","millisecond","minute","month","nanosecond","ounce","percent","petabyte","pound","second","stone","terabit","terabyte","week","yard","year",
  "kilometer-per-hour","mile-per-hour","meter-per-second","liter-per-kilometer","mile-per-gallon","kilobyte-per-second","megabyte-per-second","gigabyte-per-second"];
const NUMCH = new Set(["integer", "group", "decimal", "fraction"]);

function sampleCats(L) {
  // 1.5 first: some locales put 1.5 in "one" where English does not
  const cats = new Intl.PluralRules(L).resolvedOptions().pluralCategories;
  const pr = new Intl.PluralRules(L);
  const out = {};
  for (const c of cats) {
    for (const n of [1.5, 1, 2, 3, 5, 0, 11, 21, 22, 0.5, 100]) {
      if (pr.select(n) === c) { out[c] = n; break; }
    }
  }
  return out;
}
const hasMany = (s) => s; // placeholder to keep names readable

// affixes returns the text around the number part of a formatToParts result,
// the number replaced by {0} (and the currency by ¤ when asked).
function pattern(parts, cur) {
  let out = "", num = false;
  for (const p of parts) {
    if (NUMCH.has(p.type)) { if (!num) { out += "{0}"; num = true; } continue; }
    if (p.type === "currency") { out += cur || p.value; continue; }
    if (p.type === "minusSign" || p.type === "plusSign") continue;
    out += p.value;
  }
  return out;
}

function genNum(L) {
  const nf = (o) => new Intl.NumberFormat(L, o);
  const n = {};
  const parts = nf({ minimumFractionDigits: 1 }).formatToParts(-1234567.5);
  const get = (ps, t) => (ps.find((p) => p.type === t) || { value: "" }).value;
  n.dec = get(parts, "decimal"); n.grp = get(parts, "group"); n.minus = get(parts, "minusSign");
  n.plus = get(nf({ signDisplay: "always" }).formatToParts(1), "plusSign");
  n.inf = get(nf().formatToParts(Infinity), "infinity"); n.nan = get(nf().formatToParts(NaN), "nan");
  const sci = nf({ notation: "scientific" }).formatToParts(-12345);
  n.exp = get(sci, "exponentSeparator"); n.expMinus = get(nf({ notation: "scientific" }).formatToParts(0.00012), "exponentMinusSign");
  n.minGrp = nf().format(1234).includes(n.grp) ? 1 : 2;
  const pct = nf({ style: "percent" }).formatToParts(-0.5);
  n.pct = get(pct, "percentSign"); n.pctPat = pattern(pct);
  if (pct[0].type !== "minusSign") throw new Error("percent sign not first " + L);
  const cu = nf({ style: "currency", currency: "USD" }).formatToParts(-1234.5);
  if (cu[0].type !== "minusSign") throw new Error("currency sign not first " + L);
  n.curPat = pattern(cu, "¤");
  const acc = nf({ style: "currency", currency: "USD", currencySign: "accounting" }).formatToParts(-1234.5);
  n.curAcc = pattern(acc, "¤");
  n.curAccMinus = acc.some((p) => p.type === "minusSign");
  n.curName = pattern(nf({ style: "currency", currency: "USD", currencyDisplay: "name" }).formatToParts(1234.5), "¤");
  n.cur = {};
  const cs = {};
  for (const c of CURRENCIES) {
    const s = nf({ style: "currency", currency: c }).formatToParts(1).find((p) => p.type === "currency").value;
    const w = nf({ style: "currency", currency: c, currencyDisplay: "narrowSymbol" }).formatToParts(1).find((p) => p.type === "currency").value;
    n.cur[c] = w === s ? [s] : [s, w];
  }
  n.curDN = {};
  for (const c of CURRENCIES) n.curDN[c] = new Intl.DisplayNames(L, { type: "currency" }).of(c);
  n.names = {};
  const samples = sampleCats(L);
  for (const c of CURRENCIES) {
    const m = {};
    for (const [cat, v] of Object.entries(samples)) {
      const d = Number.isInteger(v) ? 0 : 1;
      m[cat] = nf({ style: "currency", currency: c, currencyDisplay: "name", minimumFractionDigits: d, maximumFractionDigits: d }).formatToParts(v).find((p) => p.type === "currency").value;
    }
    n.names[c] = m;
  }
  // compact: per power of ten, the divisor and the pattern of each plural
  // category; a category appears when some number of that category shows up
  // in the row (v x 10^exp is the number whose compact form is v), and "x1"
  // is the pattern of exactly one (fr "mille").
  n.compact = {};
  const mag = (x) => Math.floor(Math.log10(x) + 1e-9);
  for (const style of ["short", "long"]) {
    const rows = [];
    for (let k = 3; k <= 23; k++) {
      const row = { pats: {} };
      const f = new Intl.NumberFormat(L, { notation: "compact", compactDisplay: style });
      const base = f.formatToParts(Math.pow(10, k));
      if (!base.find((p) => p.type === "compact")) { row.exp = 0; rows.push(row); continue; }
      const digits = base.filter((p) => p.type === "integer").map((p) => p.value).join("").length;
      row.exp = digits === 0 ? k : k - (digits - 1);
      const pr = new Intl.PluralRules(L);
      for (const m of [1, 1.5, 2, 3, 5, 1.1, 2.1, 2.2]) {
        const val = m * Math.pow(10, k);
        if (mag(val) !== k) continue;
        const v = val / Math.pow(10, row.exp);
        const text = pattern(f.formatToParts(val));
        if (v === 1) { row.one = text; continue; }
        const cat = pr.select(v);
        if (!(cat in row.pats)) row.pats[cat] = text;
      }
      const cat1 = new Intl.PluralRules(L).select(1);
      if (row.one !== undefined && !(cat1 in row.pats) && !(row.pats.other === undefined && false)) row.pats[cat1] = row.pats[cat1] || row.one;
      rows.push(row);
    }
    n.compact[style] = rows;
  }
  // units
  n.unit = {};
  for (const u of UNITS) {
    for (const style of ["long", "short", "narrow"]) {
      for (const [cat, v] of Object.entries(samples)) {
        if (v >= 100) continue;
        const val = Number.isInteger(v) ? v : 1.5;
        n.unit[`${u}/${style}/${cat}`] = pattern(nf({ style: "unit", unit: u, unitDisplay: style }).formatToParts(val));
      }
    }
  }
  return n;
}

// ---- dates ----
const D1 = new Date(Date.UTC(2001, 1, 3, 3, 5, 7)); // 03:05:07, Saturday
const DJ = new Date(Date.UTC(2001, 6, 7, 3, 5, 7)); // a July Saturday: months that differ standalone
const D2 = new Date(Date.UTC(2001, 1, 3, 15, 5, 7));
const D3 = new Date(Date.UTC(2001, 1, 3, 12, 5, 7));
const D0 = new Date(Date.UTC(2001, 1, 3, 0, 5, 7));

function quote(s) {
  let out = "", q = false;
  for (const ch of s) {
    const letter = /[A-Za-z]/.test(ch);
    if (ch === "'") { out += q ? "''" : "''"; continue; }
    if (letter && !q) { out += "'"; q = true; }
    if (!letter && q) { out += "'"; q = false; }
    out += ch;
  }
  if (q) out += "'";
  return out;
}

// toPattern turns formatToParts output into a CLDR pattern. req holds the
// options asked for, which say how long an alphabetic field is.
function toPattern(parts, req, ctx) {
  let out = "";
  // V8 prints the narrow no-break space before the day period as a plain space
  parts = parts.map((p) => (p.type === "literal" ? { type: p.type, value: p.value.replace(/\u202f/g, " ") } : p));
  for (const p of parts) {
    const t = p.type, v = p.value;
    switch (t) {
      case "literal": out += quote(v); break;
      case "year": out += v.length === 2 ? "yy" : "y"; break;
      case "month": {
        if (/^\d+$/.test(v)) { out += v.length === 2 ? "MM" : "M"; break; }
        const len = { long: 4, short: 3, narrow: 5 }[req.month || ctx.monthStyle];
        const stand = ctx.standMonths[req.month || ctx.monthStyle];
        const fmt = ctx.fmtMonths[req.month || ctx.monthStyle];
        const L = stand.includes(v) && !fmt.includes(v) ? "L" : "M";
        out += L.repeat(len);
        break;
      }
      case "day": out += v.length === 2 && v[0] === "0" ? "dd" : "d"; break;
      case "weekday": {
        const st = req.weekday || ctx.weekdayStyle;
        const stand = ctx.standDays[st], fmt = ctx.fmtDays[st];
        const c = stand.includes(v) && !fmt.includes(v) ? "c" : "E";
        out += c.repeat({ long: 4, short: 3, narrow: 5 }[st]);
        break;
      }
      case "era": out += "G"; break;
      case "hour": out += (ctx.cycle || "h") .repeat(v.length === 2 && v[0] === "0" ? 2 : 1); break;
      case "minute": out += v.length === 2 ? "mm" : "m"; break;
      case "second": out += v.length === 2 ? "ss" : "s"; break;
      case "dayPeriod": out += req.dayPeriod ? "B" : "a"; break;
      case "timeZoneName": out += ctx.zoneLong ? "zzzz" : "z"; break;
      default: throw new Error("part " + t);
    }
  }
  return out;
}

function genDate(L) {
  const dtf = (o) => new Intl.DateTimeFormat(L, Object.assign({ timeZone: "UTC" }, o));
  const d = {};
  const rt = dtf({}).resolvedOptions();
  d.hc = dtf({ hour: "numeric" }).resolvedOptions().hourCycle;
  // names
  const part = (o, t, date) => dtf(o).formatToParts(date).find((p) => p.type === t).value;
  const months = (o) => { const out = []; for (let m = 0; m < 12; m++) out.push(part(Object.assign({}, o), "month", new Date(Date.UTC(2001, m, 15)))); return out; };
  d.months = {}; d.monthsS = {};
  for (const s of ["long", "short", "narrow"]) {
    d.months[s] = months({ month: s, day: "numeric" });
    d.monthsS[s] = months({ month: s });
    if (/^\d/.test(d.months[s][0])) d.months[s] = d.monthsS[s]; // pt-PT has no narrow format names
  }
  const days = (s, o) => { const out = []; for (let i = 0; i < 7; i++) out.push(part(Object.assign({ weekday: s }, o), "weekday", new Date(Date.UTC(2001, 0, 7 + i)))); return out; };
  d.days = { long: days("long", { day: "numeric" }), short: days("short", { day: "numeric" }), narrow: days("narrow", { day: "numeric" }) };
  d.daysS = { long: days("long"), short: days("short"), narrow: days("narrow") };
  const bc = new Date(Date.UTC(2001, 0, 1)); bc.setUTCFullYear(-100);
  d.eras = {};
  for (const s of ["short", "long", "narrow"]) d.eras[s] = [part({ era: s, year: "numeric" }, "era", D1), part({ era: s, year: "numeric" }, "era", bc)];
  const eraParts = dtf({ era: "short", year: "numeric", month: "numeric", day: "numeric" }).formatToParts(D1);
  d.eraBefore = eraParts[0].type === "era";
  d.am = part({ hour: "numeric", hour12: true }, "dayPeriod", D1);
  d.pm = part({ hour: "numeric", hour12: true }, "dayPeriod", D2);
  // the 12-hour letter: h (12) or K (0)
  const noon = dtf({ hour: "numeric", hour12: true }).formatToParts(D3).find((p) => p.type === "hour").value;
  d.h12 = noon === "12" ? "h" : "K";
  const cycle12 = d.h12;
  const ctxBase = { fmtMonths: d.months, standMonths: d.monthsS, fmtDays: d.days, standDays: d.daysS, monthStyle: "long", weekdayStyle: "short" };
  // skeleton table: date fields y, M, d, E (+ month style)
  d.date = {};
  const subsets = [];
  for (let mask = 1; mask < 16; mask++) subsets.push(mask);
  for (const mask of subsets) {
    const hasY = mask & 1, hasM = mask & 2, hasD = mask & 4, hasE = mask & 8;
    for (const ms of hasM ? ["numeric", "short", "long"] : [null]) {
      for (const wd of hasE ? ["short", "long"] : [null]) {
        for (const era of hasY ? [false, true] : [false]) {
          const o = {};
          let key = "";
          if (hasE) { o.weekday = wd; key += wd === "long" ? "EEEE" : "E"; }
          if (hasY) { o.year = "numeric"; key += "y"; }
          if (hasM) { o.month = ms; key += { numeric: "M", short: "MMM", long: "MMMM" }[ms]; }
          if (hasD) { o.day = "numeric"; key += "d"; }
          if (era) { o.era = "short"; key += "G"; }
          const ps = dtf(o).formatToParts(DJ);
          const pat = toPattern(ps, o, ctxBase);
          if (/\('?\p{L}+'?: /u.test(pat)) continue;
          d.date[key] = pat;
        }
      }
    }
  }
  // time skeletons: h hm hms (12-hour), H Hm Hms (24-hour), m s ms
  d.time = {};
  for (const cyc of ["h12", "h23"]) {
    const ctx = Object.assign({ cycle: cyc === "h12" ? cycle12 : "H" }, ctxBase);
    for (let mask = 1; mask < 8; mask++) {
      const o = { hourCycle: cyc };
      let key = "";
      if (mask & 1) { o.hour = "numeric"; key += cyc === "h12" ? "h" : "H"; }
      if (mask & 2) { o.minute = "numeric"; key += "m"; }
      if (mask & 4) { o.second = "numeric"; key += "s"; }
      if (!(mask & 1)) { if (cyc === "h12") continue; delete o.hourCycle; }
      const pat = toPattern(dtf(o).formatToParts(D1), o, ctx);
      if (/\('?\p{L}+'?: /u.test(pat)) continue;
      d.time[key] = pat;
      if (mask & 1 && mask & 2) {
        const oe = Object.assign({ weekday: "short" }, o);
        d.time["E" + key] = toPattern(dtf(oe).formatToParts(D1), oe, ctx);
      }
      if (mask & 1) {
        const oz = Object.assign({ timeZoneName: "short" }, o);
        d.time[key + "z"] = toPattern(dtf(oz).formatToParts(D1), oz, ctx);
      }
    }
  }
  // flexible day periods (dayPeriod option): the patterns with B and, per width, the runs of the day
  {
    const ctx = Object.assign({ cycle: cycle12 }, ctxBase);
    for (let mask = 1; mask < 8; mask += 2) {
      const o = { hourCycle: "h12", hour: "numeric", dayPeriod: "long" };
      let key = "Bh";
      if (mask & 2) { o.minute = "numeric"; key += "m"; }
      if (mask & 4) { o.second = "numeric"; key += "s"; }
      const pat = toPattern(dtf(o).formatToParts(D1), o, ctx);
      if (/\('?\p{L}+'?: /u.test(pat)) continue;
      d.time[key] = pat;
      const oz = Object.assign({ timeZoneName: "short" }, o);
      d.time[key + "z"] = toPattern(dtf(oz).formatToParts(D1), oz, ctx);
      const oe = Object.assign({ weekday: "short" }, o);
      d.time["E" + key] = toPattern(dtf(oe).formatToParts(D1), oe, ctx);
    }
    d.dayPeriod = {};
    for (const w of ["narrow", "short", "long"]) {
      const f = (h, m, s) => dtf({ hourCycle: "h12", hour: "numeric", minute: "numeric", second: "numeric", dayPeriod: w })
        .formatToParts(new Date(Date.UTC(2001, 1, 3, h, m, s))).find((p) => p.type === "dayPeriod").value;
      const runs = [], fixed = {};
      let prev = null;
      for (let t = 0; t < 1440; t++) {
        const h = Math.floor(t / 60), m = t % 60;
        const n = f(h, m, 1);
        if (n !== prev) { runs.push([t, n]); prev = n; }
        const e = f(h, m, 0);
        if (e !== n) fixed[t] = e;
      }
      d.dayPeriod[w] = { runs: runs.map(([t, n]) => ({ t, n })), fixed };
    }
  }
  // styles
  d.dateStyle = {}; d.timeStyle = {}; d.glueStyle = {}; d.glue = {};
  for (const s of ["full", "long", "medium", "short"]) {
    const o = { dateStyle: s };
    const ps = dtf(o).formatToParts(D1);
    const ms = { full: "long", long: "long", medium: "short", short: "numeric" }[s];
    d.dateStyle[s] = toPattern(ps, { weekday: "long", month: ms }, Object.assign({}, ctxBase, { monthStyle: ms, weekdayStyle: "long" }));
    const tctx = Object.assign({ cycle: d.hc === "h12" ? cycle12 : "H", zoneLong: s === "full" }, ctxBase);
    d.timeStyle[s] = toPattern(dtf({ timeStyle: s }).formatToParts(D1), {}, tctx);
    d.glueStyle[s] = glueOf({ dateStyle: s }, { timeStyle: "short" }, dtf);
    const so = { weekday: s === "full" ? "long" : undefined, month: { full: "long", long: "long", medium: "short", short: "numeric" }[s], year: "numeric", day: "numeric" };
    if (so.weekday === undefined) delete so.weekday;
    d.glue[s] = glueOf(so, { hour: "numeric", minute: "numeric" }, dtf);
  }
  // time zone names
  const zn = (tz, style) => dtf({ timeZone: tz, timeZoneName: style, hour: "numeric" }).formatToParts(D2).find((p) => p.type === "timeZoneName").value;
  d.utc = [zn("UTC", "short"), zn("UTC", "long")];
  d.gmt = { zero: zn("Etc/GMT", "short"), zeroLong: zn("Etc/GMT", "long"), pos: zn("+05:30", "short"), posLong: zn("+05:30", "long"), neg: zn("-03:00", "short"), negLong: zn("-03:00", "long") };
  {
    const a = new Date(Date.UTC(2001, 1, 3, 12)), b = new Date(Date.UTC(2003, 5, 9, 12));
    const f = dtf({ dateStyle: "short" });
    const both = f.formatRange(a, b), x = f.format(a), y = f.format(b);
    if (!both.startsWith(x) || !both.endsWith(y)) throw new Error("range " + both);
    d.range = both.slice(x.length, both.length - y.length);
  }
  // era position and its separator
  const ep = dtf({ era: "short", year: "numeric", month: "numeric", day: "numeric" }).formatToParts(D1);
  const ei = ep.findIndex((p) => p.type === "era");
  d.eraSep = d.eraBefore ? (ep[ei + 1].type === "literal" ? ep[ei + 1].value : "") : (ep[ei - 1].type === "literal" ? ep[ei - 1].value : "");
  return JSON.parse(JSON.stringify(d).replace(/\u202f/g, " "));
}

function glueOf(dateO, timeO, dtf) {
  const fix = (s) => s.replace(/\u202f/g, " ");
  const date = dtf(dateO).format(D2), time = dtf(timeO).format(D2);
  const both = dtf(Object.assign({}, dateO, timeO)).format(D2);
  if (!both.startsWith(date) || !both.endsWith(time)) throw new Error("glue " + both);
  return both.slice(date.length, both.length - time.length);
}

// ---- relative time, lists ----
function genRel(L) {
  const r = {};
  const samples = sampleCats(L);
  const units = ["second", "minute", "hour", "day", "week", "month", "quarter", "year"];
  for (const style of ["long", "short", "narrow"]) {
    for (const u of units) {
      for (const [dir, sgn] of [["f", 1], ["p", -1]]) {
        for (const [cat, v] of Object.entries(samples)) {
          if (v >= 100) continue;
          const val = (Number.isInteger(v) ? v : 1.5) * sgn;
          const ps = new Intl.RelativeTimeFormat(L, { style, numeric: "always" }).formatToParts(val, u);
          r[`${style}/${u}/${dir}/${cat}`] = ps.map((p) => (p.unit ? "{0}" : p.value)).filter((x, i, a) => !(x === "{0}" && a[i - 1] === "{0}")).join("");
        }
      }
      for (let n = -2; n <= 2; n++) {
        const a = new Intl.RelativeTimeFormat(L, { style, numeric: "auto" }).format(n, u);
        const b = new Intl.RelativeTimeFormat(L, { style, numeric: "always" }).format(n, u);
        if (a !== b) r[`${style}/${u}/a/${n}`] = a;
      }
    }
  }
  return r;
}

function genList(L) {
  const l = {};
  for (const type of ["conjunction", "disjunction", "unit"]) {
    for (const style of ["long", "short", "narrow"]) {
      const lf = new Intl.ListFormat(L, { type, style });
      const four = lf.formatToParts(["A", "B", "C", "D"]).filter((p) => p.type === "literal").map((p) => p.value);
      const two = lf.formatToParts(["A", "B"]).filter((p) => p.type === "literal").map((p) => p.value);
      const three = lf.formatToParts(["A", "B", "C"]).filter((p) => p.type === "literal").map((p) => p.value);
      l[`${type}/${style}`] = [two[0], four[0], four[1], three[1]]; // two, start, middle, end
    }
  }
  return l;
}

function genDN(L) {
  const dn = (type, o) => new Intl.DisplayNames(L, Object.assign({ type }, o));
  const out = { region: {}, language: {}, languageStd: {}, script: {}, pattern: "" };
  const put = (m, f, code) => { const v = f.of(code); if (v && v !== code) m[code] = v; };
  const reg = dn("region");
  const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZ";
  for (const a of letters) for (const b of letters) put(out.region, reg, a + b);
  for (let i = 1; i < 1000; i++) { const c = String(i).padStart(3, "0"); put(out.region, reg, c); }
  const lang = dn("language"), std = dn("language", { languageDisplay: "standard" });
  for (const a of letters.toLowerCase()) for (const b of letters.toLowerCase()) { put(out.language, lang, a + b); put(out.languageStd, std, a + b); }
  for (const t of ["fil", "haw", "ast", "ceb", "chr", "cop", "gsw", "hmn", "ilo", "jbo", "kab", "nds", "nqo", "scn", "smn", "yue", "zxx"]) { put(out.language, lang, t); put(out.languageStd, std, t); }
  for (const t of ["en-US", "en-GB", "en-AU", "en-CA", "pt-BR", "pt-PT", "es-ES", "es-MX", "es-419", "fr-CA", "fr-CH", "de-AT", "de-CH", "zh-Hans", "zh-Hant", "nl-BE", "ar-001", "sr-Latn", "sw-CD", "ro-MD", "fa-AF", "zh-Hans-CN", "zh-Hant-TW"]) { put(out.language, lang, t); put(out.languageStd, std, t); }
  const scr = dn("script");
  for (const t of ["Arab", "Armn", "Beng", "Bopo", "Brai", "Cyrl", "Deva", "Ethi", "Geor", "Grek", "Gujr", "Guru", "Hang", "Hani", "Hans", "Hant", "Hebr", "Hira", "Jpan", "Kana", "Khmr", "Knda", "Kore", "Laoo", "Latn", "Mlym", "Mong", "Mymr", "Orya", "Sinh", "Taml", "Telu", "Thaa", "Thai", "Tibt", "Zsym", "Zyyy", "Zzzz", "Zmth", "Zxxx", "Cher", "Copt", "Goth", "Runr", "Syrc"]) put(out.script, scr, t);
  // the "{0} ({1})" of a base language with a region
  const nz = std.of("en-NZ"), en = std.of("en"), rn = reg.of("NZ");
  out.pattern = nz.replace(en, "{0}").replace(rn, "{1}");
  return out;
}

// ---- time zone names: per zone, the long, short and generic names the locale has (no GMT offsets) ----
const fs = require("fs");
const zoneList = Intl.supportedValuesOf("timeZone").slice();
try {
  for (const l of fs.readFileSync("/usr/share/zoneinfo/tzdata.zi", "utf8").split("\n")) {
    if (!l.startsWith("L ") && !l.startsWith("Z ")) continue;
    const f = l.split(" ");
    for (const a of l.startsWith("Z") ? [f[1]] : [f[1], f[2]]) {
      try { new Intl.DateTimeFormat("en", { timeZone: a }); if (!zoneList.includes(a)) zoneList.push(a); } catch (e) { /* not known to ICU */ }
    }
  }
} catch (e) { /* no tzdata.zi: canonical zones only */ }
const offsetOf = (z, t) => {
  const v = new Intl.DateTimeFormat("en", { timeZone: z, timeZoneName: "longOffset" }).formatToParts(t).find((p) => p.type === "timeZoneName").value;
  const m = /([+-])(\d\d):(\d\d)/.exec(v);
  return m ? (m[1] === "-" ? -1 : 1) * (m[2] * 3600 + m[3] * 60) : 0;
};
// per zone: the standard offset of 2026 and an instant of standard time and one of daylight time
const zoneProbe = zoneList.map((z) => {
  let std = Infinity;
  for (let m = 0; m < 12; m++) std = Math.min(std, offsetOf(z, Date.UTC(2026, m, 15, 12)));
  let tStd = null, tDst = null;
  for (let y = 2026; y >= 2015; y--) for (let m = 0; m < 12; m++) {
    const t = Date.UTC(y, m, 15, 12), o = offsetOf(z, t);
    if (o === std && tStd === null) tStd = t;
    if (o > std && tDst === null) tDst = t;
  }
  return { z, std, tStd: tStd ?? Date.UTC(2026, 0, 15, 12), tDst: tDst ?? tStd ?? Date.UTC(2026, 0, 15, 12) };
});
function genZN(L) {
  const nm = (z, style, t) => {
    const v = new Intl.DateTimeFormat(L, { timeZone: z, timeZoneName: style, hour: "numeric" }).formatToParts(t).find((p) => p.type === "timeZoneName").value;
    return /^(GMT|UTC)[+\u2212-]/.test(v) ? "" : v;
  };
  const sets = [], seen = new Map(), idx = [];
  for (const { z, tStd, tDst } of zoneProbe) {
    const set = [];
    for (const style of ["long", "short", "longGeneric", "shortGeneric"]) set.push(nm(z, style, tStd), nm(z, style, tDst));
    const k = JSON.stringify(set);
    if (!seen.has(k)) { seen.set(k, sets.length); sets.push(set); }
    idx.push(seen.get(k));
  }
  return { sets, idx };
}

if (process.argv[2] === "names") {
  const names = { v: 1, zones: zoneList, std: zoneProbe.map((p) => p.std), locales: {} };
  for (const L of LOCALES) names.locales[L] = genZN(L);
  fs.writeSync(1, JSON.stringify(names));
} else {
  main();
}

function main() {

  const out = { v: 1, cdigits: {}, timeZones: Intl.supportedValuesOf("timeZone"), locales: {} };
  for (const c of CURRENCIES.concat(["JPY", "KRW", "VND", "CLP", "ISK", "UGX", "PYG", "BHD", "KWD", "OMR", "JOD", "TND"])) {
    const f = new Intl.NumberFormat("en", { style: "currency", currency: c }).resolvedOptions().maximumFractionDigits;
    if (f !== 2) out.cdigits[c] = f;
  }
  for (const L of LOCALES) {
    out.locales[L] = { num: genNum(L), date: genDate(L), rel: genRel(L), list: genList(L), dn: genDN(L) };
  }
  process.stdout.write(JSON.stringify(out));
}
