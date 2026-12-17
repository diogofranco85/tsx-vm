// info.js writes the data of Intl.Locale's get* helpers from the CLDR data behind a full-ICU
// Node (`node gen/info.js | gzip -9n > info.json.gz`, see ../info.go).
//   regions: calendars, time zones, week info, hour cycle, numbering system per region (probed as und-RR)
//   langs:   collations, hour cycle, numbering system per language (probed bare); collScript the
//            collations of language-script pairs that differ
//   pairs:   "ll-RR" -> [hourCycle, numberingSystem] where an explicit region does not give the
//            region's own (the rule is: a tag with a region takes the region's hour cycle and numbering)
//   rtl:     the right-to-left scripts
"use strict";
const A = "abcdefghijklmnopqrstuvwxyz";
const loc = (t) => new Intl.Locale(t);
const dnLang = new Intl.DisplayNames("en", { type: "language" });
const dnReg = new Intl.DisplayNames("en", { type: "region" });
const langs = [];
for (const a of A) for (const b of A) if (dnLang.of(a + b) !== a + b) langs.push(a + b);
for (const t of ["fil", "haw", "ast", "ceb", "chr", "gsw", "hmn", "ilo", "jbo", "kab", "nds", "scn", "smn", "yue"]) langs.push(t);
const regions = [];
for (const a of A.toUpperCase()) for (const b of A.toUpperCase()) if (dnReg.of(a + b) !== a + b) regions.push(a + b);
for (let i = 1; i < 1000; i++) { const c = String(i).padStart(3, "0"); if (dnReg.of(c) !== c) regions.push(c); }
const out = { regions: {}, langs: {}, collScript: {}, pairs: {}, rtl: [] };
for (const r of regions) {
  const l = loc("und-" + r);
  const w = l.getWeekInfo();
  out.regions[r] = { cal: l.getCalendars(), tz: l.getTimeZones() || [], fd: w.firstDay, we: w.weekend, hc: l.getHourCycles()[0], nu: l.getNumberingSystems()[0] };
}
const SCRIPTS = ["Latn", "Cyrl", "Arab", "Hans", "Hant", "Deva", "Grek", "Hebr"];
for (const L of langs) {
  const l = loc(L);
  out.langs[L] = { co: l.getCollations(), hc: l.getHourCycles()[0], nu: l.getNumberingSystems()[0] };
  for (const s of SCRIPTS) {
    const co = loc(`${L}-${s}`).getCollations();
    if (co.join() !== out.langs[L].co.join()) out.collScript[`${L}-${s}`] = co;
  }
  for (const r of regions) {
    const p = loc(`${L}-${r}`);
    const hc = p.getHourCycles()[0], nu = p.getNumberingSystems()[0];
    if (hc !== out.regions[r].hc || nu !== out.regions[r].nu) out.pairs[`${L}-${r}`] = [hc, nu];
  }
}
for (const s of ["Arab", "Hebr", "Thaa", "Syrc", "Nkoo", "Adlm", "Rohg", "Mand", "Samr", "Mend", "Avst", "Phnx", "Armi", "Lydi", "Mani", "Orkh", "Sogd", "Yezi"]) {
  if (loc("und-" + s).getTextInfo().direction === "rtl") out.rtl.push(s);
}
process.stdout.write(JSON.stringify(out));
