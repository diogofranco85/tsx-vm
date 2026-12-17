package intl

import (
	"math"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// Part is one piece of formatted output (formatToParts).
type Part struct{ Type, Value string }

type numberFormat struct {
	res                                                  Resolved
	loc                                                  *Locale
	style, currency, currencyDisplay, currencySign       string
	unit, unitDisplay, notation, compactDisplay          string
	signDisplay, useGrouping, roundingMode, trailingZero string
	minInt, minFD, maxFD, minSD, maxSD                   int
	sig, compactRound                                    bool
}

var unitsOK = []string{"acre", "bit", "byte", "celsius", "centimeter", "day", "degree", "fahrenheit", "fluid-ounce", "foot", "gallon", "gigabit", "gigabyte", "gram", "hectare", "hour", "inch", "kilobit", "kilobyte", "kilogram", "kilometer", "liter", "megabit", "megabyte", "meter", "microsecond", "mile", "mile-scandinavian", "milliliter", "millimeter", "millisecond", "minute", "month", "nanosecond", "ounce", "percent", "petabyte", "pound", "second", "stone", "terabit", "terabyte", "week", "yard", "year"}

// Compound units the data covers (any "X-per-Y" of the sanctioned units is
// valid in ECMA-402; only these are formatted).
var compoundOK = []string{"kilometer-per-hour", "mile-per-hour", "meter-per-second", "liter-per-kilometer", "mile-per-gallon", "kilobyte-per-second", "megabyte-per-second", "gigabyte-per-second"}

func validUnit(u string) bool {
	for _, k := range unitsOK {
		if k == u {
			return true
		}
	}
	for _, k := range compoundOK {
		if k == u {
			return true
		}
	}
	return false
}

// Units lists the sanctioned simple units (Intl.supportedValuesOf("unit")).
func Units() []string { return append([]string(nil), unitsOK...) }

func validCurrency(c string) bool {
	if len(c) != 3 {
		return false
	}
	for _, r := range c {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z') {
			return false
		}
	}
	return true
}

// digitOptions implements SetNumberFormatDigitOptions. mnfdDef and mxfdDef are
// the defaults of the style.
func digitOptions(in input, out *pairs, mnfdDef, mxfdDef int, compact bool) error {
	mnid, ok, err := in.num("minimumIntegerDigits", 1, 21)
	if err != nil {
		return err
	}
	if !ok {
		mnid = 1
	}
	out.set("minimumIntegerDigits", strconv.Itoa(mnid))
	mnfd, hasMnfd, err := in.num("minimumFractionDigits", 0, 100)
	if err != nil {
		return err
	}
	mxfd, hasMxfd, err := in.num("maximumFractionDigits", 0, 100)
	if err != nil {
		return err
	}
	mnsd, hasMnsd, err := in.num("minimumSignificantDigits", 1, 21)
	if err != nil {
		return err
	}
	mxsd, hasMxsd, err := in.num("maximumSignificantDigits", 1, 21)
	if err != nil {
		return err
	}
	switch {
	case hasMnsd || hasMxsd:
		if !hasMnsd {
			mnsd = 1
		}
		if !hasMxsd {
			mxsd = 21
		}
		if mnsd > mxsd {
			return rangeErr("maximumSignificantDigits value is out of range.")
		}
		out.set("minimumSignificantDigits", strconv.Itoa(mnsd))
		out.set("maximumSignificantDigits", strconv.Itoa(mxsd))
	case hasMnfd || hasMxfd:
		switch {
		case !hasMnfd:
			mnfd = min(mnfdDef, mxfd)
		case !hasMxfd:
			mxfd = max(mxfdDef, mnfd)
		case mnfd > mxfd:
			return rangeErr("maximumFractionDigits value is out of range.")
		}
		out.set("minimumFractionDigits", strconv.Itoa(mnfd))
		out.set("maximumFractionDigits", strconv.Itoa(mxfd))
	case compact:
		out.set("compactRounding", "true")
	default:
		out.set("minimumFractionDigits", strconv.Itoa(mnfdDef))
		out.set("maximumFractionDigits", strconv.Itoa(mxfdDef))
	}
	return nil
}

// ResolveNumberFormat is the constructor of Intl.NumberFormat: it validates
// the options and returns the spec.
func ResolveNumberFormat(locales, opts []string, def string) (string, error) {
	r, err := Resolve(locales, def)
	if err != nil {
		return "", err
	}
	in := input{pairs(opts), "NumberFormat"}
	var out pairs
	// the keywords are accepted but only the Latin digits exist
	out.set("locale", r.Base)
	out.set("numberingSystem", "latn")
	style, err := in.str("style", []string{"decimal", "percent", "currency", "unit"}, "decimal")
	if err != nil {
		return "", err
	}
	out.set("style", style)
	cur, _ := in.in("currency")
	if cur != "" && !validCurrency(cur) {
		return "", rangeErr("Invalid currency code : %s", cur)
	}
	if style == "currency" && cur == "" {
		return "", typeErr("Currency code is required with currency style.")
	}
	unit, _ := in.in("unit")
	if unit != "" && !validUnit(unit) {
		return "", rangeErr("Invalid unit argument for Intl.NumberFormat() '%s'", unit)
	}
	if style == "unit" && unit == "" {
		return "", typeErr("Unit is required with unit style.")
	}
	mnfdDef, mxfdDef := 0, 3
	switch style {
	case "currency":
		out.set("currency", strings.ToUpper(cur))
		cd, err := in.str("currencyDisplay", []string{"code", "symbol", "narrowSymbol", "name"}, "symbol")
		if err != nil {
			return "", err
		}
		cs, err := in.str("currencySign", []string{"standard", "accounting"}, "standard")
		if err != nil {
			return "", err
		}
		out.set("currencyDisplay", cd)
		out.set("currencySign", cs)
		mnfdDef = CurrencyDigits(strings.ToUpper(cur))
		mxfdDef = mnfdDef
	case "unit":
		ud, err := in.str("unitDisplay", []string{"short", "narrow", "long"}, "short")
		if err != nil {
			return "", err
		}
		out.set("unit", unit)
		out.set("unitDisplay", ud)
	case "percent":
		mxfdDef = 0
	}
	notation, err := in.str("notation", []string{"standard", "scientific", "engineering", "compact"}, "standard")
	if err != nil {
		return "", err
	}
	if err := digitOptions(in, &out, mnfdDef, mxfdDef, notation == "compact"); err != nil {
		return "", err
	}
	if _, has := in.p.get("roundingIncrement"); has {
		if v, _ := in.p.get("roundingIncrement"); v != "1" {
			return "", rangeErr("roundingIncrement value is out of range.")
		}
	}
	rm, err := in.str("roundingMode", []string{"ceil", "floor", "expand", "trunc", "halfCeil", "halfFloor", "halfExpand", "halfTrunc", "halfEven"}, "halfExpand")
	if err != nil {
		return "", err
	}
	if _, err := in.str("roundingPriority", []string{"auto", "morePrecision", "lessPrecision"}, "auto"); err != nil {
		return "", err
	}
	tz, err := in.str("trailingZeroDisplay", []string{"auto", "stripIfInteger"}, "auto")
	if err != nil {
		return "", err
	}
	out.set("notation", notation)
	if notation == "compact" {
		cd, err := in.str("compactDisplay", []string{"short", "long"}, "short")
		if err != nil {
			return "", err
		}
		out.set("compactDisplay", cd)
	}
	grouping := "auto"
	if notation == "compact" {
		grouping = "min2"
	}
	if v, ok := in.p.get("useGrouping"); ok {
		switch v {
		case "always", "auto", "min2", "false":
			grouping = v
		default:
			return "", rangeErr("Value %s out of range for Intl.NumberFormat options property useGrouping", v)
		}
	}
	out.set("useGrouping", grouping)
	sd, err := in.str("signDisplay", []string{"auto", "never", "always", "exceptZero", "negative"}, "auto")
	if err != nil {
		return "", err
	}
	out.set("signDisplay", sd)
	out.set("roundingIncrement", "1")
	out.set("roundingMode", rm)
	out.set("roundingPriority", "auto")
	out.set("trailingZeroDisplay", tz)
	out.set("$key", r.Key)
	out.set("$tag", r.Tag.String())
	return encode(out), nil
}

func (in input) in(k string) (string, bool) { v, ok := in.p.get(k); return v, ok }

var (
	nfMu    sync.Mutex
	nfCache = map[string]*numberFormat{}
)

func nfOf(spec string) *numberFormat {
	nfMu.Lock()
	defer nfMu.Unlock()
	if v, ok := nfCache[spec]; ok {
		return v
	}
	p := decode(spec)
	nf := &numberFormat{
		loc: DataLocale(p.val("$key")), style: p.val("style"), currency: p.val("currency"),
		currencyDisplay: p.val("currencyDisplay"), currencySign: p.val("currencySign"),
		unit: p.val("unit"), unitDisplay: p.val("unitDisplay"), notation: p.val("notation"),
		compactDisplay: p.val("compactDisplay"), signDisplay: p.val("signDisplay"),
		useGrouping: p.val("useGrouping"), roundingMode: p.val("roundingMode"),
		trailingZero: p.val("trailingZeroDisplay"),
	}
	nf.res = Resolved{Key: p.val("$key"), Base: p.val("locale")}
	nf.res.Tag = mustTag(p.val("$tag"))
	nf.minInt, _ = strconv.Atoi(p.val("minimumIntegerDigits"))
	nf.minFD, nf.maxFD, nf.minSD, nf.maxSD = -1, -1, -1, -1
	if v, ok := p.get("minimumSignificantDigits"); ok {
		nf.sig = true
		nf.minSD, _ = strconv.Atoi(v)
		nf.maxSD, _ = strconv.Atoi(p.val("maximumSignificantDigits"))
	} else if v, ok := p.get("minimumFractionDigits"); ok {
		nf.minFD, _ = strconv.Atoi(v)
		nf.maxFD, _ = strconv.Atoi(p.val("maximumFractionDigits"))
	} else {
		nf.compactRound = true
	}
	if len(nfCache) >= 256 {
		clear(nfCache)
	}
	nfCache[spec] = nf
	return nf
}

// NumberFormat formats x; bigint input comes as its decimal string in big.
func NumberFormat(spec string, x float64, big *big.Int, parts bool) []string {
	nf := nfOf(spec)
	var d dec
	if big != nil {
		d = decFromBig(big)
	} else {
		d = decFromFloat(x)
	}
	return flat(nf.format(d), parts)
}

func flat(ps []Part, parts bool) []string {
	if !parts {
		var sb strings.Builder
		for _, p := range ps {
			sb.WriteString(p.Value)
		}
		return []string{sb.String()}
	}
	out := make([]string, 0, 2*len(ps))
	for _, p := range ps {
		out = append(out, p.Type, p.Value)
	}
	return out
}

// round applies the digit options to the magnitude.
func (nf *numberFormat) round(x dec) dec {
	switch {
	case nf.sig:
		return x.roundAt(nf.maxSD, nf.roundingMode)
	case nf.compactRound:
		if x.e >= 2 {
			return x.roundFrac(0, nf.roundingMode)
		}
		return x.roundAt(2, nf.roundingMode)
	}
	return x.roundFrac(nf.maxFD, nf.roundingMode)
}

// digits renders the rounded magnitude: integer and fraction strings with the
// minimums applied.
func (nf *numberFormat) digits(x dec) (string, string) {
	i, f := x.intFrac()
	switch {
	case nf.sig:
		have := len(x.d)
		if x.zero() {
			have = 1
		} else if x.e > have {
			have = x.e
		}
		for ; have < nf.minSD; have++ {
			f += "0"
		}
	case nf.compactRound:
	default:
		for len(f) < nf.minFD {
			f += "0"
		}
	}
	for len(i) < nf.minInt {
		i = "0" + i
	}
	if nf.trailingZero == "stripIfInteger" && strings.Trim(f, "0") == "" {
		f = ""
	}
	return i, f
}

func (nf *numberFormat) group(i string, sym string) []Part {
	min := 1
	switch nf.useGrouping {
	case "false":
		return []Part{{"integer", i}}
	case "min2":
		min = 2
	case "auto":
		min = nf.loc.Num.MinGrp
	}
	if len(i) < 3+min {
		return []Part{{"integer", i}}
	}
	var out []Part
	first := len(i) % 3
	if first > 0 {
		out = append(out, Part{"integer", i[:first]})
	}
	for p := first; p < len(i); p += 3 {
		if len(out) > 0 {
			out = append(out, Part{"group", sym})
		}
		out = append(out, Part{"integer", i[p : p+3]})
	}
	return out
}

func (nf *numberFormat) core(i, f string) []Part {
	n := &nf.loc.Num
	out := nf.group(i, n.Grp)
	if f != "" {
		out = append(out, Part{"decimal", n.Dec}, Part{"fraction", f})
	}
	return out
}

func (nf *numberFormat) format(x dec) []Part {
	n := &nf.loc.Num
	neg := x.neg
	var body []Part
	cat := "other"
	switch {
	case x.special == "nan":
		body = []Part{{"nan", n.Nan}}
		neg = false
	case x.special == "inf":
		body = []Part{{"infinity", n.Inf}}
	default:
		if nf.style == "percent" {
			x = x.shift(2)
		}
		body, cat = nf.number(x)
		// the sign is that of the rounded value
	}
	zero := x.special == "" && nf.isZero(body)
	var sign string
	switch nf.signDisplay {
	case "never":
	case "auto":
		if neg {
			sign = "-"
		}
	case "always":
		sign = "+"
		if neg {
			sign = "-"
		}
	case "exceptZero":
		if !zero && x.special != "nan" {
			sign = "+"
			if neg {
				sign = "-"
			}
		}
	case "negative":
		if neg && !zero {
			sign = "-"
		}
	}
	if x.special == "nan" && sign == "-" {
		sign = ""
	}
	acc := nf.style == "currency" && nf.currencySign == "accounting" && sign == "-" && !n.CurAccMinus
	var out []Part
	if sign != "" && !acc {
		t, v := "minusSign", n.Minus
		if sign == "+" {
			t, v = "plusSign", n.Plus
		}
		if nf.style == "unit" { // the unit pattern wraps the signed number
			body = append([]Part{{t, v}}, body...)
		} else {
			out = append(out, Part{t, v})
		}
	}
	pat := "{0}"
	switch nf.style {
	case "percent":
		pat = n.PctPat
	case "currency":
		pat = n.CurPat
		if acc {
			pat = n.CurAcc
		} else if nf.currencyDisplay == "name" {
			pat = n.CurName
		}
	case "unit":
		pat = n.Unit[nf.unit+"/"+nf.unitDisplay+"/"+cat]
		if pat == "" {
			pat = n.Unit[nf.unit+"/"+nf.unitDisplay+"/other"]
		}
		if pat == "" {
			pat = "{0}"
		}
	}
	return append(out, nf.wrap(pat, body, cat, nf.style)...)
}

func (nf *numberFormat) isZero(body []Part) bool {
	for _, p := range body {
		if p.Type == "integer" || p.Type == "fraction" || p.Type == "exponentInteger" {
			if strings.Trim(p.Value, "0") != "" {
				return false
			}
		}
	}
	return true
}

// wrap puts the number parts into an affix pattern.
func (nf *numberFormat) wrap(pat string, body []Part, cat, style string) []Part {
	n := &nf.loc.Num
	var out []Part
	for pat != "" {
		switch {
		case strings.HasPrefix(pat, "{0}"):
			out = append(out, body...)
			pat = pat[3:]
			continue
		case strings.HasPrefix(pat, "¤"):
			out = append(out, nf.currencyPart(pat, out, cat))
			pat = pat[len("¤"):]
			continue
		}
		end := len(pat)
		for _, stop := range []string{"{0}", "¤"} {
			if i := strings.Index(pat, stop); i >= 0 && i < end {
				end = i
			}
		}
		out = append(out, affix(pat[:end], style, n.Pct)...)
		pat = pat[end:]
	}
	if nf.style == "currency" && nf.currencyDisplay != "name" {
		out = nbspFix(out)
	}
	return out
}

// affix splits literal text of a pattern: spaces are literals, the rest a
// part of the type the style gives it.
func affix(text, style, pct string) []Part {
	var out []Part
	for text != "" {
		sp := isSpace(text)
		end := 0
		for end < len(text) {
			r, w := utf8.DecodeRuneInString(text[end:])
			if (unicode.IsSpace(r) || r == 0xA0) != sp {
				break
			}
			end += w
		}
		seg := text[:end]
		text = text[end:]
		typ := "literal"
		if !sp {
			switch style {
			case "percent":
				typ = "percentSign"
				if seg != pct {
					typ = "literal"
				}
			case "unit":
				typ = "unit"
			case "compact":
				typ = "compact"
			}
		}
		out = append(out, Part{typ, seg})
	}
	return out
}

func isSpace(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsSpace(r) || r == 0xA0
}

func (nf *numberFormat) currencyPart(_ string, _ []Part, cat string) Part {
	n := &nf.loc.Num
	code := nf.currency
	switch nf.currencyDisplay {
	case "code":
		return Part{"currency", code}
	case "name":
		if names, ok := n.Names[code]; ok {
			if v := names[cat]; v != "" {
				return Part{"currency", v}
			}
			if v := names["other"]; v != "" {
				return Part{"currency", v}
			}
		}
		return Part{"currency", code}
	}
	if sym, ok := n.Cur[code]; ok {
		if nf.currencyDisplay == "narrowSymbol" && len(sym) > 1 {
			return Part{"currency", sym[1]}
		}
		return Part{"currency", sym[0]}
	}
	return Part{"currency", code}
}

// nbspFix inserts the no-break space CLDR's currencySpacing asks for between a
// currency that ends (or starts) in a letter and an adjacent digit.
func nbspFix(ps []Part) []Part {
	var out []Part
	for i, p := range ps {
		if p.Type == "currency" {
			if i+1 < len(ps) && isDigitPart(ps[i+1]) {
				if r, _ := utf8.DecodeLastRuneInString(p.Value); !unicode.IsSymbol(r) && !unicode.IsSpace(r) {
					out = append(out, p, Part{"literal", " "})
					continue
				}
			}
			if i > 0 && isDigitPart(ps[i-1]) {
				if r, _ := utf8.DecodeRuneInString(p.Value); !unicode.IsSymbol(r) && !unicode.IsSpace(r) {
					out = append(out, Part{"literal", " "})
				}
			}
		}
		out = append(out, p)
	}
	return out
}

func isDigitPart(p Part) bool { return p.Type == "integer" || p.Type == "fraction" }

// number formats the magnitude: notation, rounding and digits. It also gives
// the plural category of the shown number.
func (nf *numberFormat) number(x dec) ([]Part, string) {
	switch nf.notation {
	case "scientific", "engineering":
		return nf.scientific(x)
	case "compact":
		return nf.compact(x)
	}
	r := nf.round(x)
	i, f := nf.digits(r)
	return nf.core(i, f), pluralOf(nf.res.Tag, false, i, f)
}

func (nf *numberFormat) scientific(x dec) ([]Part, string) {
	n := &nf.loc.Num
	step := 1
	if nf.notation == "engineering" {
		step = 3
	}
	exp := 0
	if !x.zero() {
		exp = int(math.Floor(float64(x.e-1)/float64(step))) * step
	}
	m := nf.round(x.shift(-exp))
	if !m.zero() && m.e > step {
		exp += step
		m = nf.round(x.shift(-exp))
	}
	i, f := nf.digits(m)
	out := nf.core(i, f)
	out = append(out, Part{"exponentSeparator", n.Exp})
	if exp < 0 {
		out = append(out, Part{"exponentMinusSign", n.ExpMinus})
		exp = -exp
	}
	return append(out, Part{"exponentInteger", strconv.Itoa(exp)}), "other"
}

func (nf *numberFormat) compact(x dec) ([]Part, string) {
	n := &nf.loc.Num
	rows := n.Compact[nf.compactDisplay]
	for tries := 0; tries < 2; tries++ {
		k := x.e - 1
		if x.zero() || k < 3 || len(rows) == 0 {
			break
		}
		row := rows[min(k, 23)-3]
		if row.Exp == 0 {
			break
		}
		scaled := x.shift(-row.Exp)
		r := nf.round(scaled)
		if !r.zero() && r.shift(row.Exp).e-1 > k && k < 23 {
			x = r.shift(row.Exp)
			continue
		}
		i, f := nf.digits(r)
		cat := pluralOf(nf.res.Tag, false, i, f)
		pat := row.Pats[cat]
		if pat == "" {
			pat = row.Pats["other"]
		}
		if i == "1" && f == "" && row.One != "" {
			pat = row.One
		}
		return nf.wrap(pat, nf.core(i, f), cat, "compact"), cat
	}
	r := nf.round(x)
	i, f := nf.digits(r)
	return nf.core(i, f), pluralOf(nf.res.Tag, false, i, f)
}

// FormatDigits is what PluralRules needs: the integer and fraction digits the
// number shows.
func digitsOf(spec string, x float64) (string, string) {
	nf := nfOf(spec)
	d := decFromFloat(x)
	if d.special != "" {
		return "0", ""
	}
	d.neg = false
	r := nf.round(d)
	return nf.digits(r)
}
